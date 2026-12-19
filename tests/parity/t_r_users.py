"""R — tài khoản + vai trò + nhật ký (docs/go/TESTS.md nhóm R; bước 1.5): /api/users (+ /delete), luôn còn ≥ 1 Quản trị,
thu hồi phiên khi đổi vai trò / khoá / đặt lại mật khẩu, /api/audit (+ ?user=, limit). Tự khởi động máy chủ bản AMP_IMPL."""
from lib import Server, check, summary

PW = "Test-Passw0rd!x"
PUB_KEYS = ["username", "role", "disabled", "totp_enabled", "last_login", "last_ip", "created_by", "created_at",
            "auth_source", "sso_linked", "email"]
_ip = [0]


def login(srv, name, pw=PW):
    _ip[0] += 1
    c = srv.client()
    c.headers["X-Forwarded-For"] = f"10.20.{_ip[0] // 250}.{_ip[0] % 250 + 1}"
    r = c.post("/api/auth/login", json={"username": name, "password": pw})
    return c, r


def add(c, name, role="viewer", pw=PW, **kw):
    return c.post("/api/users", json={"username": name, "role": role, "password": pw, "new": True, **kw})


srv = Server()
r = srv.client().post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW})
assert r.status_code == 200, r.text
adm, _ = login(srv, "admin")

# ---- danh sách ----
r = adm.get("/api/users")
js = r.json()
check("R-user-00", "GET /api/users → users + roles", r.status_code == 200 and list(js) == ["users", "roles"] and js["roles"] == ["admin", "operator", "viewer"], r.text)
u0 = js["users"][0] if js.get("users") else {}
check("R-user-00b", "public fields (no hash / 2FA secret), key order like Python", list(u0) == PUB_KEYS and u0["username"] == "admin" and u0["role"] == "admin"
      and u0["disabled"] is False and u0["sso_linked"] is False and u0["auth_source"] == "local" and len(u0["created_at"]) == 19 and u0["created_at"][4] == "-"
      and u0["last_ip"].startswith("10.20."), str(u0))

# ---- thêm tài khoản ----
r = add(adm, "oper", "operator")
js = r.json()
check("R-user-02a", "add operator → ok + public user", r.status_code == 200 and list(js) == ["ok", "user"] and js["user"]["username"] == "oper"
      and js["user"]["role"] == "operator" and js["user"]["created_by"] == "admin", r.text)
check("R-user-02b", "audit user_add (target name, detail role)", ("admin", "user_add", "oper", "operator") in srv.sql("SELECT username, action, target, detail FROM audit_log"))
r = add(adm, "view")
check("R-user-02c", "role defaults to viewer", r.status_code == 200 and r.json()["user"]["role"] == "viewer", r.text)
for desc, kw, detail in (
        ("same name, other case", dict(name="OPER"), "This user name already exists"),
        ("bad name", dict(name="a b"), "User name: 3-40 characters, letters, numbers and . _ @ - (start with a letter or number)"),
        ("too short", dict(name="ab"), "User name: 3-40 characters, letters, numbers and . _ @ - (start with a letter or number)"),
        ("token: prefix", dict(name="token:abc"), "User name: 3-40 characters, letters, numbers and . _ @ - (start with a letter or number)"),
        ("Token: prefix (case)", dict(name="Token:abc"), "User name: 3-40 characters, letters, numbers and . _ @ - (start with a letter or number)"),
        ("short password", dict(name="newbie", pw="short"), "Password must be at least 8 characters"),
        ("no password", dict(name="newbie", pw=""), "Enter a password for the new account"),
        ("null password", dict(name="newbie", pw=None), "Enter a password for the new account"),
        ("unknown role", dict(name="newbie", role="root"), "Invalid role"),
        ("unknown role + bad name (role checked first)", dict(name="a b", role="root"), "Invalid role")):
    r = add(adm, kw.get("name"), kw.get("role", "viewer"), kw.get("pw", PW))
    check("R-user-01", f"add rejected: {desc}", r.status_code == 400 and r.json() == {"detail": detail}, r.text)
r = adm.post("/api/users", json={"username": "x"})
check("R-user-01b", "edit unknown account → 404", r.status_code == 404 and r.json() == {"detail": "Account not found"}, r.text)
r = adm.post("/api/users", json={"username": "Oper", "role": "operator"})
check("R-user-01c", "edit needs the exact name (case) → 404", r.status_code == 404, r.text)
r = adm.post("/api/users", json={"role": "viewer"})
check("R-user-01d", "missing username → 422", r.status_code == 422 and r.json()["detail"][0]["loc"] == ["body", "username"], r.text)
r = adm.post("/api/users", json={"username": "view", "disabled": "maybe"})
check("R-user-01e", "disabled not a boolean → 422", r.status_code == 422 and r.json()["detail"][0]["type"] == "bool_parsing", r.text)

# ---- vai trò / quyền ----
oc, r = login(srv, "oper")
vc, r2 = login(srv, "view")
check("R-role-00", "new accounts can sign in", r.status_code == 200 and r2.status_code == 200 and r.json()["role"] == "operator", r.text)
denied_op = {"detail": "Your account (Update) is not allowed to do this. Ask an administrator."}
denied_v = {"detail": "Your account (View only) is not allowed to do this. Ask an administrator."}
for c, want, who in ((oc, denied_op, "operator"), (vc, denied_v, "viewer")):
    for method, path, body in (("GET", "/api/users", None), ("POST", "/api/users", {"username": "x"}), ("POST", "/api/users/delete", {"username": "x"}),
                               ("GET", "/api/audit", None)):
        r = c.request(method, path, json=body)
        check("R-role-03", f"{who}: {method} {path} → 403", r.status_code == 403 and r.json() == want, r.text)
    r = c.post("/api/users", json={})
    check("R-role-03b", f"{who}: 403 before body validation", r.status_code == 403, r.text)
anon = srv.client()
for method, path in (("GET", "/api/users"), ("POST", "/api/users"), ("POST", "/api/users/delete"), ("GET", "/api/audit")):
    r = anon.request(method, path, json={} if method == "POST" else None)
    check("R-role-04", f"anonymous {method} {path} → 401", r.status_code == 401 and r.json() == {"detail": "Unauthorized"}, r.text)
tk = srv.client()
tk.cookies.set("amp_session", adm.cookies.get("amp_session"))
r = tk.get("/api/users", headers={"Authorization": "Bearer amp_whatever"})
check("R-tok-03a", "Bearer header on /api/users (even with a session) → 403 tokens cannot manage", r.status_code == 403 and r.json() == {"detail": "API tokens cannot manage API tokens; sign in on the web page"}, r.text)

# ---- đổi vai trò / khoá / đặt lại mật khẩu → phiên người đó hết ngay ----
oc2, _ = login(srv, "oper")
r = adm.post("/api/users", json={"username": "oper", "role": "viewer"})
js = r.json()
check("R-role-01a", "change role → ok, self_changed false", r.status_code == 200 and js.get("self_changed") is False and js["user"]["role"] == "viewer", r.text)
check("R-role-01b", "that user's sessions end at once (every device)", oc.get("/api/auth/me").status_code == 401 and oc2.get("/api/auth/me").status_code == 401)
check("R-role-01c", "other users not affected", vc.get("/api/auth/me").status_code == 200 and adm.get("/api/auth/me").status_code == 200)
check("R-user-02d", "audit user_edit detail 'role operator -> viewer'", ("user_edit", "oper", "role operator -> viewer") in srv.sql("SELECT action, target, detail FROM audit_log"))
r = adm.post("/api/users", json={"username": "oper", "role": "viewer"})
check("R-user-02e", "no change → ok, no audit, sessions kept", r.status_code == 200 and srv.sql("SELECT COUNT(*) FROM audit_log WHERE action='user_edit'") == [(1,)])
oc, _ = login(srv, "oper")
r = adm.post("/api/users", json={"username": "oper", "role": "viewer", "disabled": True})
check("R-role-01d", "disable → session ends, login 403", r.status_code == 200 and r.json()["user"]["disabled"] is True and oc.get("/api/auth/me").status_code == 401
      and login(srv, "oper")[1].status_code == 403)
r = adm.post("/api/users", json={"username": "oper", "role": "operator", "disabled": False, "password": "Reset-pass-123"})
check("R-user-02f", "enable + role + password reset in one edit", r.status_code == 200 and srv.sql("SELECT detail FROM audit_log WHERE action='user_edit' ORDER BY id DESC LIMIT 1") == [("role viewer -> operator, enabled, password reset",)], r.text)
check("R-user-02g", "reset password works, old one not", login(srv, "oper", "Reset-pass-123")[1].status_code == 200 and login(srv, "oper")[1].status_code == 401)
r = adm.post("/api/users", json={"username": "oper", "role": "operator", "password": "short"})
check("R-user-01f", "reset password too short → 400", r.status_code == 400 and r.json() == {"detail": "Password must be at least 8 characters"}, r.text)
r = adm.post("/api/users", json={"username": "view", "role": "viewer", "disabled": None})
check("R-user-02h", "disabled null = unchanged", r.status_code == 200 and r.json()["user"]["disabled"] is False, r.text)

# ---- luôn còn ≥ 1 Quản trị ----
r = adm.post("/api/users", json={"username": "admin", "role": "viewer"})
check("R-role-02a", "demote the last admin → 400", r.status_code == 400 and r.json() == {"detail": "Keep at least one active administrator"}, r.text)
r = adm.post("/api/users", json={"username": "admin", "role": "admin", "disabled": True})
check("R-role-02b", "disable the last admin → 400", r.status_code == 400 and r.json() == {"detail": "Keep at least one active administrator"}, r.text)
add(adm, "boss2", "admin")
r = adm.post("/api/users", json={"username": "admin", "role": "admin", "disabled": True})
check("R-role-02c", "cannot disable yourself", r.status_code == 400 and r.json() == {"detail": "You cannot disable your own account"}, r.text)
r = adm.post("/api/users/delete", json={"username": "admin"})
check("R-role-02d", "cannot delete yourself", r.status_code == 400 and r.json() == {"detail": "You cannot delete your own account"}, r.text)
adm.post("/api/users", json={"username": "boss2", "role": "admin", "disabled": True})
r = adm.post("/api/users", json={"username": "admin", "role": "operator"})
check("R-role-02e", "other admin disabled → still the last active admin", r.status_code == 400, r.text)
adm.post("/api/users", json={"username": "boss2", "role": "admin", "disabled": False})
b2, _ = login(srv, "boss2")
r = b2.post("/api/users/delete", json={"username": "admin"})
check("R-role-02f", "delete another admin while one stays → ok + audit", r.status_code == 200 and r.json() == {"ok": True}
      and ("boss2", "user_delete", "admin", "admin") in srv.sql("SELECT username, action, target, detail FROM audit_log"), r.text)
check("R-role-02g", "deleted user's session gone", adm.get("/api/auth/me").status_code == 401)
r = b2.post("/api/users", json={"username": "boss2", "role": "operator"})
check("R-role-02h", "demote yourself as the last admin → 400", r.status_code == 400, r.text)
r = b2.post("/api/users/delete", json={"username": "nobody"})
check("R-user-01g", "delete unknown → 404", r.status_code == 404 and r.json() == {"detail": "Account not found"}, r.text)
srv.sql("UPDATE users SET role='' WHERE username='view'")  # cũ: role rỗng = admin
r = b2.post("/api/users", json={"username": "boss2", "role": "operator"})
check("R-role-02i", "empty role column counts as admin", r.status_code == 200 and r.json()["self_changed"] is True, r.text)
check("R-role-02j", "self edit keeps this device signed in (new cookie)", b2.get("/api/auth/me").status_code == 200)
srv.sql("UPDATE users SET role='viewer' WHERE username='view'")
srv.sql("UPDATE users SET role='admin' WHERE username='boss2'")
srv.sql("UPDATE users SET session_ver = session_ver + 0")
b2, _ = login(srv, "boss2")

# ---- FIX-09: xoá rồi tạo lại cùng tên → cookie cũ không sống lại ----
add(b2, "temp", "viewer")
tc, _ = login(srv, "temp")
b2.post("/api/users/delete", json={"username": "temp"})
add(b2, "temp", "operator")
check("R-user-03", "old cookie of a deleted account does not work for a new account with the same name", tc.get("/api/auth/me").status_code == 401, py_bug="FIX-09")

# ---- quá 50 tài khoản ----
n = srv.sql("SELECT COUNT(*) FROM users")[0][0]
h = srv.sql("SELECT password_hash FROM users WHERE username='boss2'")[0][0]
for i in range(50 - n):
    srv.sql("INSERT INTO users (username, password_hash, role) VALUES (?, ?, 'viewer')", (f"filler{i}", h))
r = add(b2, "one-more")
check("R-user-01h", "51st account → 400", r.status_code == 400 and r.json() == {"detail": "At most 50 accounts"}, r.text)
r = b2.post("/api/users", json={"username": "filler0", "role": "operator"})
check("R-user-01i", "editing still works at 50", r.status_code == 200, r.text)

# ---- nhật ký ----
r = b2.get("/api/audit")
items = r.json().get("items", [])
check("R-audit-01a", "audit items newest first, fields like Python", r.status_code == 200 and items and list(items[0]) == ["id", "ts", "username", "ip", "action", "target", "detail", "ok"]
      and items[0]["id"] > items[-1]["id"] and isinstance(items[0]["ok"], int) and len(items[0]["ts"]) == 19, str(items[:1]))
check("R-audit-01b", "last action = user_edit of filler0 by boss2", items and (items[0]["username"], items[0]["action"], items[0]["target"]) == ("boss2", "user_edit", "filler0"), str(items[:1]))
r = b2.get("/api/audit", params={"user": "  oper  "})
check("R-audit-01c", "?user= filters to one person (trimmed)", r.status_code == 200 and r.json()["items"] and all(x["username"] == "oper" for x in r.json()["items"]), r.text[:200])
check("R-audit-01d", "?user= exact (case-sensitive)", b2.get("/api/audit", params={"user": "OPER"}).json()["items"] == [])
for q, want in (("3", 3), ("0", 1), ("-5", 1), ("5000", None), (" 2 ", 2), ("2.0", 2), ("1_0", 10), ("99999999999999999999999", None)):
    r = b2.get("/api/audit", params={"limit": q})
    total = srv.sql("SELECT COUNT(*) FROM audit_log")[0][0]
    exp = want if want is not None else min(1000, total)
    check("R-audit-02", f"limit={q!r} → {exp} items", r.status_code == 200 and len(r.json()["items"]) == exp, r.text[:200])
for q in ("abc", "2.5", "", "1e3", "0x10"):
    r = b2.get("/api/audit", params={"limit": q})
    check("R-audit-03", f"limit={q!r} → 422 int_parsing", r.status_code == 422 and r.json() == {"detail": [{"type": "int_parsing", "loc": ["query", "limit"],
          "msg": "Input should be a valid integer, unable to parse string as an integer", "input": q}]}, r.text)
r = b2.get("/api/audit?limit=abc&limit=4")
check("R-audit-03b", "repeated query parameter → last value wins", r.status_code == 200 and len(r.json()["items"]) == 4, r.text[:100])
r = srv.client().get("/api/audit?limit=abc")
check("R-audit-03c", "anonymous + bad limit → 401 (auth first)", r.status_code == 401, r.text)
srv.destroy()
summary()
