"""R — API Token (docs/go/TESTS.md nhóm R; bước 1.6): /api/tokens (+ /delete), Bearer trên mọi API, phạm vi quyền,
_NEVER, hết hạn, giới hạn IP, sai Token tính vào khoá IP (429), /api/health. Tự khởi động máy chủ bản AMP_IMPL."""
import hashlib
import json
import re
import time

from lib import IMPL, Server, check, summary

PW = "Test-Passw0rd!x"
PUB_KEYS = ["id", "name", "scope", "hint", "created", "expires", "expired", "ips", "last_used", "last_ip", "created_by"]
_ip = [0]


def new_ip() -> str:
    _ip[0] += 1
    return f"10.30.{_ip[0] // 250}.{_ip[0] % 250 + 1}"


def login(srv, name, pw=PW):
    c = srv.client()
    c.headers["X-Forwarded-For"] = new_ip()
    r = c.post("/api/auth/login", json={"username": name, "password": pw})
    assert r.status_code == 200, r.text
    return c


def bearer(srv, tok, ip=None, scheme="Bearer"):
    c = srv.client()
    c.headers["Authorization"] = f"{scheme} {tok}"
    c.headers["X-Forwarded-For"] = ip or new_ip()
    return c


def stored(srv) -> list:
    rows = srv.sql("SELECT value FROM settings WHERE key = 'api_tokens'")
    return json.loads(rows[0][0]) if rows else []


srv = Server()
r = srv.client().post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW})
assert r.status_code == 200, r.text
adm = login(srv, "admin")

# ---- tạo ----
r = adm.get("/api/tokens")
check("R-tok-00", "GET /api/tokens (empty) → tokens + scopes", r.status_code == 200 and r.json() == {"tokens": [], "scopes": ["read", "update", "full"]}, r.text)
r = adm.post("/api/tokens", json={"name": "  Home   Assistant ", "scope": "read"})
js = r.json()
plain = js.get("token", "")
info = js.get("info") or {}
check("R-tok-01a", "create → token + info (public fields, key order like Python)", r.status_code == 200 and list(js) == ["token", "info"]
      and list(info) == PUB_KEYS, r.text)
check("R-tok-01b", "token = amp_ + 40 URL-safe chars; hint = first 8 + … + last 4",
      re.fullmatch(r"amp_[A-Za-z0-9_-]{40}", plain) is not None and info.get("hint") == plain[:8] + "…" + plain[-4:], r.text)
check("R-tok-01c", "name trimmed + inner spaces collapsed; no expiry; created_by = session user",
      info.get("name") == "Home Assistant" and info.get("expires") == 0 and info.get("expired") is False and info.get("ips") == []
      and info.get("last_used") == 0 and info.get("created_by") == "admin" and isinstance(info.get("created"), float), r.text)
st = stored(srv)
check("R-tok-01d", "stored: SHA-256 only (no plain token), key order like Python",
      len(st) == 1 and st[0]["hash"] == hashlib.sha256(plain.encode()).hexdigest() and plain not in json.dumps(st)
      and list(st[0]) == ["id", "name", "scope", "hash", "hint", "created", "expires", "ips", "last_used", "last_ip", "created_by"], str(st))
check("R-tok-01e", "audit token_create (detail scope, days, ips)",
      ("admin", "token_create", "Home Assistant", "read, days=0, ips=") in srv.sql("SELECT username, action, target, detail FROM audit_log"))
r = adm.get("/api/tokens")
check("R-tok-01f", "list shows the token without hash", r.status_code == 200 and r.json()["tokens"] == [info], r.text)

r = adm.post("/api/tokens", json={"name": "upd", "scope": "update", "days": 30, "ips": "10.9.0.0/16, 192.168.1.5 10.9.0.0/16"})
js = r.json()
upd, uinfo = js.get("token", ""), js.get("info") or {}
check("R-tok-01g", "days → expires ≈ now + days; IP list normalised + deduplicated",
      r.status_code == 200 and abs(uinfo["expires"] - uinfo["created"] - 30 * 86400) < 1 and uinfo["ips"] == ["10.9.0.0/16", "192.168.1.5/32"], r.text)
check("R-tok-01h", "audit detail lists normalised IPs",
      ("token_create", "upd", "update, days=30, ips=10.9.0.0/16,192.168.1.5/32") in srv.sql("SELECT action, target, detail FROM audit_log"))
r = adm.post("/api/tokens", json={"name": "full", "scope": "full", "days": "7"})
full = r.json().get("token", "")
check("R-tok-01i", "days as numeric string accepted (Pydantic lax int)", r.status_code == 200 and r.json()["info"]["scope"] == "full", r.text)

for desc, body, detail in (
        ("empty name", {"name": "   "}, "Name must be 1-40 characters"),
        ("name 41 chars", {"name": "x" * 41}, "Name must be 1-40 characters"),
        ("same name, other case", {"name": "home assistant"}, "A token with this name already exists"),
        ("bad scope", {"name": "n1", "scope": "admin"}, "Invalid permission"),
        ("bad scope (case)", {"name": "n1", "scope": "Read"}, "Invalid permission"),
        ("days < 0", {"name": "n1", "days": -1}, "Invalid expiry"),
        ("days > 3650", {"name": "n1", "days": 3651}, "Invalid expiry"),
        ("huge days", {"name": "n1", "days": 10 ** 30}, "Invalid expiry"),
        ("bad IP", {"name": "n1", "ips": "10.0.0.300"}, "Invalid IP address or network: 10.0.0.300"),
        ("bad prefix", {"name": "n1", "ips": "10.0.0.0/33"}, "Invalid IP address or network: 10.0.0.0/33"),
        ("21 IPs", {"name": "n1", "ips": " ".join(f"10.0.0.{i}" for i in range(21))}, "At most 20 IP addresses / networks")):
    r = adm.post("/api/tokens", json=body)
    check("R-tok-01j", f"create rejected: {desc}", r.status_code == 400 and r.json() == {"detail": detail}, r.text)
for desc, days, typ in (("fraction", 1.5, "int_from_float"), ("text", "abc", "int_parsing"), ("list", [1], "int_type"),
                        ("null", None, "int_type")):
    r = adm.post("/api/tokens", json={"name": "n1", "days": days})
    d = r.json().get("detail")
    check("R-tok-01k", f"days {desc} → 422 {typ}", r.status_code == 422 and d[0]["type"] == typ and d[0]["loc"] == ["body", "days"], r.text)
r = adm.post("/api/tokens", json={"name": "n2", "days": 2.0})
check("R-tok-01l", "days 2.0 accepted", r.status_code == 200 and abs(r.json()["info"]["expires"] - r.json()["info"]["created"] - 2 * 86400) < 1, r.text)
r = adm.post("/api/tokens", json={"name": "n3", "days": True})
check("R-tok-01m", "days true → 1 day (Pydantic lax bool → int)", r.status_code == 200 and abs(r.json()["info"]["expires"] - r.json()["info"]["created"] - 86400) < 1, r.text)
r = adm.post("/api/tokens", json={"name": "n4", "ips": "10.0.0.1/8;fe80::1%eth0 ::ffff:1.2.3.4 10.1.2.3/255.255.0.0"})
check("R-tok-01o", "host bits are masked off, zone / IPv4-mapped / netmask forms like Python",
      r.status_code == 200 and r.json()["info"]["ips"] == ["10.0.0.0/8", "fe80::1%eth0/128", "::ffff:1.2.3.4/128", "10.1.0.0/16"], r.text)
r = adm.post("/api/tokens", json={"scope": "read"})
check("R-tok-01n", "missing name → 422", r.status_code == 422 and r.json()["detail"][0]["loc"] == ["body", "name"], r.text)

# ---- dùng Token ----
r = bearer(srv, plain).get("/api/system/history?limit=5")
check("R-tok-02a", "read token: GET /api/system/history → 200", r.status_code == 200, r.text)
for tok, scope, code in ((plain, "read", 403), (upd, "update", 403), (full, "full", 200)):
    for path in ("/api/audit", "/api/notify", "/api/notify/webpush"):
        r = bearer(srv, tok, ip="10.9.3.4").get(path)
        check("R-tok-02d", f"{scope} token: GET {path} → {code} (full access only)", r.status_code == code
              and (code == 200 or r.json() == {"detail": f"This API token ({scope}) is not allowed to GET {path}"}), r.text)
r = bearer(srv, plain, scheme="bearer").get("/api/system/history?limit=1")
check("R-tok-02b", "scheme is case-insensitive", r.status_code == 200, r.text)
time.sleep(0.05)
t = next(x for x in adm.get("/api/tokens").json()["tokens"] if x["name"] == "Home Assistant")
check("R-tok-02c", "last_used / last_ip recorded", t["last_used"] > 0 and t["last_ip"].startswith("10.30."), str(t))
for tok, scope in ((plain, "read"), (full, "full")):
    for method, path in (("GET", "/api/auth/security"), ("POST", "/api/auth/2fa/setup"), ("POST", "/api/auth/password")):
        r = bearer(srv, tok).request(method, path, json={})
        check("R-tok-03", f"{scope} token: {method} {path} → 403 (never with a Token)",
              r.status_code == 403 and r.json() == {"detail": f"This API token ({scope}) is not allowed to {method} {path}"}, r.text)
for method, path, body in (("GET", "/api/tokens", None), ("POST", "/api/tokens", {"name": "evil", "scope": "full"}),
                           ("POST", "/api/tokens/delete", {"id": "x"}), ("GET", "/api/users", None), ("POST", "/api/users/delete", {"username": "x"})):
    r = bearer(srv, full).request(method, path, json=body)
    check("R-tok-03b", f"full token: {method} {path} → 403 session only",
          r.status_code == 403 and r.json() == {"detail": "API tokens cannot manage API tokens; sign in on the web page"}, r.text)
r = bearer(srv, "garbage").get("/api/tokens")
check("R-tok-03c", "any Bearer header on session-only route → 403 before token check", r.status_code == 403, r.text)
check("R-tok-03d", "token could not create a token", len(stored(srv)) == 6, str(len(stored(srv))))

r = bearer(srv, upd, ip="10.9.3.4").get("/api/system/history?limit=1")
check("R-tok-04a", "IP-limited token from an allowed network → 200", r.status_code == 200, r.text)
r = bearer(srv, upd, ip="192.168.1.5").get("/api/system/history?limit=1")
check("R-tok-04b", "IP-limited token from an allowed single IP → 200", r.status_code == 200, r.text)
r = bearer(srv, upd, ip="10.8.3.4").get("/api/system/history?limit=1")
check("R-tok-04c", "IP-limited token from another IP → 403", r.status_code == 403 and r.json() == {"detail": "This API token is not allowed from 10.8.3.4"}, r.text)

# hết hạn (sửa thẳng setting như sau N ngày)
items = stored(srv)
for it in items:
    if it["name"] == "upd":
        it["expires"] = time.time() - 5
srv.sql("UPDATE settings SET value = ? WHERE key = 'api_tokens'", (json.dumps(items),))
r = bearer(srv, upd, ip="10.9.3.4").get("/api/system/history?limit=1")
check("R-tok-05a", "expired token → 401 + WWW-Authenticate", r.status_code == 401 and r.json() == {"detail": "This API token has expired"}
      and r.headers.get("www-authenticate") == "Bearer", r.text)
t = next(x for x in adm.get("/api/tokens").json()["tokens"] if x["name"] == "upd")
check("R-tok-05b", "list marks it expired", t["expired"] is True, str(t))

# sai Token
for desc, tok in (("unknown amp_ token", "amp_" + "x" * 40), ("no amp_ prefix", "abc"), ("too long", "amp_" + "x" * 97)):
    r = bearer(srv, tok).get("/api/system/history")
    check("R-tok-06a", f"{desc} → 401 Invalid API token", r.status_code == 401 and r.json() == {"detail": "Invalid API token"}
          and r.headers.get("www-authenticate") == "Bearer", r.text)
c = bearer(srv, plain, scheme="Basic")
r = c.get("/api/system/history")
check("R-tok-06b", "non-Bearer Authorization is ignored → 401 Unauthorized", r.status_code == 401 and r.json() == {"detail": "Unauthorized"}, r.text)
c = login(srv, "admin")
c.headers["Authorization"] = "Bearer amp_wrong"
r = c.get("/api/system/history")
check("R-tok-06c", "wrong token + valid session → 401 (token checked first)", r.status_code == 401 and r.json() == {"detail": "Invalid API token"}, r.text)

bad_ip = new_ip()
codes = [bearer(srv, "amp_bad" + str(i), ip=bad_ip).get("/api/system/history").status_code for i in range(5)]
r = bearer(srv, plain, ip=bad_ip).get("/api/system/history")
check("R-tok-07a", "5 wrong tokens → IP locked: even a valid token gets 429", codes == [401] * 5 and r.status_code == 429
      and re.fullmatch(rf"Too many failed attempts from {re.escape(bad_ip)}; try again in 1[56] min", r.json()["detail"]) is not None
      and 800 < int(r.headers.get("retry-after", "0")) <= 900, f"{codes} {r.status_code} {r.text} {r.headers.get('retry-after')}")
r = srv.client(headers={"X-Forwarded-For": bad_ip}).post("/api/auth/login", json={"username": "admin", "password": PW})
check("R-tok-07b", "the same lock blocks password sign-in", r.status_code == 429, r.text)
r = bearer(srv, plain).get("/api/system/history")
check("R-tok-07c", "other IPs not affected", r.status_code == 200, r.text)
ip2 = new_ip()
for _ in range(5):
    bearer(srv, plain, ip=ip2).get("/api/auth/security")
r = bearer(srv, plain, ip=ip2).get("/api/system/history")
check("R-tok-07d", "403 (not allowed) does not count as a failed attempt", r.status_code == 200, r.text)

# ---- vai trò ----
assert adm.post("/api/users", json={"username": "oper", "role": "operator", "password": PW, "new": True}).status_code == 200
oc = login(srv, "oper")
for method, path, body in (("GET", "/api/tokens", None), ("POST", "/api/tokens", {"name": "x"}), ("POST", "/api/tokens/delete", {"id": "x"})):
    r = oc.request(method, path, json=body)
    check("R-tok-08", f"operator: {method} {path} → 403", r.status_code == 403 and r.json() == {"detail": "Your account (Update) is not allowed to do this. Ask an administrator."}, r.text)
anon = srv.client()
for method, path in (("GET", "/api/tokens"), ("POST", "/api/tokens"), ("POST", "/api/tokens/delete")):
    r = anon.request(method, path, json={"bad": 1})
    check("R-tok-08b", f"anonymous: {method} {path} → 401 (before body validation)", r.status_code == 401, r.text)

# ---- xoá ----
r = adm.post("/api/tokens/delete", json={"id": "nope"})
check("R-tok-09a", "delete unknown → 404", r.status_code == 404 and r.json() == {"detail": "Token not found"}, r.text)
r = adm.post("/api/tokens/delete", json={})
check("R-tok-09b", "delete without id → 422", r.status_code == 422 and r.json()["detail"][0]["loc"] == ["body", "id"], r.text)
r = adm.post("/api/tokens/delete", json={"id": info["id"]})
check("R-tok-09c", "delete → ok", r.status_code == 200 and r.json() == {"ok": True}, r.text)
check("R-tok-09d", "audit token_delete", ("admin", "token_delete", "Home Assistant") in srv.sql("SELECT username, action, target FROM audit_log"))
r = bearer(srv, plain).get("/api/system/history")
check("R-tok-09e", "deleted token → 401", r.status_code == 401 and r.json() == {"detail": "Invalid API token"}, r.text)

# 25 Token tối đa
n = len(stored(srv))
for i in range(25 - n):
    assert adm.post("/api/tokens", json={"name": f"bulk{i}"}).status_code == 200
r = adm.post("/api/tokens", json={"name": "one-more"})
check("R-tok-10", "26th token → 400", r.status_code == 400 and r.json() == {"detail": "At most 25 tokens; delete one you no longer use"}, r.text)

# ---- /api/health ----
r = anon.get("/api/health")
check("R-health-01a", "anonymous → exactly {status: ok}", r.status_code == 200 and r.json() == {"status": "ok"}, r.text)
r = bearer(srv, full).get("/api/health")
js = r.json()
docker_ok = "apps" in js
check("R-health-01b", "with a token → version + token_scope (+ apps, or degraded + Docker error)",
      r.status_code == 200 and list(js)[:3] == ["status", "version", "token_scope"] and js["token_scope"] == "full"
      and (list(js)[3:] == ["apps", "last_checked", "updates"] if docker_ok else
           (js["status"] == "degraded" and list(js)[3:] == ["error"] and js["error"].startswith("Docker: "))), r.text)
r = adm.get("/api/health")
js = r.json()
check("R-health-01c", "with a session → version, no token_scope", r.status_code == 200 and "version" in js and "token_scope" not in js, r.text)
c = login(srv, "admin")
c.headers["Authorization"] = "Bearer amp_wrong"
r = c.get("/api/health")
check("R-health-01d", "wrong token (even with a session) → only {status: ok}", r.status_code == 200 and r.json() == {"status": "ok"}, r.text)
print(f"(impl={IMPL}, docker {'available' if docker_ok else 'not available'})")

srv.destroy()
summary()
