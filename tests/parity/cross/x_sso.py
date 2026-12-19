"""X — SSO / OIDC + Home OS (bước 3.4): hai bản chạy CÙNG LÚC trên cùng thư mục dữ liệu. Cấu hình SSO lưu ở bản này đọc
được ở bản kia (GET /api/sso + status giống từng byte, JSON lưu giống từng byte khi lưu cùng dữ liệu); đăng nhập bắt
đầu ở bản này (cookie amp_oidc ký bằng session_secret chung) hoàn tất được ở bản kia; tài khoản SSO tạo ở bản Python
đăng nhập lại ở bản Go (gắn theo oidc_sub, không tạo trùng); mã liên kết Home OS tạo ở bản này, vé dùng được ở bản kia
(nhưng nonce đã dùng chỉ nhớ trong bộ nhớ từng bản). Cần AMP_PY + AMP_GO."""
import hashlib
import hmac
import json
import secrets
import sys
import time
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from fakenet import FakeNet  # noqa: E402
from lib import Server, check, summary  # noqa: E402
from ssofix import ISS, IdP, b64u  # noqa: E402

PW = "Cross-Passw0rd!"
idp = IdP()
net = FakeNet()
net.route("sso.test", idp.handle)


def same(code, desc, a, b):
    check(code, desc, a == b, f"\npy: {a!r}"[:900] + f"\ngo: {b!r}"[:900])


def host(srv, text):
    return text.replace(f"127.0.0.1:{srv.port}", "HOST")


def stored(srv, key):
    v = srv.sql("SELECT value FROM settings WHERE key=?", (key,))
    return v[0][0] if v else None


def start(c):
    r = c.get("/api/auth/oidc/login")
    return {k: v[0] for k, v in parse_qs(urlsplit(r.headers["location"]).query).items()}, r


def finish(c, q, claims):
    return c.get("/api/auth/oidc/callback", params={"code": idp.code(q, claims), "state": q["state"]})


def me(srv, r):
    return srv.client(cookies=r.cookies).get("/api/auth/me").json()


py = go = None
try:
    py = Server("python", **net.env())
    c = py.client()
    c.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    go = Server("go", data=py.data, **net.env())
    cg = go.client()
    cg.cookies.set("amp_session", c.cookies.get("amp_session"))

    body = {"enabled": True, "label": "Home SSO", "issuer": ISS + "/", "client_id": "amp-client", "client_secret": "s3cret value/+",
            "scopes": "profile email groups", "admin_groups": "Admins", "viewer_groups": "Viewers, \n family", "default_role": "none"}
    rp = c.post("/api/sso", json=body)
    sp = stored(py, "oidc_config")
    py.sql("DELETE FROM settings WHERE key='oidc_config'")
    rg = cg.post("/api/sso", json=body)
    sg = stored(py, "oidc_config")
    same("X-sso-01", "same save on each → identical response and identical stored JSON (byte for byte)", (host(py, rp.text), sp),
         (host(go, rg.text), sg))
    same("X-sso-02", "GET /api/sso and /api/auth/oidc/status identical on both",
         (host(py, c.get("/api/sso").text), py.client().get("/api/auth/oidc/status").text),
         (host(go, cg.get("/api/sso").text), go.client().get("/api/auth/oidc/status").text))
    same("X-sso-03", "POST /api/sso/test identical on both", c.post("/api/sso/test", json={}).text, cg.post("/api/sso/test", json={}).text)

    # đăng nhập bắt đầu ở bản này, hoàn tất ở bản kia (cookie amp_oidc + session_secret chung)
    for a, b, name, sub in ((py, go, "py2go", "s-1"), (go, py, "go2py", "s-2")):
        ca = a.client()
        q, r0 = start(ca)
        cb = b.client(cookies={"amp_oidc": ca.cookies.get("amp_oidc")})
        r = finish(cb, q, {"sub": sub, "preferred_username": name, "groups": ["Admins"]})
        check(f"X-sso-04-{name}", f"login started on {a.impl}, callback on {b.impl} → signed in, account created",
              r.status_code == 303 and r.headers.get("location") == "/" and me(b, r)["username"] == name
              and py.sql("SELECT role, auth_source, oidc_sub FROM users WHERE username=?", (name,)) == [("admin", "oidc", ISS + "|" + sub)],
              f"{r.status_code} {r.headers.get('location')}")
    # tài khoản SSO tạo ở bản Python → đăng nhập lại ở bản Go: cùng tài khoản (theo sub), vai trò đồng bộ
    q, _ = start(cg2 := go.client())
    r = finish(cg2, q, {"sub": "s-1", "preferred_username": "renamed", "groups": ["family"]})
    check("X-sso-05", "account created by Python signs in again on Go by sub (no duplicate), role synced to viewer",
          r.headers.get("location") == "/" and me(go, r)["username"] == "py2go"
          and py.sql("SELECT COUNT(*) FROM users WHERE oidc_sub=?", (ISS + "|s-1",)) == [(1,)]
          and py.sql("SELECT role FROM users WHERE username='py2go'") == [("viewer",)], r.headers.get("location", ""))
    for impl, cl in (("python", c), ("go", cg)):
        cl.post("/api/sso", json={"label": "Home SSO"})
    a_py = [x for x in py.sql("SELECT username, action, target, detail, ok FROM audit_log WHERE action IN ('user_add', 'login', 'user_edit') ORDER BY id")]
    check("X-sso-06", "audit rows written by both are in the same format",
          ("py2go", "user_add", "py2go", "admin (SSO)", 1) in a_py and ("go2py", "user_add", "go2py", "admin (SSO)", 1) in a_py
          and ("py2go", "user_edit", "py2go", "role admin -> viewer (SSO groups)", 1) in a_py
          and ("go2py", "login", "", "SSO (Home SSO)", 1) in a_py and ("py2go", "login", "", "SSO (Home SSO)", 1) in a_py, str(a_py))

    # Home OS: mã tạo ở bản Go, vé dùng ở bản Python và ngược lại
    rg = cg.post("/api/homeos-link/secret")
    sec = rg.json()["secret"]
    cg.post("/api/homeos-link", json={"enabled": True, "account": "boss"})
    same("X-hos-01", "GET /api/homeos-link identical on both (code made by Go)", c.get("/api/homeos-link").text,
         cg.get("/api/homeos-link").text)

    def ticket():
        p = {"iss": "homeos", "user": "me", "iat": int(time.time()), "exp": int(time.time()) + 60, "nonce": secrets.token_hex(12)}
        b = b64u(json.dumps(p, separators=(",", ":")).encode())
        return "v1." + b + "." + b64u(hmac.new(sec.encode(), ("v1." + b).encode(), hashlib.sha256).digest())

    for impl, srv in (("python", py), ("go", go)):
        r = srv.client().get("/api/auth/homeos", params={"ticket": ticket(), "next": "/?embed=homeos"})
        check(f"X-hos-02-{impl}", f"ticket signed with the Go-made code accepted by {impl}",
              r.headers.get("location") == "/?embed=homeos" and me(srv, r)["username"] == "boss", r.headers.get("location", ""))
    sp = stored(py, "homeos_link")
    c.post("/api/homeos-link", json={"enabled": False})
    c.post("/api/homeos-link", json={"enabled": True, "account": "boss"})
    check("X-hos-03", "settings JSON after Python re-save is byte-identical to Go's", stored(py, "homeos_link") == sp,
          f"{sp} | {stored(py, 'homeos_link')}")
finally:
    for s in (go, py):
        if s:
            s.stop()
    if py:
        py.destroy()
summary()
