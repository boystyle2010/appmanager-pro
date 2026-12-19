"""O — Đăng nhập một lần SSO / OIDC + Đăng nhập từ Home OS (bước 3.4; docs/go/TESTS.md nhóm O-sso / O-hos).
Nhà cung cấp OIDC giả trên https://sso.test (fakenet): discovery, JWKS (RS256, khoá tạo bằng openssl), token endpoint
kiểm PKCE S256 / redirect_uri / Client Secret (Basic hoặc client_secret_post), userinfo. Kiểm: /api/auth/oidc/status,
login (URL + cookie amp_oidc), callback (tạo tài khoản, gắn tài khoản có sẵn, trùng tên, tắt tự tạo, không có nhóm,
tài khoản bị khoá, đồng bộ vai trò, không hạ Quản trị cuối cùng, trùng tên SSO → -2, nhớ đăng nhập), các lỗi (nhà cung
cấp từ chối, state, chữ ký, nonce, hết hạn, aud, code sai), xoay khoá, khoá IP, lỗi SSO không tính vào khoá IP,
/api/sso (đọc / lưu / kiểm tra), nhật ký; Home OS: /api/homeos-link*, /api/auth/homeos (vé ký HMAC)."""
import base64
import hashlib
import hmac
import json
import secrets
import time
from urllib.parse import parse_qs, quote, urlsplit

from fakenet import FakeNet
from lib import Server, check, summary
from ssofix import ISS, IdP, b64u, rsa_key

PW = "Test-Passw0rd!x"
idp = IdP()
net = FakeNet()
net.route("sso.test", idp.handle)
srv = Server(**net.env())


def sso(c, claims=None, remember=None, **kw):
    """Đăng nhập SSO đầy đủ như trình duyệt: login → (nhà cung cấp) → callback. Trả (phản hồi callback, query login)."""
    r = c.get("/api/auth/oidc/login", params={} if remember is None else {"remember": remember})
    assert r.status_code == 303, r.text
    q = {k: v[0] for k, v in parse_qs(urlsplit(r.headers["location"]).query).items()}
    code = idp.code(q, claims or {}, **kw)
    return c.get("/api/auth/oidc/callback", params={"code": code, "state": q["state"]}), q


def err_of(r) -> str:
    loc = r.headers.get("location", "")
    return parse_qs(urlsplit(loc).query).get("sso_error", [""])[0] if loc.startswith("/login?sso_error=") else f"<{r.status_code} {loc}>"


def me(c):
    r = c.get("/api/auth/me")
    return r.json() if r.status_code == 200 else r.status_code


def audit_last(action):
    rows = srv.sql("SELECT username, target, detail, ok FROM audit_log WHERE action=? ORDER BY id DESC LIMIT 1", (action,))
    return rows[0] if rows else None


try:
    adm = srv.client()
    assert adm.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200
    base = srv.url

    # ================================================================ trạng thái + cấu hình
    r = srv.client().get("/api/auth/oidc/status")
    check("O-sso-01", "status (public) when not set up: exact JSON", r.status_code == 200
          and r.json() == {"enabled": False, "label": "SSO", "provider": "", "signup": False}, r.text)
    r = adm.get("/api/sso")
    js = r.json()
    check("O-sso-02", "GET /api/sso: config keys in order without client_secret (+has_secret), redirect_uri, detected_url",
          r.status_code == 200 and list(js) == ["config", "redirect_uri", "detected_url"]
          and list(js["config"]) == ["enabled", "label", "issuer", "client_id", "scopes", "username_claim", "groups_claim",
                                     "admin_groups", "operator_groups", "viewer_groups", "default_role", "auto_create",
                                     "link_existing", "verify_tls", "public_url", "has_secret"]
          and js["config"]["has_secret"] is False and js["redirect_uri"] == base + "/api/auth/oidc/callback"
          and js["detected_url"] == base, r.text)
    r = adm.get("/api/sso", headers={"X-Forwarded-Host": "evil.test", "Host": "amp.lan:8080"})
    check("O-sso-02b", "detected_url / redirect_uri follow X-Forwarded-Host (first value) like Python",
          r.status_code == 200 and r.json()["detected_url"] == "http://evil.test"
          and r.json()["redirect_uri"] == "http://evil.test/api/auth/oidc/callback", r.text)

    bad = [({"issuer": "ftp://x"}, "Issuer must be the provider address, e.g. https://auth.example.com/application/o/appmanager"),
           ({"issuer": "https://x.test/?a=1"}, "Issuer must be the provider address, e.g. https://auth.example.com/application/o/appmanager"),
           ({"default_role": "boss"}, "Invalid default role"),
           ({"public_url": "amp.lan"}, "AppManager address must look like https://appmanager.example.com"),
           ({"enabled": True, "issuer": ISS, "client_id": "x"}, "Enter the issuer, Client ID and Client Secret before turning SSO on")]
    res = [(adm.post("/api/sso", json=p), m) for p, m in bad]
    r422 = adm.post("/api/sso", json={"enabled": "maybe"})
    check("O-sso-03", "save validation → 400 same texts; wrong type → 422; nothing stored",
          all(x.status_code == 400 and x.json() == {"detail": m} for x, m in res) and r422.status_code == 422
          and srv.sql("SELECT COUNT(*) FROM settings WHERE key='oidc_config'") == [(0,)],
          str([(x.status_code, x.text) for x, _ in res]) + r422.text)

    r = adm.post("/api/sso", json={"enabled": True, "label": "", "issuer": ISS + "/.well-known/openid-configuration",
                                   "client_id": " amp-client ", "client_secret": " s3cret value/+ ", "scopes": "profile email groups",
                                   "admin_groups": "Admins,\n /root ,, ", "operator_groups": "Ops", "viewer_groups": "viewers",
                                   "default_role": "none", "public_url": ""})
    js = r.json()
    st = json.loads(srv.sql("SELECT value FROM settings WHERE key='oidc_config'")[0][0])
    check("O-sso-04", "save: issuer normalised, label '' → SSO, scopes get openid, groups joined ', ', secret stripped & hidden",
          r.status_code == 200 and list(js) == ["ok", "config", "redirect_uri"] and js["ok"] is True
          and js["config"]["issuer"] == ISS and js["config"]["label"] == "SSO" and js["config"]["client_id"] == "amp-client"
          and js["config"]["scopes"] == "openid profile email groups" and js["config"]["admin_groups"] == "Admins, /root"
          and js["config"]["operator_groups"] == "Ops" and js["config"]["has_secret"] is True and "client_secret" not in js["config"]
          and st["client_secret"] == "s3cret value/+" and list(st)[:3] == ["enabled", "label", "issuer"], r.text + json.dumps(st))
    check("O-sso-04b", "audit sso_settings (target issuer, detail on)", audit_last("sso_settings") == ("admin", ISS, "on", 1),
          str(audit_last("sso_settings")))
    r = adm.post("/api/sso", json={"label": "Keycloak Home", "client_secret": ""})
    st2 = json.loads(srv.sql("SELECT value FROM settings WHERE key='oidc_config'")[0][0])
    check("O-sso-04c", "empty client_secret keeps the old one; untouched fields kept",
          r.status_code == 200 and st2["client_secret"] == "s3cret value/+" and st2["label"] == "Keycloak Home"
          and st2["admin_groups"] == "Admins, /root", r.text)

    r = srv.client().get("/api/auth/oidc/status")
    check("O-sso-05", "status on: label, provider keycloak (/realms/), signup false (default_role none, groups set → true)",
          r.json() == {"enabled": True, "label": "Keycloak Home", "provider": "keycloak", "signup": True}, r.text)

    r = adm.post("/api/sso/test", json={})
    js = r.json()
    check("O-sso-06", "test: discovery + JWKS, groups scope dropped (not in scopes_supported), pkce true; key order",
          r.status_code == 200 and list(js) == ["ok", "issuer", "authorization_endpoint", "token_endpoint", "userinfo_endpoint",
                                                "keys", "algs", "scopes_supported", "scopes_dropped", "pkce"]
          and js["ok"] is True and js["keys"] == 1 and js["algs"] == ["RS256"] and js["scopes_dropped"] == ["groups"]
          and js["pkce"] is True and js["token_endpoint"] == ISS + "/protocol/openid-connect/token", r.text)
    tests = [({"issuer": "https://sso.test/realms/mismatch"},
              "Issuer mismatch: the provider says 'https://sso.test/realms/other', settings say 'https://sso.test/realms/mismatch'. Copy the exact issuer URL from the provider."),
             ({"issuer": "https://sso.test/realms/broken"}, "The provider's discovery document has no jwks_uri"),
             ({"issuer": "https://sso.test/realms/nope"}, "https://sso.test/realms/nope/.well-known/openid-configuration answered HTTP 404"),
             ({"issuer": "https://untrusted.test"}, "The HTTPS certificate of untrusted.test is not trusted (self-signed?). Use a trusted certificate or turn off certificate checking."),
             ({"issuer": "bad"}, "Issuer must be the provider address, e.g. https://auth.example.com/application/o/appmanager")]
    res = [(adm.post("/api/sso/test", json=p).json(), m) for p, m in tests]
    check("O-sso-06b", "test errors → {ok:false,error} with same texts (mismatch / no jwks_uri / HTTP 404 / untrusted cert / bad issuer)",
          all(x == {"ok": False, "error": m} for x, m in res), str([x for x, _ in res]))
    check("O-sso-06c", "test does not change the stored config",
          json.loads(srv.sql("SELECT value FROM settings WHERE key='oidc_config'")[0][0]) == st2)

    # ================================================================ đăng nhập
    c1 = srv.client()
    r = c1.get("/api/auth/oidc/login")
    loc = r.headers.get("location", "")
    u = urlsplit(loc)
    q = parse_qs(u.query)
    ck = r.headers.get("set-cookie", "")
    check("O-sso-07", "login → 303 to authorization_endpoint, params in order, scope without 'groups', PKCE S256",
          r.status_code == 303 and loc.startswith(ISS + "/protocol/openid-connect/auth?response_type=code&client_id=amp-client&redirect_uri=")
          and [k for k in parse_qs(u.query)] == ["response_type", "client_id", "redirect_uri", "scope", "state", "nonce", "code_challenge", "code_challenge_method"]
          and q["redirect_uri"] == [base + "/api/auth/oidc/callback"] and q["scope"] == ["openid profile email"]
          and q["code_challenge_method"] == ["S256"] and len(q["state"][0]) == 32 and len(q["nonce"][0]) == 32
          and len(q["code_challenge"][0]) == 43 and "+" in loc.split("scope=")[1].split("&")[0], loc)
    check("O-sso-07b", "cookie amp_oidc: HttpOnly, Max-Age=600, Path=/api/auth/oidc, SameSite=lax, not Secure over http",
          ck.startswith("amp_oidc=") and "httponly" in ck.lower() and "max-age=600" in ck.lower() and "path=/api/auth/oidc" in ck.lower()
          and "samesite=lax" in ck.lower() and "secure" not in ck.lower().replace("httponly", ""), ck)

    m = net.mark()
    r, q = sso(srv.client(), {"preferred_username": "Alice Smith!", "email": "alice@example.com", "groups": ["/Admins"]})
    sess = srv.client(cookies=r.cookies)
    tok = idp.tokens[-1]
    row = srv.sql("SELECT username, role, auth_source, oidc_sub, email, created_by, last_ip FROM users WHERE username='Alice-Smith'")
    check("O-sso-08", "callback: new account (safe name, role from /Admins, auth_source oidc, oidc_sub iss|sub, email) → 303 / + session",
          r.status_code == 303 and r.headers["location"] == "/" and me(sess) == {"username": "Alice-Smith", "role": "admin",
          "roles": ["admin", "operator", "viewer"], "auth_source": "oidc"}
          and row == [("Alice-Smith", "admin", "oidc", ISS + "|sub-1", "alice@example.com", "sso", "127.0.0.1")], f"{r.status_code} {r.headers} {row}")
    check("O-sso-08b", "token request: Basic auth (client id/secret URL-quoted), no client_secret in form, PKCE verifier, form urlencoded",
          tok["auth"] == "Basic " + base64.b64encode(b"amp-client:s3cret%20value%2F%2B").decode() and "client_secret" not in tok["form"]
          and tok["form"]["grant_type"] == "authorization_code" and tok["form"]["client_id"] == "amp-client"
          and len(tok["form"]["code_verifier"]) == 64 and tok["ctype"].startswith("application/x-www-form-urlencoded"), str(tok))
    ck = "; ".join(r.headers.get_list("set-cookie"))
    check("O-sso-08c", "callback deletes amp_oidc (path /api/auth/oidc) and sets the session cookie with Max-Age (remember)",
          "amp_oidc=" in ck and "amp_session=" in ck and "max-age=0" in ck.lower().replace(" ", ""), ck)
    check("O-sso-08d", "audit user_add (SSO) + login 'SSO (label)'",
          audit_last("user_add") == ("Alice-Smith", "Alice-Smith", "admin (SSO)", 1)
          and audit_last("login") == ("Alice-Smith", "", "SSO (Keycloak Home)", 1), str(audit_last("user_add")) + str(audit_last("login")))
    hosts = [x["target"] for x in net.since(m)]
    check("O-sso-08e", "provider requests: discovery (cached after test? fresh), token, JWKS, userinfo not called without data",
          any("/token" in h for h in hosts) and any("/certs" in h for h in hosts), str(hosts))

    # userinfo hợp nhất (đúng sub) / bỏ qua (sai sub)
    r, _ = sso(srv.client(), {"sub": "sub-2", "preferred_username": "carol"}, userinfo={"sub": "sub-2", "groups": ["Ops"], "email": "c@x.test",
                                                                                       "preferred_username": "carol-ui"})
    row = srv.sql("SELECT username, role, email FROM users WHERE oidc_sub=?", (ISS + "|sub-2",))
    check("O-sso-09", "userinfo with the same sub is merged (groups, email, preferred_username from userinfo)",
          r.status_code == 303 and r.headers["location"] == "/" and row == [("carol-ui", "operator", "c@x.test")], f"{err_of(r)} {row}")
    r, _ = sso(srv.client(), {"sub": "sub-3", "preferred_username": "dave", "groups": "viewers"},
               userinfo={"sub": "other", "groups": ["Admins"], "email": "evil@x.test"})
    row = srv.sql("SELECT username, role, email FROM users WHERE oidc_sub=?", (ISS + "|sub-3",))
    check("O-sso-09b", "userinfo with another sub is ignored; groups as a single string works",
          r.status_code == 303 and row == [("dave", "viewer", "")], f"{err_of(r)} {row}")

    # đồng bộ vai trò
    r, _ = sso(srv.client(), {"sub": "sub-2", "preferred_username": "carol", "groups": ["viewers"]}, userinfo={"sub": "sub-2", "groups": ["Admins"]})
    r, _ = sso(srv.client(), {"sub": "sub-2", "groups": ["VIEWERS/"]})
    check("O-sso-10", "role synced from groups at each sign-in (case-insensitive, slashes) + audit user_edit",
          srv.sql("SELECT role FROM users WHERE oidc_sub=?", (ISS + "|sub-2",)) == [("viewer",)]
          and audit_last("user_edit") == ("carol-ui", "carol-ui", "role admin -> viewer (SSO groups)", 1), str(audit_last("user_edit")))
    srv.sql("UPDATE users SET disabled=1 WHERE username='admin'")
    r, _ = sso(srv.client(), {"preferred_username": "Alice Smith!", "groups": []})
    check("O-sso-11", "SSO sign-in that would leave no active admin: role 'none' first → refused with groups message",
          err_of(r) == "Alice Smith! is not in a group allowed to use AppManager (groups: none). Ask an administrator.", err_of(r))
    r, _ = sso(srv.client(), {"preferred_username": "Alice Smith!", "groups": ["viewers"]})
    check("O-sso-11b", "last active admin is not demoted by SSO groups (stays admin, still signs in)",
          r.status_code == 303 and r.headers["location"] == "/"
          and srv.sql("SELECT role FROM users WHERE username='Alice-Smith'") == [("admin",)], err_of(r))
    srv.sql("UPDATE users SET disabled=0 WHERE username='admin'")

    # trùng tên tài khoản mật khẩu
    assert adm.post("/api/users", json={"username": "bob", "password": PW, "role": "viewer", "new": True}).status_code == 200
    r, _ = sso(srv.client(), {"sub": "sub-b", "preferred_username": "bob", "groups": ["Ops"]})
    msg = 'An AppManager account named bob already exists. An administrator can turn on "Link existing accounts with the same name" in SSO settings.'
    check("O-sso-12", "same name as a password account → refused (redirect /login?sso_error=… quoted like Python)",
          r.status_code == 303 and r.headers["location"] == "/login?sso_error=" + quote(msg, safe="/") and err_of(r) == msg,
          r.headers.get("location", ""))
    check("O-sso-12b", "audit login_failed 'SSO: …' (username = who, success 0)",
          audit_last("login_failed") == ("bob", "", ("SSO: " + msg)[:300], 0), str(audit_last("login_failed")))
    assert adm.post("/api/sso", json={"link_existing": True}).status_code == 200
    r, _ = sso(srv.client(), {"sub": "sub-b", "preferred_username": "bob", "email": "bob@x.test", "groups": ["Admins"]})
    row = srv.sql("SELECT role, auth_source, oidc_sub, email FROM users WHERE username='bob'")
    check("O-sso-13", "link_existing on → password account linked (oidc_sub, email), stays local, role NOT synced, audit sso_linked",
          r.status_code == 303 and r.headers["location"] == "/" and row == [("viewer", "local", ISS + "|sub-b", "bob@x.test")]
          and audit_last("sso_linked") == ("bob", "bob", ISS + "|sub-b", 1), f"{err_of(r)} {row}")

    # trùng tên với tài khoản SSO khác
    r, _ = sso(srv.client(), {"sub": "sub-9", "preferred_username": "dave", "groups": ["viewers"]})
    r2, _ = sso(srv.client(), {"sub": "sub-10", "preferred_username": "dave", "groups": ["viewers"]})
    check("O-sso-14", "same name as another SSO account (other sub) → new account dave-2, dave-3",
          [x[0] for x in srv.sql("SELECT username FROM users WHERE username LIKE 'dave%' ORDER BY id")] == ["dave", "dave-2", "dave-3"],
          str(srv.sql("SELECT username, oidc_sub FROM users")))
    r, _ = sso(srv.client(), {"sub": "sub-e", "preferred_username": "", "email": "x@mail.test", "groups": ["viewers"]})
    r2, _ = sso(srv.client(), {"sub": "sub-f", "preferred_username": "", "groups": ["viewers"]})
    check("O-sso-14b", "no username claim → e-mail as name; nothing at all → 'u-sso'",
          srv.sql("SELECT username FROM users WHERE oidc_sub=?", (ISS + "|sub-e",)) == [("x@mail.test",)]
          and srv.sql("SELECT username FROM users WHERE oidc_sub=?", (ISS + "|sub-f",)) == [("u-sso",)], err_of(r) + err_of(r2))

    # tắt tự tạo / không có nhóm / tài khoản bị khoá
    assert adm.post("/api/sso", json={"auto_create": False}).status_code == 200
    r, _ = sso(srv.client(), {"sub": "sub-new", "preferred_username": "erin", "groups": ["Ops"]})
    check("O-sso-15", "auto_create off → refused",
          err_of(r) == "There is no AppManager account for erin (automatic account creation is off). Ask an administrator.", err_of(r))
    r = srv.client().get("/api/auth/oidc/status")
    check("O-sso-15b", "status signup false when auto_create off", r.json()["signup"] is False, r.text)
    assert adm.post("/api/sso", json={"auto_create": True}).status_code == 200
    r, _ = sso(srv.client(), {"sub": "sub-new", "preferred_username": "erin", "groups": ["strangers", "x"]})
    check("O-sso-16", "no matching group + default_role none → refused listing groups",
          err_of(r) == "erin is not in a group allowed to use AppManager (groups: strangers, x). Ask an administrator.", err_of(r))
    srv.sql("UPDATE users SET disabled=1 WHERE username='dave'")
    r, _ = sso(srv.client(), {"sub": "sub-3", "groups": ["viewers"]})
    check("O-sso-17", "disabled SSO account → refused", err_of(r) == "This account is disabled. Ask an administrator.", err_of(r))
    srv.sql("UPDATE users SET disabled=0 WHERE username='dave'")

    # nhớ đăng nhập
    r, _ = sso(srv.client(), {"sub": "sub-3", "groups": ["viewers"]}, remember=0)
    sc = [x for x in r.headers.get_list("set-cookie") if x.startswith("amp_session=")]
    r1, _ = sso(srv.client(), {"sub": "sub-3", "groups": ["viewers"]}, remember=1)
    sc1 = [x for x in r1.headers.get_list("set-cookie") if x.startswith("amp_session=")]
    check("O-sso-18", "remember=0 → session Max-Age 12 h; remember=1 → 30 days",
          len(sc) == 1 and "Max-Age=43200;" in sc[0] and len(sc1) == 1 and "Max-Age=2592000;" in sc1[0], str(sc + sc1))

    # ================================================================ lỗi
    c = srv.client()
    r = c.get("/api/auth/oidc/callback", params={"error": "access_denied", "error_description": "User cancelled login"})
    check("O-sso-20", "callback ?error= → refused message, Location quoted exactly",
          r.status_code == 303 and r.headers["location"] == "/login?sso_error=The%20provider%20refused%3A%20User%20cancelled%20login",
          r.headers.get("location", ""))
    r = c.get("/api/auth/oidc/callback", params={"error": "access_denied"})
    check("O-sso-20b", "?error= without description", err_of(r) == "The provider refused: access_denied", err_of(r))
    r = c.get("/api/auth/oidc/callback", params={"code": "x", "state": "y"})
    msg = "Sign-in expired or was started elsewhere — try again"
    check("O-sso-21", "no amp_oidc cookie → expired message (non-ASCII quoted)",
          r.headers.get("location") == "/login?sso_error=" + quote(msg, safe="/") and err_of(r) == msg, r.headers.get("location", ""))
    r = c.get("/api/auth/oidc/login")
    q = {k: v[0] for k, v in parse_qs(urlsplit(r.headers["location"]).query).items()}
    r = c.get("/api/auth/oidc/callback", params={"code": idp.code(q, {}), "state": q["state"] + "x"})
    check("O-sso-21b", "state mismatch → expired message", err_of(r) == msg, err_of(r))
    c.cookies.set("amp_oidc", "eyJ4IjoxfQ.bad", path="/api/auth/oidc")
    r = c.get("/api/auth/oidc/callback", params={"code": "x", "state": q["state"]})
    check("O-sso-21c", "forged cookie → expired message", err_of(r) == msg, err_of(r))

    cases = [
        ("O-sso-22", "wrong code → provider refused (error_description)", {"secret": "s3cret value/+"},
         "The provider refused the sign-in: Code not valid (check the Client ID / Secret and the Redirect URI)", "badcode"),
        ("O-sso-22b", "wrong client secret → 401 → refused", {"secret": "other"},
         "The provider refused the sign-in: Invalid client or Invalid client credentials (check the Client ID / Secret and the Redirect URI)", None),
        ("O-sso-22c", "token response without id_token → HTTP 200 refused", {"raw": {"access_token": "x"}},
         "The provider refused the sign-in: HTTP 200 (check the Client ID / Secret and the Redirect URI)", None),
        ("O-sso-23", "signature by another key → mismatch", {"key": rsa_key()}, "id_token signature does not match the provider's keys", None),
        ("O-sso-23b", "alg none → refused", {"header": {"alg": "none"}}, "Unsigned id_token refused", None),
        ("O-sso-23c", "garbage id_token → invalid", {"raw": {"id_token": "a.b"}}, "The provider returned an invalid id_token", None),
        ("O-sso-23d", "ES256 over HTTPS token endpoint → accepted without signature check (OIDC Core 3.1.3.7)",
         {"header": {"alg": "ES256"}}, "", None),
        ("O-sso-24", "nonce mismatch", {"claims": {"nonce": "zzz"}}, "id_token nonce does not match (sign-in started in another tab?) — try again", None),
        ("O-sso-24b", "expired id_token (beyond 120 s skew)", {"claims": {"exp": int(time.time()) - 200}},
         "id_token has expired — check the clock of AppManager and the provider", None),
        ("O-sso-24c", "id_token from the future", {"claims": {"iat": int(time.time()) + 600}},
         "id_token is from the future — check the clock of AppManager and the provider", None),
        ("O-sso-24d", "aud of another client", {"claims": {"aud": "other"}}, "id_token was not issued for this Client ID", None),
        ("O-sso-24e", "several aud + foreign azp", {"claims": {"aud": ["amp-client", "x"], "azp": "x"}},
         "id_token authorized party (azp) does not match", None),
        ("O-sso-24f", "wrong issuer claim", {"claims": {"iss": "https://sso.test/realms/other"}}, "id_token issuer does not match", None),
        ("O-sso-24g", "no sub", {"drop": ("sub",)}, "id_token has no subject (sub)", None),
    ]
    for code_, desc, kw, want, special in cases:
        c = srv.client()
        r = c.get("/api/auth/oidc/login")
        q = {k: v[0] for k, v in parse_qs(urlsplit(r.headers["location"]).query).items()}
        claims = kw.pop("claims", {"sub": "sub-3", "groups": ["viewers"]})
        claims.setdefault("sub", "sub-3")
        claims.setdefault("groups", ["viewers"])
        cd = idp.code(q, claims, **kw)
        r = c.get("/api/auth/oidc/callback", params={"code": "nope" if special == "badcode" else cd, "state": q["state"]})
        got = err_of(r) if want else (r.headers.get("location"), me(c) if not isinstance(me(c), int) else None)
        check(code_, desc, got == want if want else got[0] == "/" and got[1]["username"] == "dave", str(got))

    # xoay khoá: kid mới → tải lại JWKS
    idp.old = (idp.key, idp.kid)
    idp.key, idp.kid = rsa_key(), "k2"
    m = net.mark()
    r, _ = sso(srv.client(), {"sub": "sub-3", "groups": ["viewers"]})
    certs = [x for x in net.since(m) if "/certs" in x["target"]]
    check("O-sso-25", "key rotation: unknown kid → JWKS fetched again → sign-in works",
          r.headers.get("location") == "/" and len(certs) >= 1, f"{err_of(r)} {len(certs)}")

    # client_secret_post
    idp.disc_extra = {"token_endpoint_auth_methods_supported": ["client_secret_post", "private_key_jwt"]}
    adm.post("/api/sso", json={"label": "Keycloak Home"})  # lưu lại = xoá bộ đệm discovery
    r, _ = sso(srv.client(), {"sub": "sub-3", "groups": ["viewers"]})
    tok = idp.tokens[-1]
    check("O-sso-26", "provider supports client_secret_post → secret in form, no Authorization",
          r.headers.get("location") == "/" and tok["auth"] == "" and tok["form"].get("client_secret") == "s3cret value/+", str(tok))
    idp.disc_extra = {}
    adm.post("/api/sso", json={"label": "Keycloak Home"})

    # khoá IP: lỗi SSO không tính; IP đã khoá thì SSO cũng bị chặn
    for _ in range(6):
        srv.client().get("/api/auth/oidc/callback", params={"code": "x", "state": "y"})
    check("O-sso-27", "SSO failures do not count towards the IP lock (no login_attempts rows)",
          srv.sql("SELECT COUNT(*) FROM login_attempts") == [(0,)], str(srv.sql("SELECT COUNT(*) FROM login_attempts")))
    now = time.time()
    for i in range(5):
        srv.sql("INSERT INTO login_attempts (ip, ts) VALUES ('127.0.0.1', ?)", (now - i,))
    r, _ = sso(srv.client(), {"sub": "sub-3", "groups": ["viewers"]})
    check("O-sso-27b", "locked IP → SSO refused",
          err_of(r) == "Too many failed attempts from this address; try again later", err_of(r))
    srv.sql("DELETE FROM login_attempts")
    r, _ = sso(srv.client(), {"sub": "sub-3", "groups": ["viewers"]})
    srv.sql("INSERT INTO login_attempts (ip, ts) VALUES ('127.0.0.1', ?)", (time.time(),))
    r, _ = sso(srv.client(), {"sub": "sub-3", "groups": ["viewers"]})
    check("O-sso-27c", "successful SSO sign-in clears earlier failures of the IP",
          r.headers.get("location") == "/" and srv.sql("SELECT COUNT(*) FROM login_attempts") == [(0,)], err_of(r))

    # tắt SSO
    assert adm.post("/api/sso", json={"enabled": False}).status_code == 200
    c = srv.client()
    r = c.get("/api/auth/oidc/login")
    r2 = c.get("/api/auth/oidc/callback", params={"code": "x", "state": "y"})
    check("O-sso-28", "SSO off → login and callback redirect with 'SSO is turned off'",
          err_of(r) == "SSO is turned off" and err_of(r2) == "SSO is turned off", err_of(r) + " | " + err_of(r2))
    check("O-sso-28b", "status off again", srv.client().get("/api/auth/oidc/status").json()["enabled"] is False)
    assert adm.post("/api/sso", json={"enabled": True}).status_code == 200

    # quyền: chỉ Quản trị (phiên web)
    viewer = srv.client()
    assert viewer.post("/api/auth/login", json={"username": "bob", "password": PW}).status_code == 200
    rs = [viewer.get("/api/sso").status_code, viewer.post("/api/sso", json={}).status_code, viewer.post("/api/sso/test", json={}).status_code,
          viewer.get("/api/homeos-link").status_code, viewer.post("/api/homeos-link", json={}).status_code,
          viewer.post("/api/homeos-link/secret").status_code, srv.client().get("/api/sso").status_code]
    check("O-sso-29", "viewer → 403 on /api/sso* and /api/homeos-link*; anonymous → 401", rs == [403] * 6 + [401], str(rs))

    # ================================================================ Home OS
    r = adm.get("/api/homeos-link")
    js = r.json()
    check("O-hos-01", "GET /api/homeos-link default + active accounts",
          r.status_code == 200 and js["config"] == {"enabled": False, "account": "", "has_secret": False, "created": ""}
          and js["accounts"][0] == "admin" and "bob" in js["accounts"], r.text)
    r = adm.post("/api/homeos-link", json={"enabled": True, "account": "admin"})
    st = json.loads(srv.sql("SELECT value FROM settings WHERE key='homeos_link'")[0][0])
    check("O-hos-02", "enable without link code → 400 and stays off",
          r.status_code == 400 and r.json() == {"detail": "Choose an account and create a link code first"} and st["enabled"] is False
          and st["account"] == "admin", r.text + json.dumps(st))
    r = adm.post("/api/homeos-link", json={"account": "nobody"})
    check("O-hos-03", "unknown account → 400", r.status_code == 400 and r.json() == {"detail": "Unknown account"}, r.text)
    r = adm.post("/api/homeos-link/secret")
    js = r.json()
    sec = js.get("secret", "")
    check("O-hos-04", "new link code hos_ + 43 chars, returned once, has_secret true, created set; audit 'new link code'",
          r.status_code == 200 and list(js) == ["secret", "config"] and sec.startswith("hos_") and len(sec) == 47
          and js["config"]["has_secret"] is True and len(js["config"]["created"]) == 19
          and audit_last("homeos_link") == ("admin", "", "new link code", 1)
          and "secret" not in json.dumps(adm.get("/api/homeos-link").json()["config"]).replace("has_secret", ""), r.text)
    r0 = adm.post("/api/homeos-link", json={"enabled": True, "account": " admin "})
    r = adm.post("/api/homeos-link", json={"enabled": True, "account": "admin"})
    check("O-hos-05", "account looked up before stripping (' admin ' → Unknown account); enable → ok + audit (target, on)",
          r0.status_code == 400 and r0.json() == {"detail": "Unknown account"} and r.status_code == 200 and r.json() == {"ok": True, "config": {"enabled": True, "account": "admin", "has_secret": True,
                                                                       "created": js["config"]["created"]}}
          and audit_last("homeos_link") == ("admin", "admin", "on", 1), r.text)

    def ticket(user="bob", iat=None, exp=None, nonce=None, secret=sec, iss="homeos"):
        iat = int(time.time()) if iat is None else iat
        p = {"iss": iss, "user": user, "iat": iat, "exp": iat + 60 if exp is None else exp, "nonce": nonce or secrets.token_hex(12)}
        body = b64u(json.dumps(p, separators=(",", ":")).encode())
        return "v1." + body + "." + b64u(hmac.new(secret.encode(), ("v1." + body).encode(), hashlib.sha256).digest())

    t1 = ticket()
    c = srv.client()
    r = c.get("/api/auth/homeos", params={"ticket": t1, "next": "/?embed=homeos&app=x"})
    check("O-hos-06", "valid ticket → 303 to next, session of the chosen account, audit login 'Home OS (bob)'",
          r.status_code == 303 and r.headers["location"] == "/?embed=homeos&app=x" and me(srv.client(cookies=r.cookies))["username"] == "admin"
          and audit_last("login") == ("admin", "", "Home OS (bob)", 1), f"{r.status_code} {r.headers.get('location')}")
    sc = [x for x in r.headers.get_list("set-cookie") if x.startswith("amp_session=")]
    check("O-hos-06b", "Home OS session is not 'remember' (Max-Age 12 h)", len(sc) == 1 and "Max-Age=43200;" in sc[0], str(sc))
    r = srv.client().get("/api/auth/homeos", params={"ticket": t1, "next": "/?embed=homeos&app=x"})
    check("O-hos-07", "replayed ticket → /login?<query of next> + audit login_failed 'Home OS: Ticket already used', not counted",
          r.headers.get("location") == "/login?embed=homeos&app=x"
          and audit_last("login_failed") == ("", "", "Home OS: Ticket already used", 0)
          and srv.sql("SELECT COUNT(*) FROM login_attempts") == [(0,)], r.headers.get("location", ""))
    r = srv.client().get("/api/auth/homeos", params={"ticket": ticket(secret="hos_wrong"), "next": "/"})
    check("O-hos-08", "bad signature → /login + counted towards the IP lock",
          r.headers.get("location") == "/login" and srv.sql("SELECT COUNT(*) FROM login_attempts") == [(1,)]
          and audit_last("login_failed")[2] == "Home OS: Bad ticket signature", r.headers.get("location", ""))
    r = srv.client().get("/api/auth/homeos", params={"ticket": ticket(iat=int(time.time()) - 300), "next": "//evil.test/x"})
    check("O-hos-09", "expired ticket; unsafe next (//evil) → /login",
          r.headers.get("location") == "/login" and audit_last("login_failed")[2] == "Home OS: Ticket expired", r.headers.get("location", ""))
    r = srv.client().get("/api/auth/homeos", params={"ticket": ticket(), "next": "/api/apps"})
    check("O-hos-09b", "next into /api/ → redirected to /", r.headers.get("location") == "/", r.headers.get("location", ""))
    r = srv.client().get("/api/auth/homeos", params={"ticket": ticket(user="Ánh"), "next": "/?a=1&b=é x"})
    check("O-hos-09c", "next with spaces / non-ASCII is quoted like Starlette",
          r.headers.get("location") == "/?a=1&b=%C3%A9%20x" and audit_last("login")[2] == "Home OS (Ánh)", r.headers.get("location", ""))
    srv.sql("UPDATE users SET disabled=1 WHERE username='admin'")
    r = srv.client().get("/api/auth/homeos", params={"ticket": ticket(), "next": "/"})
    check("O-hos-10", "account disabled → /login + audit 'account missing or disabled'",
          r.headers.get("location") == "/login" and audit_last("login_failed") == ("admin", "", "Home OS: account missing or disabled", 0),
          r.headers.get("location", ""))
    srv.sql("UPDATE users SET disabled=0 WHERE username='admin'")
    for i in range(5):
        srv.sql("INSERT INTO login_attempts (ip, ts) VALUES ('127.0.0.1', ?)", (time.time(),))
    t2 = ticket()
    r = srv.client().get("/api/auth/homeos", params={"ticket": t2, "next": "/?embed=homeos"})
    check("O-hos-11", "locked IP → /login?<query> without consuming the ticket",
          r.headers.get("location") == "/login?embed=homeos", r.headers.get("location", ""))
    srv.sql("DELETE FROM login_attempts")
    r = srv.client().get("/api/auth/homeos", params={"ticket": t2, "next": "/"})
    check("O-hos-11b", "same ticket works once the lock is gone", r.headers.get("location") == "/", r.headers.get("location", ""))
    r = adm.post("/api/homeos-link", json={"enabled": False})
    r2 = srv.client().get("/api/auth/homeos", params={"ticket": ticket(), "next": "/"})
    check("O-hos-12", "turned off → ok + audit off; tickets refused ('Sign-in from Home OS is off', not counted)",
          r.status_code == 200 and r.json()["config"]["enabled"] is False and r2.headers.get("location") == "/login"
          and audit_last("login_failed")[2] == "Home OS: Sign-in from Home OS is off"
          and srv.sql("SELECT COUNT(*) FROM login_attempts") == [(0,)], r.text)
finally:
    srv.destroy()
summary()
