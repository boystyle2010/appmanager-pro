"""H — máy chủ, trang, file tĩnh, header bảo mật (docs/go/TESTS.md nhóm H). Chạy trên máy CHƯA có tài khoản."""
import re

import httpx

from lib import Server, check, summary

srv = Server()  # máy mới (chưa có tài khoản), bản AMP_IMPL
HOST = srv.host
c = httpx.Client(base_url=srv.url, timeout=20, follow_redirects=False)

# H-page-01: / chưa đăng nhập → /login, giữ nguyên query
r = c.get("/")
check("H-page-01a", "GET / without session → 302 /login", r.status_code == 302 and r.headers.get("location") == "/login", f"{r.status_code} {r.headers.get('location')}")
r = c.get("/?embed=homeos&theme=dark&accent=%2338bdf8&lang=vi&app=x")
check("H-page-01b", "query kept on redirect", r.headers.get("location") == "/login?embed=homeos&theme=dark&accent=%2338bdf8&lang=vi&app=x", r.headers.get("location", ""))

# H-page-03: /login khi chưa có tài khoản → is_setup
r = c.get("/login")
html = r.text
check("H-page-03a", "GET /login 200 html", r.status_code == 200 and r.headers["content-type"] == "text/html; charset=utf-8", f"{r.status_code} {r.headers.get('content-type')}")
check("H-page-03b", "fresh install → authApp(true)", 'x-data="authApp(true)"' in html)
m = re.search(r'/static/css/tailwind\.css\?v=([0-9a-f]{12})', html)
build = m.group(1) if m else ""
check("H-page-03c", "build id (12 hex) in page", bool(build))
check("H-page-03d", "window.AMP_LANGS has en + vi", 'window.AMP_LANGS = [{"code": "en"' in html and '"code": "vi"' in html)
check("H-page-03e", "html has no-cache + CSP", r.headers.get("cache-control") == "no-cache" and "frame-ancestors 'self'" in r.headers.get("content-security-policy", ""))

# H-page-06: sw.js + manifest
r = c.get("/sw.js")
check("H-page-06a", "/sw.js scope / no-cache", r.status_code == 200 and r.headers.get("service-worker-allowed") == "/" and r.headers.get("cache-control") == "no-cache" and r.headers["content-type"].startswith("application/javascript"))
j = c.get("/manifest.json").json()
check("H-page-06b", "manifest id / scope / icon", j.get("id") == "/" and j.get("scope") == "/" and j["icons"][0]["src"] == "/assets/icon.png", str(j))
check("H-page-06c", "manifest ?icon=pink", c.get("/manifest.json?icon=pink").json()["icons"][0]["src"] == "/assets/icon-pink.png")
check("H-page-06d", "manifest ?icon=../x ignored", c.get("/manifest.json?icon=../x").json()["icons"][0]["src"] == "/assets/icon.png")
check("H-page-06e", "manifest repeated ?icon → last wins", c.get("/manifest.json?icon=nope&icon=amber").json()["icons"][0]["src"] == "/assets/icon-amber.png")

# H-static-01
r = c.get(f"/static/js/app.js?v={build}")
check("H-static-01a", "static file 200 + text/javascript", r.status_code == 200 and r.headers["content-type"] == "text/javascript; charset=utf-8", r.headers.get("content-type", ""))
check("H-static-01b", "?v=<build> → long cache", "max-age=31536000" in r.headers.get("cache-control", ""), r.headers.get("cache-control", ""), py_bug="FIX-01")
r2 = c.get("/static/js/app.js")
check("H-static-01c", "no ?v → no-cache", r2.headers.get("cache-control") == "no-cache", r2.headers.get("cache-control", ""), py_bug="FIX-01")
r3 = c.get("/static/js/app.js", headers={"If-None-Match": r.headers.get("etag", "")})
check("H-static-01d", "If-None-Match → 304", r3.status_code == 304, str(r3.status_code))
for path in ("/static/nope.js", "/static/", "/static/js", "/static/../main.py", "/static/%2e%2e/main.py", "/assets/nope.png"):
    r = c.get(path)
    check("H-static-01e", f"{path} → 404 JSON", r.status_code == 404 and r.json() == {"detail": "Not Found"}, f"{r.status_code} {r.text[:80]}")
r = c.get("/assets/icon.png")
check("H-static-01f", "/assets/icon.png image/png", r.status_code == 200 and r.headers["content-type"] == "image/png")
r = c.get("/static/js/app.js", headers={"Range": "bytes=0-9"})
check("H-static-01g", "Range → 206 10 bytes", r.status_code == 206 and len(r.content) == 10, str(r.status_code))

# H-sec-01: header bảo mật
r = c.get("/login")
h = r.headers
check("H-sec-01", "nosniff / XFO / referrer / permissions",
      h.get("x-content-type-options") == "nosniff" and h.get("x-frame-options") == "SAMEORIGIN"
      and h.get("referrer-policy") == "same-origin" and h.get("permissions-policy") == "camera=(), microphone=(), geolocation=()")

# H-sec-02: Origin
for origin, want in (("http://evil.example", 403), ("null", 403), (f"http://{HOST}", 404), (None, 404)):
    hd = {"Origin": origin} if origin else {}
    r = c.post("/api/does-not-exist", headers=hd, json={})
    check("H-sec-02", f"POST /api/* Origin={origin} → {want}", r.status_code == want, f"{r.status_code} {r.text[:80]}")
r = c.post("/api/does-not-exist", headers={"Referer": "http://evil.example/page"}, json={})
check("H-sec-02", "Referer from other site → 403", r.status_code == 403 and r.json() == {"detail": "Cross-site request blocked"})
r = c.post("/api/does-not-exist", headers={"Origin": "http://evil.example", "X-Forwarded-Host": "evil.example"}, json={})
check("H-sec-02", "X-Forwarded-Host matching Origin → allowed (proxy setups)", r.status_code == 404, str(r.status_code))

# H-err-02 / 03
r = c.get("/nope")
check("H-err-02a", "unknown page → 404 JSON", r.status_code == 404 and r.json() == {"detail": "Not Found"})
r = c.get("/api/nope")
check("H-err-02b", "unknown /api → 404 JSON + no-store", r.status_code == 404 and r.headers.get("cache-control") == "no-store")
r = c.post("/login", headers={"Origin": f"http://{HOST}"})
check("H-err-03", "POST /login → 405", r.status_code == 405 and r.json() == {"detail": "Method Not Allowed"}, f"{r.status_code} {r.text[:60]}")
r = c.head("/login")
check("H-err-03b", "HEAD /login → 200", r.status_code == 200, str(r.status_code), py_bug="FIX-02")

srv.destroy()
summary()
