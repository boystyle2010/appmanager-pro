"""A — đăng nhập, phiên, 2FA khi đăng nhập, khoá IP, Quản trị đầu tiên (docs/go/TESTS.md nhóm A; bước 1.3).
Tự khởi động máy chủ bản AMP_IMPL (AMP_PY / AMP_GO) trên thư mục dữ liệu mới."""
import base64
import hashlib
import hmac
import struct
import threading
import time

from lib import Server, check, summary

PW = "Test-Passw0rd!x"


def totp(secret: str, step: int) -> str:
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    d = hmac.new(key, struct.pack(">Q", step), hashlib.sha1).digest()
    o = d[-1] & 15
    return str((struct.unpack(">I", d[o:o + 4])[0] & 0x7FFFFFFF) % 1000000).zfill(6)


def setup(c, name="admin", pw=PW, confirm=None):
    return c.post("/api/auth/setup", json={"username": name, "password": pw, "confirm_password": pw if confirm is None else confirm})


def login(c, name="admin", pw=PW, ip=None, **extra):
    h = {"X-Forwarded-For": ip} if ip else {}
    return c.post("/api/auth/login", json={"username": name, "password": pw, **extra}, headers=h)


def set_cookie_of(r) -> str:
    return "; ".join(v for k, v in r.headers.multi_items() if k.lower() == "set-cookie")


srv = Server()
c = srv.client()

# ---- Quản trị đầu tiên ----
r = login(c, ip="10.0.0.1")
check("A-login-07", "login before any account → 401", r.status_code == 401 and r.json() == {"detail": "Invalid username or password"}, r.text)
for body, detail in (({"username": "ad", "password": PW, "confirm_password": PW}, "Username must be at least 3 chars and password at least 8 chars"),
                     ({"username": "admin", "password": "short", "confirm_password": "short"}, "Username must be at least 3 chars and password at least 8 chars"),
                     ({"username": "admin", "password": PW, "confirm_password": PW + "x"}, "Passwords do not match")):
    r = c.post("/api/auth/setup", json=body)
    check("A-setup-05", f"setup rejected: {detail}", r.status_code == 400 and r.json() == {"detail": detail}, r.text)
r = setup(c, name="bad name<")
check("A-setup-05b", "setup: invalid user name rejected (same rule as other accounts)", r.status_code == 400, r.text, py_bug="FIX-04")
if r.status_code == 200:  # bản Python đã tạo tài khoản lạ → dựng lại máy mới
    srv.destroy(); srv = Server(); c = srv.client()
r = setup(c, name="  admin  ")
check("A-setup-01", "setup creates the administrator", r.status_code == 200 and r.json() == {"ok": True}, r.text)
sc = set_cookie_of(r)
check("A-setup-01b", "setup sets a remembered session cookie", "amp_session=" in sc and "Max-Age=2592000" in sc and "HttpOnly" in sc, sc)
row = srv.sql("SELECT username, role, created_by FROM users")
check("A-setup-01c", "stored name trimmed, role admin", row == [("admin", "admin", "")], str(row))
r = c.get("/")
check("A-setup-01d", "dashboard opens with the setup cookie", r.status_code == 200 and "amp-build" in r.text, str(r.status_code))
r = c.get("/login")
check("A-setup-01e", "/login with a session → 302 /", r.status_code == 302 and r.headers["location"] == "/")
r = setup(c, name="second")
check("A-setup-03", "setup again (signed in) → 400 Admin already configured", r.status_code == 400 and r.json() == {"detail": "Admin already configured"}, r.text)
r = setup(srv.client(), name="third")
check("A-setup-03b", "setup again (anonymous) → 400", r.status_code == 400)
check("A-setup-03c", "audit has 'setup'", srv.sql("SELECT username, action FROM audit_log WHERE action='setup'") == [("admin", "setup")])
check("A-page-03", "login page after setup → authApp(false)", 'authApp(false)' in srv.client().get("/login").text)

# ---- 422 như FastAPI / Pydantic ----
v = srv.client()
cases = [
    ({}, [{"type": "missing", "loc": ["body", "username"], "msg": "Field required", "input": {}},
          {"type": "missing", "loc": ["body", "password"], "msg": "Field required", "input": {}}]),
    ({"username": 1, "password": "x"}, [{"type": "string_type", "loc": ["body", "username"], "msg": "Input should be a valid string", "input": 1}]),
    ({"username": "a", "password": "x", "remember": "maybe"}, [{"type": "bool_parsing", "loc": ["body", "remember"], "msg": "Input should be a valid boolean, unable to interpret input", "input": "maybe"}]),
    ({"username": "a", "password": "x", "remember": None}, [{"type": "bool_type", "loc": ["body", "remember"], "msg": "Input should be a valid boolean", "input": None}]),
    ({"username": "a", "password": "x", "otp": 5}, [{"type": "string_type", "loc": ["body", "otp"], "msg": "Input should be a valid string", "input": 5}]),
    ([1], [{"type": "model_attributes_type", "loc": ["body"], "msg": "Input should be a valid dictionary or object to extract fields from", "input": [1]}]),
]
for body, want in cases:
    r = v.post("/api/auth/login", json=body)
    check("H-err-01", f"422 for {body}", r.status_code == 422 and r.json() == {"detail": want}, r.text)
r = v.post("/api/auth/login", content=b"", headers={"Content-Type": "application/json"})
check("H-err-01b", "empty body → 422 missing body", r.status_code == 422 and r.json() == {"detail": [{"type": "missing", "loc": ["body"], "msg": "Field required", "input": None}]}, r.text)
r = v.post("/api/auth/login", content=b"nope", headers={"Content-Type": "application/json"})
check("H-err-01c", "invalid JSON → 422 json_invalid", r.status_code == 422 and r.json()["detail"][0]["type"] == "json_invalid", r.text)
r = v.post("/api/auth/login", content=b'{"username":"a","password":"x"}', headers={"Content-Type": "text/plain"})
check("H-err-01d", "text/plain body → 422 model_attributes_type", r.status_code == 422 and r.json()["detail"][0]["type"] == "model_attributes_type", r.text)

# ---- đăng nhập + cookie ----
r = login(v, ip="10.1.0.1", remember=False)
sc = set_cookie_of(r)
check("A-login-01a", "login ok → {ok, username, role}", r.status_code == 200 and r.json() == {"ok": True, "username": "admin", "role": "admin"}, r.text)
check("A-login-01b", "remember=false → Max-Age 12 h, HttpOnly, SameSite lax, Path /, no Secure",
      "Max-Age=43200" in sc and "HttpOnly" in sc and "samesite=lax" in sc.lower() and "Path=/" in sc and "Secure" not in sc, sc)
r = login(srv.client(), ip="10.1.0.1", remember=True)
check("A-login-01c", "remember=true → Max-Age 30 days", "Max-Age=2592000" in set_cookie_of(r))
r = srv.client(headers={"X-Forwarded-Proto": "https"}).post("/api/auth/login", json={"username": "admin", "password": PW})
check("A-login-01d", "X-Forwarded-Proto https → Secure cookie", "Secure" in set_cookie_of(r), set_cookie_of(r))
r = login(srv.client(), name="ADMIN", ip="10.1.0.2")
check("A-login-05", "user name is case-insensitive (canonical name returned)", r.status_code == 200 and r.json()["username"] == "admin", r.text)
row = srv.sql("SELECT last_ip, length(last_login) FROM users WHERE username='admin'")[0]
check("A-login-05b", "last_login / last_ip saved (client IP via trusted proxy)", row == ("10.1.0.2", 19), str(row))
check("A-login-05c", "audit 'login' with IP", ("admin", "10.1.0.2", "login", 1) in srv.sql("SELECT username, ip, action, ok FROM audit_log"))

# ---- khoá IP ----
lc = srv.client()
codes = [login(lc, pw="wrong", ip="10.2.0.1").status_code for _ in range(5)]
check("A-login-02a", "5 wrong passwords → 401 each", codes == [401] * 5, str(codes))
r = login(lc, ip="10.2.0.1")
check("A-login-02b", "6th attempt (even correct) → 429 locked 15 min", r.status_code == 429 and r.json() == {"detail": "Too many failed attempts. Try again in 15 minute(s)."}, r.text)
check("A-login-02c", "other IP not affected", login(lc, ip="10.2.0.2").status_code == 200)
check("A-login-02d", "audit login_failed + login_blocked", {"login_failed", "login_blocked"} <= {a for (a,) in srv.sql("SELECT action FROM audit_log WHERE ip='10.2.0.1'")})
srv.restart()
c = srv.client()
r = login(c, ip="10.2.0.1")
check("A-login-03", "lock survives a restart", r.status_code == 429, r.text)
r = login(c, ip="10.2.0.3")
check("A-login-03b", "success clears the counter", r.status_code == 200 and srv.sql("SELECT COUNT(*) FROM login_attempts WHERE ip='10.2.0.3'") == [(0,)])

# ---- phiên ----
cookie = c.cookies.get("amp_session")
s2 = srv.client()
s2.cookies.set("amp_session", cookie)
check("A-sess-00", "valid cookie → dashboard 200", s2.get("/").status_code == 200)
for desc, val in (("one char changed", cookie[:-3] + ("A" if cookie[-3] != "A" else "B") + cookie[-2:]), ("garbage", "abc.def.ghi"), ("empty", "")):
    s3 = srv.client(); s3.cookies.set("amp_session", val)
    r = s3.get("/")
    check("A-sess-02", f"cookie {desc} → redirect to /login", r.status_code == 302 and r.headers["location"] == "/login")
r = c.post("/api/auth/logout")
check("A-sess-04a", "logout → ok + cookie deleted", r.status_code == 200 and r.json() == {"ok": True} and 'amp_session=""' in set_cookie_of(r).replace("amp_session=;", 'amp_session="";') and "Max-Age=0" in set_cookie_of(r), set_cookie_of(r))
check("A-sess-04b", "old cookie still valid after logout (stateless sessions, same as Python)", s2.get("/").status_code == 200)
srv.sql("UPDATE users SET session_ver = session_ver + 1 WHERE username='admin'")
check("R-role-01", "session_ver bumped → old cookie rejected", s2.get("/").status_code == 302)
c = srv.client(); login(c, ip="10.3.0.1")
ok_before = c.get("/").status_code
srv.sql("UPDATE settings SET value='00' || value WHERE key='session_secret'")
check("A-sess-03", "session_secret changed → every session signed out", ok_before == 200 and c.get("/").status_code == 302)
srv.sql("UPDATE users SET disabled=1 WHERE username='admin'")
c = srv.client()
r = login(c, ip="10.3.0.2")
check("A-login-06", "disabled account → 403", r.status_code == 403 and r.json() == {"detail": "This account is disabled. Ask an administrator."}, r.text)
srv.sql("UPDATE users SET disabled=0 WHERE username='admin'")

# ---- 2FA khi đăng nhập ----
SECRET = "JBSWY3DPEHPK3PXP"
bk = ["ABCDE-FGHJK", "MNPQR-STUVW"]
hashes = [hashlib.sha256(x.replace("-", "").encode()).hexdigest() for x in bk]
srv.sql("UPDATE users SET totp_secret=?, totp_enabled=1, totp_last_step=0, backup_codes=? WHERE username='admin'",
        (SECRET, '["%s", "%s"]' % tuple(hashes)))
c = srv.client()
r = login(c, ip="10.4.0.1")
check("A-2fa-02a", "2FA on, no code → {ok:false, otp_required:true}", r.status_code == 200 and r.json() == {"ok": False, "otp_required": True}, r.text)
r = login(c, ip="10.4.0.1", otp="000000" if totp(SECRET, int(time.time()) // 30) != "000000" else "111111")
check("A-2fa-02b", "wrong code → 401 Invalid two-factor code", r.status_code == 401 and r.json() == {"detail": "Invalid two-factor code"}, r.text)
code = totp(SECRET, int(time.time()) // 30)
r = login(c, ip="10.4.0.2", otp=code)
check("A-2fa-02c", "right code → signed in", r.status_code == 200 and r.json()["ok"] is True, r.text)
r = login(srv.client(), ip="10.4.0.3", otp=code)
check("A-2fa-02d", "same code again (replay) → 401", r.status_code == 401, r.text)
r = login(srv.client(), ip="10.4.0.4", otp=bk[0].lower())
check("A-2fa-03a", "backup code (any case) works", r.status_code == 200, r.text)
r = login(srv.client(), ip="10.4.0.5", otp=bk[0])
check("A-2fa-03b", "backup code only once", r.status_code == 401, r.text)
left = srv.sql("SELECT backup_codes FROM users WHERE username='admin'")[0][0]
check("A-2fa-03c", "used code removed, list kept in Python format", left == '["%s"]' % hashes[1], left)
check("A-2fa-02e", "audit login detail 2FA", ("login", "2FA") in srv.sql("SELECT action, detail FROM audit_log WHERE username='admin'"))
srv.sql("UPDATE users SET totp_enabled=0 WHERE username='admin'")

# ---- FIX-03: thời gian trả lời như nhau dù tên không tồn tại ----
def t(name):
    best = 9e9
    for i in range(3):
        t0 = time.perf_counter(); login(srv.client(), name=name, pw="wrong", ip=f"10.5.{len(name)}.{i}"); best = min(best, time.perf_counter() - t0)
    return best
known, unknown = t("admin"), t("nobody-here")
check("A-login-08", f"unknown user takes as long as a wrong password ({unknown*1000:.0f} vs {known*1000:.0f} ms)", unknown > known * 0.5, py_bug="FIX-03")

# ---- 12 yêu cầu tạo Quản trị cùng lúc → đúng 1 ----
fresh = Server()
fc = fresh.client()
res = []
ths = [threading.Thread(target=lambda i=i: res.append(setup(fresh.client(), name=f"admin{i}").status_code)) for i in range(12)]
[x.start() for x in ths]; [x.join() for x in ths]
check("A-setup-02", "12 parallel setups → exactly one 200", sorted(res) == [200] + [400] * 11 and fresh.sql("SELECT COUNT(*) FROM users") == [(1,)], str(sorted(res)))

# ---- RESET_AUTH ----
fresh.restart(RESET_AUTH="true")
check("A-setup-04a", "RESET_AUTH → setup mode again", 'authApp(true)' in fresh.client().get("/login").text)
check("A-setup-04b", "settings kept", fresh.sql("SELECT value FROM settings WHERE key='backup_keep'") == [("3",)])
check("A-setup-04c", "new admin can be created", setup(fresh.client(), name="newadmin").status_code == 200)
fresh.restart(RESET_AUTH="true")
check("A-setup-04d", "RESET_AUTH still set on next start → accounts NOT removed again", fresh.sql("SELECT COUNT(*) FROM users") == [(1,)], py_bug="FIX-05")
fresh.restart()
fresh.restart(RESET_AUTH="true")
check("A-setup-04e", "set again after a start without it → resets again", fresh.sql("SELECT COUNT(*) FROM users") == [(0,)])
fresh.destroy()
srv.destroy()
summary()
