"""A — bảo mật tài khoản của chính mình: 2FA (bật / tắt / mã dự phòng), đổi mật khẩu, /api/auth/me, /api/auth/security
(docs/go/TESTS.md nhóm A; bước 1.4). Tự khởi động máy chủ bản AMP_IMPL trên thư mục dữ liệu mới."""
import base64
import hashlib
import hmac
import os
import re
import struct
import subprocess
import tempfile
import time

import lib
from lib import Server, check, summary

PW = "Test-Passw0rd!x"
ROLES = ["admin", "operator", "viewer"]


def totp(secret: str, step: int) -> str:
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    d = hmac.new(key, struct.pack(">Q", step), hashlib.sha1).digest()
    o = d[-1] & 15
    return str((struct.unpack(">I", d[o:o + 4])[0] & 0x7FFFFFFF) % 1000000).zfill(6)


def now_step() -> int:
    return int(time.time()) // 30


_ip = [0]


def login(srv, name, pw=PW, **extra):
    _ip[0] += 1
    c = srv.client()
    c.headers["X-Forwarded-For"] = f"10.9.{_ip[0] // 250}.{_ip[0] % 250 + 1}"  # mỗi phiên một IP (lần sai tính theo IP)
    r = c.post("/api/auth/login", json={"username": name, "password": pw, **extra})
    return c, r


srv = Server()
anon = srv.client()
r = anon.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW})
assert r.status_code == 200, r.text
h = srv.sql("SELECT password_hash FROM users WHERE username='admin'")[0][0]
for name, role, src in (("oper", "operator", "local"), ("view", "viewer", "local"), ("ssouser", "viewer", "oidc")):
    srv.sql("INSERT INTO users (username, password_hash, role, auth_source, oidc_sub) VALUES (?, ?, ?, ?, ?)",
            (name, h, role, src, "https://idp|42" if src == "oidc" else ""))

# ---- chưa đăng nhập ----
anon = srv.client()
for method, path in (("GET", "/api/auth/me"), ("GET", "/api/auth/security"), ("POST", "/api/auth/2fa/setup"), ("POST", "/api/auth/password")):
    r = anon.request(method, path, json={} if method == "POST" else None)
    check("A-me-00", f"{method} {path} without session → 401 Unauthorized", r.status_code == 401 and r.json() == {"detail": "Unauthorized"}, r.text)

# ---- /api/auth/me + /api/auth/security mọi vai trò ----
sessions = {}
for name, role, src in (("admin", "admin", "local"), ("oper", "operator", "local"), ("view", "viewer", "local"), ("ssouser", "viewer", "oidc")):
    c, r = login(srv, name)
    assert r.status_code == 200, r.text
    sessions[name] = c
    r = c.get("/api/auth/me")
    check("A-me-01", f"/api/auth/me for {name}", r.status_code == 200 and r.json() == {"username": name, "role": role, "roles": ROLES, "auth_source": src}, r.text)
    r = c.get("/api/auth/security")
    check("A-me-01b", f"/api/auth/security for {name}", r.status_code == 200 and r.json() == {"username": name, "totp_enabled": False, "backup_codes_left": 0}, r.text)
srv.sql("UPDATE users SET role='' WHERE username='oper'")
r = sessions["oper"].get("/api/auth/me")
check("A-me-02", "empty role column → reported as admin (old databases)", r.status_code == 200 and r.json()["role"] == "admin", r.text)
srv.sql("UPDATE users SET role='operator' WHERE username='oper'")
srv.sql("UPDATE users SET backup_codes='not json' WHERE username='view'")
r = sessions["view"].get("/api/auth/security")
check("A-me-03", "broken backup_codes column → 0 left (no 500)", r.status_code == 200 and r.json()["backup_codes_left"] == 0, r.text)
srv.sql("UPDATE users SET backup_codes='[]' WHERE username='view'")

# ---- 2FA: setup / enable (vai trò Chỉ xem cũng tự bật được cho mình) ----
v = sessions["view"]
r = v.post("/api/auth/2fa/enable", json={"code": "123456"})
check("A-2fa-01a", "enable before setup → 400", r.status_code == 400 and r.json() == {"detail": "Start the 2FA setup first"}, r.text)
r = v.post("/api/auth/2fa/enable", json={})
check("A-2fa-01b", "enable without code → 422 missing", r.status_code == 422 and r.json()["detail"][0]["loc"] == ["body", "code"], r.text)
r = v.post("/api/auth/2fa/setup")
js = r.json() if r.status_code == 200 else {}
secret = js.get("secret", "")
check("A-2fa-05a", "setup → secret (32 base32 chars), uri, qr_svg", r.status_code == 200 and sorted(js) == ["qr_svg", "secret", "uri"] and re.fullmatch(r"[A-Z2-7]{32}", secret) is not None, r.text[:300])
check("A-2fa-05b", "otpauth URI with issuer / name", js.get("uri") == f"otpauth://totp/AppManager%20Pro%3Aview?secret={secret}&issuer=AppManager%20Pro&digits=6&period=30", js.get("uri"))
svg = js.get("qr_svg", "")
check("A-2fa-05c", "QR is an SVG in segno layout (version 7 = 49 modules × 5 px for this URI, dark #0f172a on white)",
      svg.startswith('<?xml version="1.0" encoding="utf-8"?>\n<svg xmlns="http://www.w3.org/2000/svg" width="245" height="245" class="segno"><g transform="scale(5)"><path fill="#fff" d="M0 0h49v49h-49z"/><path class="qrline" stroke="#0f172a" d="M2 2.5h7')
      and svg.endswith('"/></g></svg>\n'), svg[:200])
row = srv.sql("SELECT totp_pending, totp_enabled, totp_secret FROM users WHERE username='view'")[0]
check("A-2fa-01c", "setup stores the secret as pending only", row == (secret, 0, ""), str(row))
r = v.post("/api/auth/2fa/setup")
secret2 = r.json().get("secret", "") if r.status_code == 200 else ""
check("A-2fa-01d", "setup again before enabling → new secret replaces the pending one", secret2 and secret2 != secret and srv.sql("SELECT totp_pending FROM users WHERE username='view'")[0][0] == secret2)
secret = secret2
wrong = "000000" if totp(secret, now_step()) != "000000" else "111111"
r = v.post("/api/auth/2fa/enable", json={"code": wrong})
check("A-2fa-01e", "enable with a wrong code → 400", r.status_code == 400 and r.json() == {"detail": "Invalid code — check the time on your phone and try again"}, r.text)
step = now_step()
r = v.post("/api/auth/2fa/enable", json={"code": totp(secret, step)[:3] + " " + totp(secret, step)[3:]})
js = r.json() if r.status_code == 200 else {}
codes = js.get("backup_codes", [])
check("A-2fa-01f", "enable with the right code (spaces allowed) → ok + 8 backup codes",
      r.status_code == 200 and js.get("ok") is True and len(codes) == 8 and all(re.fullmatch(r"[A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5}", x) for x in codes) and len(set(codes)) == 8, r.text)
row = srv.sql("SELECT totp_secret, totp_enabled, totp_pending, totp_last_step >= ? FROM users WHERE username='view'", (step - 1,))[0]
check("A-2fa-01g", "enabled: secret moved, pending cleared, used step remembered", row == (secret, 1, "", 1), str(row))
if srv.impl == "go":
    raw = srv.sql_raw("SELECT totp_secret FROM users WHERE username='view'") + srv.sql_raw("SELECT value FROM settings WHERE key='session_secret'")
    check("A-seal-01", "2FA secret and session key are encrypted on disk", len(raw) == 2 and all(lib.go_server.is_sealed(v) for (v,) in raw), str(len(raw)))
    with tempfile.TemporaryDirectory(prefix="amp-nomount-") as tmp:
        os.makedirs(f"{tmp}/data"); os.makedirs(f"{tmp}/secret")
        try:
            p = subprocess.run([lib.GO, "-listen", "127.0.0.1:0"], capture_output=True, text=True, timeout=15,
                               env={**os.environ, "APP_DATA_DIR": f"{tmp}/data", "APP_SECRET_DIR": f"{tmp}/secret"})
            out = p.stdout + p.stderr
            check("A-seal-02", "a key folder that is not its own mount → refuses to start, creates no key",
                  p.returncode != 0 and "is not its own mount" in out and not os.listdir(f"{tmp}/secret"), out[-300:])
        except subprocess.TimeoutExpired:
            check("A-seal-02", "a key folder that is not its own mount → refuses to start, creates no key", False, "it started")
stored = srv.sql("SELECT backup_codes FROM users WHERE username='view'")[0][0]
check("A-2fa-01h", "backup codes stored as SHA-256 in Python JSON list format",
      stored == "[" + ", ".join('"%s"' % hashlib.sha256(x.replace("-", "").encode()).hexdigest() for x in codes) + "]", stored[:120])
check("A-2fa-01i", "audit 2fa_enabled", ("view", "2fa_enabled", 1) in srv.sql("SELECT username, action, ok FROM audit_log"))
r = v.post("/api/auth/2fa/setup")
check("A-2fa-01j", "setup while enabled → 400", r.status_code == 400 and r.json() == {"detail": "Two-factor authentication is already enabled"}, r.text)
r = v.get("/api/auth/security")
check("A-2fa-01k", "security shows 2FA on + 8 codes", r.json() == {"username": "view", "totp_enabled": True, "backup_codes_left": 8}, r.text)
_, r = login(srv, "view")
check("A-2fa-01l", "login now asks for the code", r.json() == {"ok": False, "otp_required": True}, r.text)

# ---- mã dự phòng ----
r = v.post("/api/auth/2fa/backup-codes", json={"code": wrong})
check("A-2fa-03d", "new backup codes with a wrong code → 400 Invalid code", r.status_code == 400 and r.json() == {"detail": "Invalid code"}, r.text)
r = v.post("/api/auth/2fa/backup-codes", json={"code": codes[0].lower()})
new_codes = r.json().get("backup_codes", []) if r.status_code == 200 else []
check("A-2fa-03e", "new backup codes using a backup code → ok + 8 new codes", r.status_code == 200 and len(new_codes) == 8 and not set(new_codes) & set(codes), r.text)
r = v.post("/api/auth/2fa/backup-codes", json={"code": codes[1]})
check("A-2fa-03f", "old set no longer valid after regenerating", r.status_code == 400, r.text)
check("A-2fa-03g", "audit 2fa_backup_codes_regenerated", ("view", "2fa_backup_codes_regenerated") in srv.sql("SELECT username, action FROM audit_log"))
_, r = login(srv, "view", otp=new_codes[2])
check("A-2fa-03h", "new backup code signs in once", r.status_code == 200 and r.json()["ok"] is True, r.text)
r = v.get("/api/auth/security")
check("A-2fa-03i", "backup_codes_left counts down", r.json()["backup_codes_left"] == 7, r.text)
nxt = now_step() + 1
r = v.post("/api/auth/2fa/backup-codes", json={"code": totp(secret, nxt)})
check("A-2fa-03j", "TOTP code (next step) accepted for new backup codes", r.status_code == 200, r.text)
codes = r.json().get("backup_codes", []) if r.status_code == 200 else ["NONE"]
r = v.post("/api/auth/2fa/backup-codes", json={"code": totp(secret, nxt)})
check("A-2fa-03k", "same TOTP code again (replay) → 400", r.status_code == 400, r.text)
r = sessions["oper"].post("/api/auth/2fa/backup-codes", json={"code": "123456"})
check("A-2fa-03l", "new backup codes when 2FA is off → 400 Invalid code", r.status_code == 400 and r.json() == {"detail": "Invalid code"}, r.text)

# ---- tắt 2FA ----
v.headers["X-Forwarded-For"] = "10.7.0.1"  # IP mới: các lần sai ở trên đã gần tới ngưỡng khoá (FIX-08)
cur = srv.sql("SELECT backup_codes FROM users WHERE username='view'")[0][0]
r = v.post("/api/auth/2fa/disable", json={"password": "wrong-password", "code": codes[0]})
check("A-2fa-04a", "disable with a wrong password (valid backup code) → 400", r.status_code == 400 and r.json() == {"detail": "Wrong password or code"}, r.text)
r = v.post("/api/auth/2fa/disable", json={"password": PW, "code": wrong})
check("A-2fa-04b", "disable with a wrong code → 400", r.status_code == 400 and r.json() == {"detail": "Wrong password or code"}, r.text)
r = v.post("/api/auth/2fa/disable", json={"password": PW})
check("A-2fa-04c", "disable without code → 422", r.status_code == 422, r.text)
check("A-2fa-04d", "still enabled, audit 2fa_disable_failed (ok=0)",
      srv.sql("SELECT totp_enabled FROM users WHERE username='view'") == [(1,)] and ("view", "2fa_disable_failed", 0) in srv.sql("SELECT username, action, ok FROM audit_log"))
last = srv.sql("SELECT totp_last_step FROM users WHERE username='view'")[0][0]
r = v.post("/api/auth/2fa/disable", json={"password": PW, "code": totp(secret, last)})
check("A-2fa-03k2", "TOTP of a step already used → refused", r.status_code == 400, r.text)
r = v.post("/api/auth/2fa/setup")
check("A-2fa-04e", "(setup while still on → 400)", r.status_code == 400)
r = v.post("/api/auth/2fa/disable", json={"password": PW, "code": codes[0]})
check("A-2fa-04f", "disable with password + backup code → ok (code not used up by the failed tries)", r.status_code == 200 and r.json() == {"ok": True}, r.text)
row = srv.sql("SELECT totp_secret, totp_enabled, totp_last_step, backup_codes, totp_pending FROM users WHERE username='view'")[0]
check("A-2fa-04g", "2FA data cleared", row == ("", 0, 0, "[]", ""), str(row))
check("A-2fa-04h", "audit 2fa_disabled", ("view", "2fa_disabled", 1) in srv.sql("SELECT username, action, ok FROM audit_log"))
_, r = login(srv, "view")
check("A-2fa-04i", "login without code again", r.status_code == 200 and r.json()["ok"] is True, r.text)

# ---- đổi mật khẩu ----
a, _ = login(srv, "oper")
b, _ = login(srv, "oper")
adm = sessions["admin"]
r = a.post("/api/auth/password", json={"current_password": "nope-nope", "new_password": "N3w-password!"})
check("A-pw-04a", "wrong current password → 400", r.status_code == 400 and r.json() == {"detail": "Current password is incorrect"}, r.text)
r = a.post("/api/auth/password", json={"current_password": PW, "new_password": "short"})
check("A-pw-04b", "new password < 8 chars → 400", r.status_code == 400 and r.json() == {"detail": "Password must be at least 8 characters"}, r.text)
r = a.post("/api/auth/password", json={"current_password": PW, "new_password": "ẞẞẞẞẞẞẞẞ"})
check("A-pw-04c", "8 non-ASCII characters are enough (counted as characters, not bytes)", r.status_code == 200, r.text)
check("A-pw-04d", "this device stays signed in (new cookie)", r.status_code == 200 and "amp_session=" in r.headers.get("set-cookie", "") and a.get("/api/auth/me").status_code == 200)
check("A-pw-04e", "other device of the same user signed out", b.get("/api/auth/me").status_code == 401)
check("A-pw-04f", "other users not affected", adm.get("/api/auth/me").status_code == 200)
check("A-pw-04g", "new cookie is a remembered one (30 days)", "Max-Age=2592000" in r.headers.get("set-cookie", ""), r.headers.get("set-cookie", ""))
_, r = login(srv, "oper")
check("A-pw-04h", "old password no longer works", r.status_code == 401)
_, r = login(srv, "oper", pw="ẞẞẞẞẞẞẞẞ")
check("A-pw-04i", "new password works", r.status_code == 200 and r.json()["ok"] is True, r.text)
acts = srv.sql("SELECT action, ok FROM audit_log WHERE username='oper'")
check("A-pw-04j", "audit password_change_failed (ok=0) + password_changed", ("password_change_failed", 0) in acts and ("password_changed", 1) in acts, str(acts))
r = a.post("/api/auth/password", json={"current_password": "x"})
check("A-pw-04k", "missing new_password → 422", r.status_code == 422 and r.json()["detail"][0]["loc"] == ["body", "new_password"], r.text)

# ---- FIX-07: tài khoản SSO không bật 2FA ở AppManager ----
r = sessions["ssouser"].post("/api/auth/2fa/setup")
check("A-2fa-06", "SSO account: 2FA setup refused (2FA is at the identity provider; SSO sign-in never asks for it)",
      r.status_code == 400 and srv.sql("SELECT totp_pending FROM users WHERE username='ssouser'")[0][0] in ("", None), r.text, py_bug="FIX-07")

# ---- FIX-08: dò mật khẩu qua phiên đã đăng nhập cũng bị khoá IP ----
z, _ = login(srv, "admin")
hdr = {"X-Forwarded-For": "10.8.0.1"}
codes_ = [z.post("/api/auth/password", json={"current_password": f"guess-{i}", "new_password": "Whatever-123"}, headers=hdr).status_code for i in range(5)]
r = z.post("/api/auth/password", json={"current_password": PW, "new_password": "Whatever-123"}, headers=hdr)
check("A-pw-05", "5 wrong current passwords → 6th try 429 (counted like sign-in failures)", codes_ == [400] * 5 and r.status_code == 429, f"{codes_} {r.status_code} {r.text}", py_bug="FIX-08")
r = z.post("/api/auth/login", json={"username": "admin", "password": PW}, headers=hdr)
check("A-pw-05b", "same lock blocks sign-in from that IP", r.status_code == 429, r.text, py_bug="FIX-08")
srv.destroy()
summary()
