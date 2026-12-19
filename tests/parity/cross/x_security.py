"""X — 2FA + đổi mật khẩu chéo Python ↔ Go trên CÙNG thư mục dữ liệu (bước 1.4): 2FA bật ở bản này → bản kia hỏi mã,
nhận mã TOTP / mã dự phòng do bản này tạo, chặn dùng lại bước đã dùng; đổi mật khẩu ở bản này → phiên cũ (bản kia cấp)
hết hiệu lực. Cần AMP_PY + AMP_GO."""
import base64
import hashlib
import hmac
import struct
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import lib  # noqa: E402
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"
PW2 = "Cross-Passw0rd-2"


def totp(secret: str, step: int) -> str:
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    d = hmac.new(key, struct.pack(">Q", step), hashlib.sha1).digest()
    o = d[-1] & 15
    return str((struct.unpack(">I", d[o:o + 4])[0] & 0x7FFFFFFF) % 1000000).zfill(6)


def login(srv, ip, pw=PW, **kw):
    c = srv.client()
    c.headers["X-Forwarded-For"] = ip
    return c, c.post("/api/auth/login", json={"username": "boss", "password": pw, **kw})


for first, second in (("python", "go"), ("go", "python")):
    a = Server(first)
    ca = a.client()
    ca.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    secret = ca.post("/api/auth/2fa/setup").json()["secret"]
    step = int(time.time()) // 30
    codes = ca.post("/api/auth/2fa/enable", json={"code": totp(secret, step)}).json()["backup_codes"]
    a.stop()
    b = Server(second, data=a.data)
    _, r = login(b, "10.6.0.1")
    check("X-2fa-01", f"2FA enabled by {first} → {second} asks for the code", r.json() == {"ok": False, "otp_required": True}, r.text)
    _, r = login(b, "10.6.0.2", otp=totp(secret, step))
    check("X-2fa-02", f"TOTP step used in {first} refused by {second}", r.status_code == 401, r.text)
    cb, r = login(b, "10.6.0.3", otp=codes[0])
    check("X-2fa-03", f"backup code made by {first} works in {second}", r.status_code == 200 and r.json()["ok"] is True, r.text)
    r = cb.get("/api/auth/security")
    check("X-2fa-04", f"{second} counts {first}'s backup codes", r.json().get("backup_codes_left") == 7, r.text)
    old = cb.cookies.get("amp_session")
    r = cb.post("/api/auth/password", json={"current_password": PW, "new_password": PW2})
    check("X-pw-01", f"{second} changes the password", r.status_code == 200, r.text)
    b.stop()
    a = Server(first, data=a.data)
    stale = a.client(); stale.cookies.set("amp_session", old)
    check("X-pw-02", f"session revoked by {second}'s password change is refused by {first}", stale.get("/api/auth/me").status_code == 401)
    _, r = login(a, "10.6.0.4", pw=PW2, otp=codes[1])
    check("X-pw-03", f"password set by {second} + backup code → {first} login ok", r.status_code == 200 and r.json()["ok"] is True, r.text)
    a.destroy()
lib.IMPL = "go"
summary()
