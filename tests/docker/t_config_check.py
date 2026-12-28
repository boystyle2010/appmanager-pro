"""Chẩn đoán để báo lỗi (/api/config/diagnostics) không lộ bí mật; kiểm tra file .ampbak không đổi gì; giới hạn số lần thử
mật khẩu file; mốc xuất cho lời nhắc 30 ngày. Docker giả, không cần mạng.
Chạy: S=<thư mục tạm> python tests/docker/t_config_check.py (AMP_IMPL=go + AMP_GO: bản Go)."""
import http.server
import json
import os
import re
import sqlite3
import subprocess
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import httpx

ROOT = Path(__file__).resolve().parents[2]
sys.path[:0] = [str(ROOT), str(Path(__file__).resolve().parent)]
S = Path(os.environ["S"]).resolve()
PORT = int(os.environ.get("PORT", "8794"))
B = f"http://127.0.0.1:{PORT}"
D = S / "data"
D.mkdir(parents=True, exist_ok=True)
MARK = "SENTINEL7f3a"
PW = "Backup-Pass-2026"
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


CTRS = {f"id{i}": (n, {**lb, "note": MARK}) for i, (n, lb) in enumerate((
    ("web", {}), ("web-amp-old", {}), ("db-amp-old", {}), ("appmanager-pro-self-updater", {"appmanager-pro.helper": "self-update"})))}


class Docker(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        p = re.sub(r"^/v[\d.]+", "", self.path.split("?")[0])
        out, code = {"message": "no such thing"}, 404
        if p == "/_ping":
            out, code = "OK", 200
        elif p == "/version":
            out, code = {"ApiVersion": "1.44", "MinAPIVersion": "1.24", "Version": "27.0"}, 200
        elif p == "/containers/json":
            # container liên kết (--link) thấy thêm tên /web/web-amp-old: không phải container cũ thật
            out, code = [{"Id": i, "Names": ["/" + n] + (["/x/web-amp-old"] if n == "web" else []), "Labels": lb} for i, (n, lb) in CTRS.items()], 200
        elif p.split("/")[-1] == "json" and p.split("/")[2] in CTRS:
            i = p.split("/")[2]
            n, lb = CTRS[i]
            out, code = {"Id": i, "Name": "/" + n, "Image": "sha256:1", "State": {"Status": "exited"}, "HostConfig": {}, "Mounts": [],
                         "NetworkSettings": {}, "Config": {"Image": "x:1", "Labels": lb, "Env": [f"PASSWORD={MARK}"]}}, 200
        body = json.dumps(out).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_):
        pass


def dump():
    # notify_seen_updates: lần kiểm tra cập nhật đầu tiên sau khi khởi động tự ghi, không liên quan tới file đang thử
    c = sqlite3.connect(D / "appmanager.db")
    try:
        return "\n".join(x for x in c.iterdump() if "notify_seen_updates" not in x)
    finally:
        c.close()


def settings():
    return [x for x in dump().split("\n") if x.startswith('INSERT INTO "settings"')]


def sql(q, *a):
    c = sqlite3.connect(D / "appmanager.db", timeout=20)
    try:
        c.execute(q, a)
        c.commit()
    finally:
        c.close()


fake = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Docker)
threading.Thread(target=fake.serve_forever, daemon=True).start()
env = {**os.environ, "APP_DATA_DIR": str(D), "DOCKER_HOST": f"tcp://127.0.0.1:{fake.server_port}", "MY_SECRET": MARK, "AMP_GIT_SHA": MARK + "\ninjected: line", "AMP_BUILD_TIME": MARK, "TRUSTED_PROXIES": "127.0.0.1"}
srv = subprocess.Popen(argv(), cwd=ROOT, env=env, stdout=open(S / "server.log", "w"), stderr=subprocess.STDOUT)
try:
    for _ in range(120):
        try:
            httpx.get(B + "/login", timeout=2)
            break
        except Exception:
            time.sleep(0.5)
    h = {"Origin": B}
    web = httpx.Client(base_url=B, headers=h, timeout=60)
    login = {"username": "admin", "password": "Test-Passw0rd!x"}
    web.post("/api/auth/setup", json={**login, "confirm_password": login["password"]})
    web.post("/api/auth/login", json=login)
    # bí mật ở mọi nơi có thể
    st = web.get("/api/settings").json()["settings"]
    web.post("/api/settings", json={**st, "github_token": MARK + "-gh"})
    r = web.post("/api/notify/channels", json={"type": "webhook", "name": MARK, "config": {"url": f"http://127.0.0.1:9/{MARK}", "secret": MARK}, "events": ["update_failed"]})
    check("T0 webhook channel saved", r.status_code == 200, r.text)
    web.post("/api/servers", json={"name": MARK, "url": "http://127.0.0.1:9", "token": "amp_" + MARK + "z" * 30})
    token = {s: web.post("/api/tokens", json={"name": s, "scope": s}).json()["token"] for s in ("read", "update", "full")}
    hist = [("web", "success"), ("db", "failed"), ("cache", "rolled_back"), (f"bad name/{'n' * 80}", MARK)]
    for i in range(12):
        n, s = hist[i % 4]
        sql("INSERT INTO update_history (container_name, app_title, from_version, to_version, mode, status, message, log) VALUES (?,?,?,?,?,?,?,?)",
            n, MARK, MARK, MARK, "manual", s, f"/DATA/{MARK} failed", MARK)
    (D / "self-update-leftover.json").write_text(json.dumps({"name": MARK}))

    # --- chẩn đoán
    r = web.get("/api/config/diagnostics")
    t = r.text
    print(t)
    lines = t.splitlines()
    about = web.get("/api/about")
    ab = about.json()
    check("A1 about page: no environment value", about.status_code == 200 and MARK not in about.text and "injected" not in about.text, about.text)
    check("A2 about page: build of the running files, both fields kept", f"build: {ab.get('build') or 'unknown'}" in lines and (ab["runtime"] == "go" or ab.get("built") == "") and "built" in ab, about.text)
    check("D1 plain text, not cached", r.status_code == 200 and r.headers["content-type"].startswith("text/plain") and r.headers.get("cache-control") == "no-store", r.headers)
    check("D2 no secret, path, environment value or message in it", MARK not in t and "/DATA" not in t and str(D) not in t and "amp_" not in t, t)
    check("D3 only the fixed fields", [x.split(":")[0] for x in lines[1:12]] == [
        "version", "build", "runtime", "uptime", "secrets sealed", "database", "memory", "leftover -amp-old containers",
        "self-update helper containers", "self-update files", "last updates (newest first)"], lines)
    check("D4 leftovers counted, a link alias is not a container", "leftover -amp-old containers: 2" in lines and "self-update helper containers: 1" in lines, t)
    check("D5 leftover file seen", "self-update files: job no, progress no, result no, leftover yes" in lines, t)
    check("D6 memory and database size are numbers", re.search(r"^memory: \d+\.\d MB$", t, re.M) and re.search(r"^database: \d+\.\d MB, WAL (\d+\.\d MB|none)$", t, re.M), t)
    ups = [x for x in lines if x.startswith("- ")]
    check("D7 last 10 updates: name and result only, unknown values neutralised", len(ups) == 10 and ups[1:4] == ["- cache: rolled_back", "- db: failed", "- web: success"]
          and ups[0] == "- " + ("bad?name?" + "n" * 80)[:64] + ": other", ups)

    # --- quyền
    people = {}
    for role in ("viewer", "operator"):
        web.post("/api/users", json={"new": True, "username": role, "password": "Some-Passw0rd!1", "role": role})
        people[role] = httpx.Client(base_url=B, headers=h, timeout=60)
        people[role].post("/api/auth/login", json={"username": role, "password": "Some-Passw0rd!1"})
    got = {k: (c.get("/api/config/diagnostics").status_code, c.post("/api/config/inspect", json={"data": "x", "password": "y"}).status_code) for k, c in people.items()}
    for s, tk in token.items():
        x = {"headers": {"Authorization": "Bearer " + tk}}
        got["token " + s] = (httpx.get(B + "/api/config/diagnostics", **x).status_code, httpx.post(B + "/api/config/inspect", json={"data": "x", "password": "y"}, **x).status_code)
    check("P1 viewer, operator and every Token refused", set(got.values()) == {(403, 403)}, got)
    check("P2 signed out refused", httpx.get(B + "/api/config/diagnostics").status_code == 401)

    # --- mốc xuất
    sec = web.get("/api/config/sections").json()
    check("E1 never exported", sec["last_export"] == 0 and isinstance(sec["sealed"], bool), sec)
    web.post("/api/config/export", json={"password": PW, "sections": ["notify"]})
    check("E2 a partial export does not count", web.get("/api/config/sections").json()["last_export"] == 0)
    full = web.post("/api/config/export", json={"password": PW}).json()["data"]
    check("E3 a full export is remembered", abs(web.get("/api/config/sections").json()["last_export"] - time.time()) < 60)
    check("E4 the time is not part of the backup", "config_last_export" not in json.dumps(web.post("/api/config/inspect", json={"data": full, "password": PW}).json()))
    sql("UPDATE settings SET value = 'rubbish' WHERE key = 'config_last_export'")
    bad = web.get("/api/config/sections")
    check("E5 a broken export time counts as never exported", bad.status_code == 200 and bad.json()["last_export"] == 0, bad.text)

    # --- kiểm tra file
    before = dump()
    r = web.post("/api/config/inspect", json={"data": full, "password": PW})
    j = r.json()
    check("V1 summary: accounts, administrator, secrets (GitHub, webhook url + key, server, no more)", r.status_code == 200 and j["summary"]["accounts"]["count"] == 3
          and j["summary"]["accounts"]["admins"] == 1 and j["secrets"] == 4 and j["header"]["created"], r.text)
    check("V2 no secret value in the answer", MARK + "-gh" not in r.text and "amp_" + MARK not in r.text, r.text)
    check("V3 nothing in the database changed", dump() == before)

    def attempt(ip, pw="wrong-password", data=full, path="inspect"):
        return web.post(f"/api/config/{path}", json={"data": data, "password": pw, "sections": ["settings"]}, headers={"X-Forwarded-For": ip})

    r = attempt("10.0.0.1", data="{}")
    check("V4 not a backup file: clear message, not counted as a wrong password", r.status_code == 400 and "ampbak" in r.json()["detail"], r.text)
    with ThreadPoolExecutor(12) as pool:
        codes = sorted(x.status_code for x in pool.map(lambda _: attempt("10.0.0.2"), range(12)))
    check("L1 12 wrong passwords at once: 5 tried, the rest refused", codes == [400] * 5 + [429] * 7, codes)
    check("L2 then the right password is refused too, also for a restore", attempt("10.0.0.2", PW).status_code == 429 and attempt("10.0.0.2", PW, path="restore").status_code == 429)
    check("L3 another address is not affected", attempt("10.0.0.1", PW).status_code == 200)
    r = httpx.post(B + "/api/auth/login", json=login, headers={**h, "X-Forwarded-For": "10.0.0.2"})
    check("L4 signing in from that address still works", r.status_code == 200, r.text)
    for _ in range(4):
        attempt("10.0.0.3", path="restore")
    ok = attempt("10.0.0.3", PW).status_code
    for _ in range(4):
        attempt("10.0.0.3")
    check("L5 the right password starts the count again", ok == 200 and attempt("10.0.0.3", PW).status_code == 200)
    broken = json.loads(full)
    broken["data"] = ("B" if broken["data"][0] != "B" else "C") + broken["data"][1:]
    before = settings()
    r = attempt("10.0.0.4", PW, json.dumps(broken))
    check("V5 one changed byte: refused, nothing written", r.status_code == 400 and settings() == before, r.text)
    log = (S / "server.log").read_text()
    check("V6 no password in the server log or the activity log", PW not in log and "wrong-password" not in log and PW not in dump() and "wrong-password" not in dump())
finally:
    srv.terminate()
    srv.wait(20)
    fake.shutdown()
print(f"SUMMARY {sum(RESULTS)} / {len(RESULTS)}")
sys.exit(0 if all(RESULTS) else 1)
