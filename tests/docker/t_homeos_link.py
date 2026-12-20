"""0.29 đăng nhập một lần từ Home OS: vé HMAC (app/core/homeos_link.py) -> /api/auth/homeos -> phiên của tài khoản đã
chọn. Kiểm tra: vé đúng, dùng lại, hết hạn, sai chữ ký (tính vào khoá IP), tắt, tài khoản bị khoá, mã mới làm mã cũ hết
hiệu lực, next an toàn (không chuyển ra ngoài / vào /api), quyền (Token / Cập nhật không xem được cấu hình)."""
import atexit, json, os, subprocess, sys, time, secrets
import httpx
from amp import argv as amp_argv
sys.path.insert(0, os.getcwd())
from app.core.homeos_link import sign  # noqa: E402

S = os.environ["S"]; R = []
B = "http://localhost:8779"
def sh(x): return subprocess.run(x, shell=True, capture_output=True, text=True).stdout.strip()
def check(n, cond, d=""):
    R.append(bool(cond)); print(("PASS" if cond else "FAIL"), n, ("" if cond else f":: {str(d)[:600]}"), flush=True)
sh('pkill -f "app.main:app --port 8779"; pkill -f "amp -listen 127.0.0.1:8779"'); time.sleep(1)
data = f"{S}/hlink"; sh(f"rm -rf {data} && mkdir -p {data}")
p = subprocess.Popen(amp_argv(8779), env={**os.environ, "APP_DATA_DIR": data},
                     stdout=open(f"{data}.log", "w"), stderr=subprocess.STDOUT)
atexit.register(p.terminate)
for _ in range(60):
    try:
        if httpx.get(B + "/login", timeout=2).status_code < 500: break
    except Exception: time.sleep(0.5)
h = {"Origin": B}
pw = "Boss-Passw0rd!1"
httpx.post(B + "/api/auth/setup", headers=h, json={"username": "boss", "password": pw, "confirm_password": pw})
a = httpx.Client(base_url=B, headers=h, timeout=60)
a.post("/api/auth/login", json={"username": "boss", "password": pw})
a.post("/api/users", json={"new": True, "username": "family", "password": "Family-Passw0rd!1", "role": "operator"})

r = a.get("/api/homeos-link")
check("H1 admin reads the Home OS link settings (off, no code)", r.status_code == 200 and r.json()["config"] == {"enabled": False, "account": "", "has_secret": False, "created": ""} and "family" in r.json()["accounts"], r.text)
r = a.post("/api/homeos-link", json={"enabled": True, "account": "family"})
check("H2 cannot turn on before a link code exists", r.status_code == 400 and not a.get("/api/homeos-link").json()["config"]["enabled"], r.text)
sec = a.post("/api/homeos-link/secret").json()
secret = sec.get("secret", "")
check("H3 new link code returned once (hos_…), GET never shows it", secret.startswith("hos_") and secret not in a.get("/api/homeos-link").text and sec["config"]["has_secret"], sec)
r = a.post("/api/homeos-link", json={"enabled": True, "account": "family"})
check("H4 turned on for account family", r.status_code == 200 and r.json()["config"]["enabled"] and r.json()["config"]["account"] == "family", r.text)

def ticket(sec=None, **kw):
    now = int(time.time())
    pl = {"iss": "homeos", "user": "admin", "iat": now, "exp": now + 60, "nonce": secrets.token_hex(16)}; pl.update(kw)
    return sign(sec or secret, pl)
def go(t, nxt="/?embed=homeos&theme=dark"):
    c = httpx.Client(base_url=B, timeout=30)
    r = c.get("/api/auth/homeos", params={"ticket": t, "next": nxt}, follow_redirects=False)
    return c, r
c, r = go(ticket())
me = c.get("/api/auth/me")
check("H5 valid ticket -> session as family, redirect to next", r.status_code == 303 and r.headers["location"] == "/?embed=homeos&theme=dark" and me.status_code == 200 and me.json().get("username") == "family", (r.status_code, r.headers.get("location"), me.text))
check("H6 the session has family's role (operator)", me.json().get("role") == "operator", me.text)
t = ticket()
go(t); c2, r = go(t)
check("H7 a ticket works only once (second use -> /login keeping the embed query)", r.headers.get("location") == "/login?embed=homeos&theme=dark" and c2.get("/api/auth/me").status_code == 401, r.headers.get("location"))
now = int(time.time())
_, r = go(ticket(iat=now - 400, exp=now - 340))
check("H8 expired ticket refused", r.headers.get("location", "").startswith("/login"), r.headers.get("location"))
_, r = go(ticket(iat=now, exp=now + 3600))
check("H9 ticket valid for too long refused", r.headers.get("location", "").startswith("/login"))
_, r = go(ticket(iss="other"))
check("H10 wrong issuer refused", r.headers.get("location", "").startswith("/login"))
_, r = go(ticket(sec="hos_wrong"))
audit = a.get("/api/audit").json()
items = audit.get("items", audit) if isinstance(audit, dict) else audit
check("H11 bad signature refused and logged", r.headers.get("location", "").startswith("/login") and any("Bad ticket signature" in json.dumps(x) for x in items), str(items)[:400])
_, r = go(ticket(), "//evil.example.com/x")
check("H12 next '//host' becomes '/'", r.headers.get("location") == "/", r.headers.get("location"))
_, r = go(ticket(), "https://evil.example.com/")
check("H13 next with a scheme becomes '/'", r.headers.get("location") == "/", r.headers.get("location"))
_, r = go(ticket(), "/api/tokens")
check("H14 next into /api becomes '/'", r.headers.get("location") == "/", r.headers.get("location"))
# quyền
fam = c
r = fam.get("/api/homeos-link")
check("H15 operator cannot read the link settings", r.status_code == 403, r.status_code)
tok = a.post("/api/tokens", json={"name": "Home OS", "scope": "full"}).json()["token"]
r = httpx.get(B + "/api/homeos-link", headers={"Authorization": f"Bearer {tok}"})
r2 = httpx.post(B + "/api/homeos-link/secret", headers={"Authorization": f"Bearer {tok}", "Origin": B})
check("H16 API Token (even full) cannot read or renew the link code", r.status_code == 403 and r2.status_code == 403, (r.status_code, r2.status_code))
# mã mới làm mã cũ hết hiệu lực
old = secret
secret = a.post("/api/homeos-link/secret").json()["secret"]
_, r_old = go(ticket(sec=old)); c3, r_new = go(ticket())
check("H17 new code: old code refused, new code works", r_old.headers.get("location", "").startswith("/login") and r_new.status_code == 303 and c3.get("/api/auth/me").json().get("username") == "family")
# khoá tài khoản
a.post("/api/users", json={"username": "family", "disabled": True})
dis = next((u for u in a.get("/api/users").json().get("users", []) if u["username"] == "family"), {}).get("disabled")
_, r = go(ticket())
check("H18 disabled account -> no session", dis and r.headers.get("location", "").startswith("/login"), (dis, r.headers.get("location")))
a.post("/api/users", json={"username": "family", "disabled": False})
a.post("/api/homeos-link", json={"enabled": False})
_, r = go(ticket())
check("H19 turned off -> no session", r.headers.get("location", "").startswith("/login"))
# sao lưu cấu hình có homeos_link (phần sso)
exp = a.post("/api/config/export", json={"password": "Backup-Passw0rd!1", "sections": ["sso"]}).json()
ins = a.post("/api/config/inspect", json={"data": exp.get("data", ""), "password": "Backup-Passw0rd!1"})
check("H20 config backup (SSO part) can be made and opened", ins.status_code == 200, ins.text[:300])
print(f"SUMMARY {sum(R)} / {len(R)}")
