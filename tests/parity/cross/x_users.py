"""X — tài khoản + nhật ký chéo Python ↔ Go trên CÙNG thư mục dữ liệu (bước 1.5): tài khoản do bản này tạo / sửa đăng nhập
được ở bản kia (kể cả session_ver kiểu mới của Go — FIX-09), /api/users và /api/audit của hai bản trả GIỐNG HỆT nhau
(thứ tự khoá, giờ dạng chuỗi SQLite). Cần AMP_PY + AMP_GO."""
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import lib  # noqa: E402
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"


def login(srv, name, ip, pw=PW):
    c = srv.client()
    c.headers["X-Forwarded-For"] = ip
    return c, c.post("/api/auth/login", json={"username": name, "password": pw})


for first, second in (("python", "go"), ("go", "python")):
    a = Server(first)
    ca = a.client()
    ca.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    ca.post("/api/users", json={"username": "op1", "role": "operator", "password": PW, "new": True})
    ca.post("/api/users", json={"username": "gone", "role": "viewer", "password": PW, "new": True})
    ca.post("/api/users/delete", json={"username": "gone"})
    oc, _ = login(a, "op1", "10.40.0.1")
    op_cookie = oc.cookies.get("amp_session")
    users_a = ca.get("/api/users").text
    audit_a = ca.get("/api/audit").text
    boss_cookie = ca.cookies.get("amp_session")
    a.stop()
    b = Server(second, data=a.data)
    cb = b.client(); cb.cookies.set("amp_session", boss_cookie)
    check("X-user-01", f"/api/users identical byte for byte ({first} → {second})", cb.get("/api/users").text == users_a, users_a[:200])
    check("X-audit-01", f"/api/audit identical byte for byte ({first} → {second})", cb.get("/api/audit").text == audit_a, audit_a[:200])
    s = b.client(); s.cookies.set("amp_session", op_cookie)
    check("X-user-02", f"session of an account made by {first} accepted by {second}", s.get("/api/auth/me").json().get("role") == "operator")
    _, r = login(b, "op1", "10.40.0.2")
    check("X-user-03", f"account made by {first} signs in on {second}", r.status_code == 200 and r.json()["role"] == "operator", r.text)
    r = cb.post("/api/users", json={"username": "op1", "role": "viewer"})
    check("X-user-04", f"{second} edits {first}'s account → its session ends", r.status_code == 200 and s.get("/api/auth/me").status_code == 401, r.text)
    cb.post("/api/users", json={"username": "nvu", "role": "operator", "password": PW, "new": True})
    nc, r = login(b, "nvu", "10.40.0.3")
    nv_cookie = nc.cookies.get("amp_session")
    b.stop()
    a = Server(first, data=a.data)
    n2 = a.client(); n2.cookies.set("amp_session", nv_cookie)
    check("X-user-05", f"session of an account made by {second} accepted by {first}", n2.get("/api/auth/me").status_code == 200)
    _, r = login(a, "nvu", "10.40.0.4")
    check("X-user-06", f"account made by {second} signs in on {first}", r.status_code == 200, r.text)
    a.destroy()
lib.IMPL = "go"
summary()
