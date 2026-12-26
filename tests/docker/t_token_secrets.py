"""Token read / update không đọc được kênh thông báo + nhật ký; lỗi gửi không lộ bí mật (last.detail, nhật ký, database).
Không cần Docker / mạng. Chạy: S=<thư mục tạm> python tests/docker/t_token_secrets.py (AMP_IMPL=go + AMP_GO: bản Go)."""
import http.server
import json
import os
import sqlite3
import subprocess
import sys
import threading
import time
from pathlib import Path

import httpx

ROOT = Path(__file__).resolve().parents[2]
sys.path[:0] = [str(ROOT), str(Path(__file__).resolve().parent)]
S = Path(os.environ["S"]).resolve()
PORT = int(os.environ.get("PORT", "8798"))
HOOK = PORT + 1
B = f"http://127.0.0.1:{PORT}"
D = S / "data"
D.mkdir(parents=True, exist_ok=True)
RESULTS = []


def check(name, cond, detail=""):
    RESULTS.append(bool(cond))
    print("PASS" if cond else "FAIL", name, "" if cond else f":: {str(detail)[:600]}", flush=True)


def argv():
    try:
        from amp import argv as amp_argv
        return amp_argv(PORT)
    except ImportError:  # nhánh main: chỉ có bản Python
        return [sys.executable, "-m", "uvicorn", "app.main:app", "--port", str(PORT)]


class Echo(http.server.BaseHTTPRequestHandler):
    """Máy chủ nhận "nhiều chuyện": trả 400 và lặp lại đường dẫn + nội dung vừa nhận."""

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode()
        out = f"Cannot POST {self.path} {body}".encode()
        self.send_response(400)
        self.send_header("Content-Length", str(len(out)))
        self.end_headers()
        self.wfile.write(out)

    def log_message(self, *a):
        pass


threading.Thread(target=http.server.ThreadingHTTPServer(("127.0.0.1", HOOK), Echo).serve_forever, daemon=True).start()
# proxy hỏng: mọi lần gửi ra Internet (Telegram) lỗi mạng ngay
dead = "http://127.0.0.1:1"
env = {**os.environ, "APP_DATA_DIR": str(D), "HTTPS_PROXY": dead, "https_proxy": dead, "HTTP_PROXY": "", "http_proxy": "",
       "ALL_PROXY": "", "all_proxy": "", "NO_PROXY": "127.0.0.1,localhost", "no_proxy": "127.0.0.1,localhost"}
srv = subprocess.Popen(argv(), cwd=ROOT, env=env, stdout=open(S / "server.log", "w"), stderr=subprocess.STDOUT)
try:
    for _ in range(80):
        try:
            if httpx.get(B + "/login", timeout=2, trust_env=False).status_code < 500:
                break
        except httpx.HTTPError:
            time.sleep(0.25)
    web = httpx.Client(base_url=B, headers={"Origin": B}, timeout=60, trust_env=False)
    pw = "Test-Passw0rd!x"
    web.post("/api/auth/setup", json={"username": "admin", "password": pw, "confirm_password": pw})
    web.post("/api/auth/login", json={"username": "admin", "password": pw})

    tokens = {s: web.post("/api/tokens", json={"name": s, "scope": s}).json()["token"] for s in ("read", "update", "full")}

    def api(scope, method, path, **kw):
        return httpx.request(method, B + path, headers={"Authorization": "Bearer " + tokens[scope]}, timeout=30, trust_env=False, **kw)

    # ---- quyền
    for path in ("/api/notify", "/api/notify/webpush", "/api/audit", "/api/audit?user=admin"):
        for scope in ("read", "update"):
            r = api(scope, "GET", path)
            check(f"{scope} token: GET {path} -> 403", r.status_code == 403 and f"API token ({scope}) is not allowed" in r.text, (r.status_code, r.text))
        r = api("full", "GET", path)
        check(f"full token: GET {path} -> 200", r.status_code == 200, (r.status_code, r.text))
    check("read token still reads the update history", api("read", "GET", "/api/system/history").status_code == 200)
    docs = web.get("/docs?lang=en").text
    check("API Docs say that a read Token has no notification channels / activity log", "every GET (view only), except notification channels and the activity log" in docs)
    ops = web.get("/openapi.json").json()["paths"]
    check("openapi: GET /api/audit and /api/notify need the full permission",
          all("Token permission: **full**" in ops[p]["get"]["description"] for p in ("/api/audit", "/api/notify")), ops["/api/audit"]["get"])

    # ---- che + lọc
    cases = {
        "telegram": ({"bot_token": "123456:AAtelegramSECRET", "chat_id": "42"}, ["AAtelegramSECRET"]),
        "webhook": ({"url": f"http://127.0.0.1:{HOOK}/hooks/webhookSECRET1?k=querySECRET22"}, ["webhookSECRET1", "querySECRET22"]),
        "ntfy": ({"server": f"http://127.0.0.1:{HOOK}", "topic": "topicSECRET3"}, ["topicSECRET3"]),
        "apprise": ({"server": f"http://127.0.0.1:{HOOK}", "key": "appriseSECRET4"}, ["appriseSECRET4"]),
        "signal": ({"server": f"http://127.0.0.1:{HOOK}", "number": "+84900000001", "recipients": "+84900000002,+84900000003"},
                   ["84900000001", "84900000002", "84900000003"]),
        "gotify": ({"server": "http://127.0.0.1:1", "app_token": "gotifySECRET5"}, ["gotifySECRET5"]),
        "email": ({"host": "127.0.0.1", "port": "1", "security": "none", "username": "u", "password": "mailSECRET6",
                   "sender": "a@b.c", "to": "d@e.f"}, ["mailSECRET6"]),
    }
    ids, details = {}, {}

    def send(ctype):
        cfg = cases[ctype][0]
        ids[ctype] = web.post("/api/notify/channels", json={"type": ctype, "name": ctype, "events": ["security"], "config": cfg}).json()["id"]
        details[ctype] = httpx.post(B + "/api/notify/test", json={"id": ids[ctype]}, cookies=dict(web.cookies), headers={"Origin": B},
                                    timeout=60, trust_env=False).json()

    # gửi song song: mỗi lỗi mạng được thử lại 3 lần (~12 giây)
    ts = [threading.Thread(target=send, args=(c,)) for c in cases]
    for t in ts:
        t.start()
        time.sleep(0.15)
    for t in ts:
        t.join()

    raw_channels = web.get("/api/notify").text
    audit = web.get("/api/audit?limit=500").text
    con = sqlite3.connect(D / next(p.name for p in D.glob("*.db")))
    db_audit = json.dumps(con.execute("SELECT * FROM audit_log").fetchall(), ensure_ascii=False, default=str)
    for ctype, (_, secrets) in cases.items():
        res = details[ctype]
        check(f"{ctype}: the send failed with a message", res["ok"] is False and len(res["detail"]) > 5, res)
        for where, text in (("reply", json.dumps(res)), ("channel list", raw_channels), ("activity log", audit), ("audit table", db_audit)):
            check(f"{ctype}: no secret in the {where}", not any(s in text for s in secrets), text[:1500])
    check("the reason is still readable", details["webhook"]["detail"].startswith("HTTP 400: Cannot POST "), details["webhook"])

    # ---- sửa kênh: ô trống giữ giá trị cũ
    def channel(cid):
        return next(c for c in web.get("/api/notify").json()["channels"] if c["id"] == cid)

    c = channel(ids["webhook"])
    check("webhook address is masked", c["config"]["url"] == "" and c["config"].get("has_url") is True, c)
    r = web.post("/api/notify/channels", json={**c, "name": "renamed"})
    again = web.post("/api/notify/test", json={"id": ids["webhook"]}).json()
    check("empty address on edit keeps the saved one", r.status_code == 200 and again["detail"].startswith("HTTP 400"), (r.text, again))
    c = channel(ids["apprise"])
    r = web.post("/api/notify/channels", json={**c, "config": {**c["config"], "urls": "json://127.0.0.1/x"}})
    c = channel(ids["apprise"])["config"]
    check("Apprise: new URLs replace the saved key", r.status_code == 200 and c.get("has_urls") and not c.get("has_key"), c)
finally:
    srv.terminate()
    srv.wait(10)
print(f"SUMMARY {sum(RESULTS)} / {len(RESULTS)}")
sys.exit(0 if all(RESULTS) else 1)
