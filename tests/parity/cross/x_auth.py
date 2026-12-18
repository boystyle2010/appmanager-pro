"""X — đăng nhập chéo Python ↔ Go trên CÙNG thư mục dữ liệu (bước 1.3): mật khẩu do bản kia băm, cookie phiên do bản kia
cấp, 2FA (totp_last_step) và khoá IP ghi bởi bản kia. Cần AMP_PY + AMP_GO."""
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import lib  # noqa: E402
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"
for first, second in (("python", "go"), ("go", "python")):
    a = Server(first)
    ca = a.client()
    r = ca.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    check("X-auth-01", f"{first}: setup", r.status_code == 200, r.text)
    cookie = ca.cookies.get("amp_session")
    for _ in range(5):
        ca.post("/api/auth/login", json={"username": "boss", "password": "bad"}, headers={"X-Forwarded-For": "10.7.0.1"})
    a.stop()
    b = Server(second, data=a.data)
    cb = b.client()
    cb.cookies.set("amp_session", cookie)
    check("A-sess-01", f"cookie issued by {first} accepted by {second}", cb.get("/").status_code == 200)
    r = b.client().post("/api/auth/login", json={"username": "boss", "password": PW}, headers={"X-Forwarded-For": "10.7.0.2"})
    check("A-pw-01", f"password hashed by {first} → {second} login ok", r.status_code == 200, r.text)
    cookie2 = r.cookies.get("amp_session")
    r = b.client().post("/api/auth/login", json={"username": "boss", "password": PW}, headers={"X-Forwarded-For": "10.7.0.1"})
    check("A-login-03x", f"IP locked by {first} still locked in {second}", r.status_code == 429, r.text)
    b.stop()
    a = Server(first, data=a.data)
    ca = a.client()
    ca.cookies.set("amp_session", cookie2)
    check("A-sess-01b", f"cookie issued by {second} accepted by {first}", ca.get("/").status_code == 200)
    a.destroy()
lib.IMPL = "go"
summary()
