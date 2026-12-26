"""X — Token + tài liệu API chéo Python ↔ Go (bước 1.6): Token do bản này tạo dùng được ở bản kia (và bản kia ghi lại
last_used mà giữ đúng dữ liệu cũ), /api/tokens + /api/health giống nhau; /openapi.json và /docs của hai bản GIỐNG HỆT
nhau từng byte (ảnh chụp lược đồ của bản Go cũ → test này báo: chạy python scripts/gen_openapi.py). Cần AMP_PY + AMP_GO."""
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"


def admin(srv):
    c = srv.client(headers={"X-Forwarded-For": "10.60.0.1"})
    c.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    return c


# ---- Token chéo trên cùng thư mục dữ liệu ----
for first, second in (("python", "go"), ("go", "python")):
    a = Server(first)
    ca = admin(a)
    t1 = ca.post("/api/tokens", json={"name": "ha", "scope": "read", "days": 3, "ips": "127.0.0.0/8 10.0.0.0/8"}).json()["token"]
    ca.post("/api/tokens", json={"name": "old", "scope": "full"})
    list_a = ca.get("/api/tokens").text
    cookie = ca.cookies.get("amp_session")
    a.stop()
    b = Server(second, data=a.data)
    cb = b.client(); cb.cookies.set("amp_session", cookie)
    check("X-tok-01", f"/api/tokens identical byte for byte ({first} → {second})", cb.get("/api/tokens").text == list_a, list_a[:200])
    r = b.client(headers={"Authorization": f"Bearer {t1}", "X-Forwarded-For": "10.1.2.3"}).get("/api/system/history?limit=1")
    check("X-tok-02", f"token made by {first} works on {second} (IP list kept)", r.status_code == 200, r.text)
    r = b.client(headers={"Authorization": f"Bearer {t1}", "X-Forwarded-For": "192.168.9.9"}).get("/api/system/history?limit=1")
    check("X-tok-03", f"IP limit made by {first} enforced by {second}", r.status_code == 403, r.text)
    after = json.loads(b.sql("SELECT value FROM settings WHERE key='api_tokens'")[0][0])
    before = json.loads(list_a)["tokens"]
    check("X-tok-04", f"{second} rewrote last_used without changing the other fields",
          [(t["id"], t["name"], t["created"], t["expires"], t["ips"]) for t in after] ==
          [(t["id"], t["name"], t["created"], t["expires"], t["ips"]) for t in before] and after[0]["last_ip"] == "10.1.2.3", str(after)[:300])
    b.stop()
    a.start()
    ca2 = a.client(); ca2.cookies.set("amp_session", cookie)
    r = ca2.get("/api/tokens").json()["tokens"][0]
    check("X-tok-05", f"{first} reads the token after {second} touched it", r["last_ip"] == "10.1.2.3" and r["last_used"] > 0, str(r))
    a.destroy()

# ---- /openapi.json + /docs giống nhau từng byte ----
py, go = Server("python"), Server("go")
cp, cg = admin(py), admin(go)


def same(code, desc, path, **kw):
    hp = kw.pop("headers", {})
    rp = cp.get(path, headers=hp, **kw)
    rg = cg.get(path, headers=hp, **kw)
    tp = rp.text.replace(py.host, "HOST")
    tg = rg.text.replace(go.host, "HOST")
    detail = ""
    if tp != tg:
        i = next((i for i, (x, y) in enumerate(zip(tp, tg)) if x != y), min(len(tp), len(tg)))
        detail = f"first difference at {i}: python={tp[i - 60:i + 60]!r} go={tg[i - 60:i + 60]!r}"
    check(code, desc, rp.status_code == rg.status_code == 200 and tp == tg and rp.headers["content-type"] == rg.headers["content-type"], detail)


same("X-docs-01", "/openapi.json identical (snapshot up to date)", "/openapi.json")
tp = cp.post("/api/tokens", json={"name": "t", "scope": "read"}).json()["token"]
tg = cg.post("/api/tokens", json={"name": "t", "scope": "read"}).json()["token"]
rp = py.client(headers={"Authorization": f"Bearer {tp}"}).get("/openapi.json")
rg = go.client(headers={"Authorization": f"Bearer {tg}"}).get("/openapi.json")
check("X-docs-02", "/openapi.json with a Token identical", rp.status_code == rg.status_code == 200 and rp.content == rg.content)
same("X-docs-03", "/docs (English) identical", "/docs")
same("X-docs-04", "/docs?lang=vi identical", "/docs", params={"lang": "vi"})
same("X-docs-05", "/docs Accept-Language vi identical", "/docs", headers={"Accept-Language": "vi"})
same("X-docs-06", "/docs?embed=1 identical", "/docs", params={"embed": "1", "lang": "en"})
same("X-docs-07", "/docs with X-Forwarded-Proto: https identical", "/docs", headers={"X-Forwarded-Proto": "https"})
same("X-docs-08", "/docs with two X-Forwarded-Proto headers (last wins) identical", "/docs",
     headers=[("X-Forwarded-Proto", "https"), ("X-Forwarded-Proto", "http")])
py.destroy(); go.destroy()

# FORWARDED_ALLOW_IPS khác → X-Forwarded-Proto từ 127.0.0.1 không được tin
py, go = Server("python", FORWARDED_ALLOW_IPS="10.9.9.9"), Server("go", FORWARDED_ALLOW_IPS="10.9.9.9")
cp, cg = admin(py), admin(go)
same("X-docs-10", "/docs with untrusted X-Forwarded-Proto identical (stays http)", "/docs", headers={"X-Forwarded-Proto": "https"})
check("X-docs-10b", "untrusted peer: scheme stays http", f"http://{go.host}/api/health" in cg.get("/docs", headers={"X-Forwarded-Proto": "https"}).text)
py.destroy(); go.destroy()
py, go = Server("python", FORWARDED_ALLOW_IPS="*"), Server("go", FORWARDED_ALLOW_IPS="*")
cp, cg = admin(py), admin(go)
same("X-docs-11", "/docs with FORWARDED_ALLOW_IPS=* identical", "/docs", headers={"X-Forwarded-Proto": "wss"})
py.destroy(); go.destroy()
summary()
