"""H — tài liệu API (docs/go/TESTS.md H-page-04 / H-page-05; bước 1.6): /docs chỉ khi đăng nhập web, /openapi.json khi
đăng nhập web hoặc có Token (lỗi Token như mọi API). So từng byte giữa hai bản: cross/x_docs.py."""
import json

from lib import Server, check, summary

PW = "Test-Passw0rd!x"
srv = Server()
anon = srv.client()
r = anon.get("/docs")
check("H-page-04a", "/docs before setup → 302 /login", r.status_code == 302 and r.headers.get("location") == "/login", r.text)
assert srv.client().post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200
adm = srv.client(headers={"X-Forwarded-For": "10.50.0.1"})
assert adm.post("/api/auth/login", json={"username": "admin", "password": PW}).status_code == 200
tok = adm.post("/api/tokens", json={"name": "docs", "scope": "read"}).json()["token"]

r = anon.get("/docs")
check("H-page-04b", "/docs anonymous → 302 /login", r.status_code == 302 and r.headers.get("location") == "/login", r.text)
r = anon.get("/docs", headers={"Authorization": f"Bearer {tok}"})
check("H-page-04c", "/docs with only a Token → 302 /login (web page)", r.status_code == 302, r.text)
r = adm.get("/docs")
h = r.text
check("H-page-04d", "/docs signed in → HTML page, English by default", r.status_code == 200 and r.headers["content-type"] == "text/html; charset=utf-8"
      and '<html lang="en"' in h and "Automation API" in h and h.count("<details class=\"glass-inset") > 100, h[:300])
check("H-page-04e", "curl example uses this server's address", f"curl -H &#34;Authorization: Bearer amp_…&#34; {srv.url}/api/health" in h, h[:200])
for desc, kw in (("?lang=vi", dict(params={"lang": "vi"})), ("cookie amp_lang=vi", dict(cookies={"amp_lang": "vi"})),
                 ("Accept-Language: vi-VN", dict(headers={"Accept-Language": "vi-VN,vi;q=0.9"}))):
    c = srv.client(cookies={**dict(adm.cookies), **kw.pop("cookies", {})}, headers=kw.pop("headers", {}))
    r = c.get("/docs", **kw)
    check("H-page-04f", f"Vietnamese by {desc}", r.status_code == 200 and '<html lang="vi"' in r.text and "API cho tự động hoá" in r.text, r.text[:200])
r = adm.get("/docs", params={"embed": "1"})
check("H-page-04g", "?embed=1 → no header / back link", r.status_code == 200 and "‹ Back to app" not in r.text and "?embed=1&lang=vi" in r.text, r.text[:200])
for desc, headers, want in (("X-Forwarded-Proto https from a trusted peer", {"X-Forwarded-Proto": "https"}, "https://"),
                            ("unknown X-Forwarded-Proto ignored", {"X-Forwarded-Proto": "ftp"}, "http://")):
    r = adm.get("/docs", headers=headers)
    check("H-page-04h", f"base URL: {desc}", f"{want}{srv.host}/api/health" in r.text, r.text[:100])

r = anon.get("/openapi.json")
check("H-page-05a", "/openapi.json anonymous → 401", r.status_code == 401 and r.json() == {"detail": "Unauthorized"}, r.text)
r = adm.get("/openapi.json")
js = r.json() if r.status_code == 200 else {}
ver = adm.get("/api/health").json().get("version")
check("H-page-05b", "/openapi.json signed in → OpenAPI 3 with bearerAuth + this version",
      r.status_code == 200 and js.get("info", {}).get("title") == "AppManager Pro API" and js["info"]["version"] == ver
      and js["components"]["securitySchemes"]["bearerAuth"]["scheme"] == "bearer" and len(js["paths"]) > 100, r.text[:200])
op = js.get("paths", {}).get("/api/tokens", {}).get("get", {})
check("H-page-05c", "operations note the Token permission", op.get("description", "").endswith("Not available with an API token (web sign-in only)")
      and js["paths"]["/api/health"]["get"]["description"].endswith("Token permission: **read**"), json.dumps(op)[:200])
r = anon.get("/openapi.json", headers={"Authorization": f"Bearer {tok}"})
check("H-page-05d", "/openapi.json with a read Token → 200", r.status_code == 200 and r.json() == js, r.text[:100])
r = anon.get("/openapi.json", headers={"Authorization": "Bearer amp_wrong"})
check("H-page-05e", "/openapi.json with a wrong Token → 401 Invalid API token", r.status_code == 401 and r.json() == {"detail": "Invalid API token"}, r.text)
c = srv.client(cookies=dict(adm.cookies), headers={"Authorization": "Bearer amp_wrong"})
r = c.get("/openapi.json")
check("H-page-05f", "/openapi.json: a session wins over a wrong Token (cookie checked first)", r.status_code == 200, r.text[:100])

srv.destroy()
summary()
