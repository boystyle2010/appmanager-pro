"""X — sao lưu cấu hình `.ampbak` (bước 3.5): file do bản Python tạo → bản Go mở + khôi phục (đăng nhập bằng mật khẩu cũ,
Token dùng được) và ngược lại; hai bản trên CÙNG thư mục dữ liệu cho GET /api/config/sections giống từng byte (trừ phần
`safety` khi chưa có); bản tự lưu do Go viết mở được ở Python. Cần AMP_PY + AMP_GO."""
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"
BAK = "cross backup 1"


def same(code, desc, a, b):
    check(code, desc, a == b, f"\npy: {a!r}"[:900] + f"\ngo: {b!r}"[:900])


def setup(srv, name):
    c = srv.client()
    c.post("/api/auth/setup", json={"username": name, "password": PW, "confirm_password": PW})
    return c


servers = []
try:
    py = Server("python")
    servers.append(py)
    cp = setup(py, "boss")
    cp.post("/api/users", json={"new": True, "username": "Anh2", "password": PW, "role": "operator"})
    tok = cp.post("/api/tokens", json={"name": "ci", "scope": "read"}).json()["token"]
    cp.post("/api/notify/settings", json={"quiet_enabled": True, "quiet_start": "22:00", "quiet_end": "07:00"})
    cp.post("/api/apps/web/prefs", json={"auto_update": True, "policy": {"level": "minor", "min_age_days": 2, "days": [0], "time": "03:00"}})
    go = Server("go", data=py.data)
    servers.append(go)
    cg = go.client()
    cg.cookies.set("amp_session", cp.cookies.get("amp_session"))
    same("X-cfg-01", "same data dir → GET /api/config/sections identical", cp.get("/api/config/sections").text, cg.get("/api/config/sections").text)
    ep = cp.post("/api/config/export", json={"password": BAK}).json()
    eg = cg.post("/api/config/export", json={"password": BAK}).json()
    same("X-cfg-02", "inspect of the Python file and of the Go file identical (on either side)",
         (cp.post("/api/config/inspect", json={"data": ep["data"], "password": BAK}).json()["summary"],
          cg.post("/api/config/inspect", json={"data": ep["data"], "password": BAK}).json()["summary"]),
         (cp.post("/api/config/inspect", json={"data": eg["data"], "password": BAK}).json()["summary"],
          cg.post("/api/config/inspect", json={"data": eg["data"], "password": BAK}).json()["summary"]))
    hp, hg = json.loads(ep["data"]), json.loads(eg["data"])
    same("X-cfg-03", "same file layout (keys, sections, kdf)", (list(hp), hp["sections"], {k: v for k, v in hp["kdf"].items() if k != "salt"}),
         (list(hg), hg["sections"], {k: v for k, v in hg["kdf"].items() if k != "salt"}))
    for src, file_, impl in (("python", ep["data"], "go"), ("go", eg["data"], "python")):
        dst = Server(impl)
        servers.append(dst)
        cd = setup(dst, "temp")
        r = cd.post("/api/config/restore", json={"data": file_, "password": BAK, "sections": ["accounts", "tokens", "notify", "app_rules"]})
        ok = r.status_code == 200 and r.json()["signed_out"] is True
        c2 = dst.client()
        lr = c2.post("/api/auth/login", json={"username": "ANH2", "password": PW})
        tr = dst.client(headers={"Authorization": f"Bearer {tok}"}).get("/api/settings")
        check(f"X-cfg-04-{src}2{impl}", f"file made by {src} restored on {impl}: Anh2 signs in (any case), Token works, quiet hours + rule kept",
              ok and lr.status_code == 200 and tr.status_code == 200
              and dst.sql("SELECT value FROM settings WHERE key='notify_quiet_start'") == [("22:00",)]
              and dst.sql("SELECT container_name, auto_update FROM app_prefs") == [("web", 1)], f"{r.text} {lr.text} {tr.status_code}")
        name = r.json().get("safety_backup", "")
        raw = (Path(dst.data) / "config-backups" / name).read_text() if name else ""
        other = py if impl == "go" else go
        r2 = (cp if other is py else cg).post("/api/config/inspect", json={"data": raw, "password": BAK})
        check(f"X-cfg-05-{impl}", f"automatic copy written by {impl} opens on the other version (holds 'temp')",
              r2.status_code == 200 and r2.json()["summary"]["accounts"]["items"][0]["username"] == "temp", r2.text[:300])
finally:
    for s in reversed(servers):
        s.stop()
    for s in servers:
        if s is not servers[1]:
            s.destroy()
summary()
