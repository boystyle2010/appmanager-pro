"""Luôn còn ít nhất một Quản trị đang hoạt động, kể cả khi hai yêu cầu đến cùng lúc: hạ vai trò, khoá, xoá, đổi vai trò
kèm đặt lại mật khẩu, đồng bộ vai trò theo nhóm SSO. Không cần Docker / mạng (nhà cung cấp SSO: oidc_mock.py).
Chạy: S=<thư mục tạm> python tests/docker/t_last_admin.py (AMP_IMPL=go + AMP_GO: bản Go). ROUNDS = số vòng mỗi ca."""
import os
import sqlite3
import subprocess
import sys
import threading
import time
from pathlib import Path

import httpx

ROOT = Path(__file__).resolve().parents[2]
sys.path[:0] = [str(ROOT), str(Path(__file__).resolve().parent)]
S = Path(os.environ["S"]).resolve()
PORT = int(os.environ.get("PORT", "8800"))
MOCK = f"http://127.0.0.1:{PORT + 1}"
B = f"http://127.0.0.1:{PORT}"
D = S / "data"
D.mkdir(parents=True, exist_ok=True)
ROUNDS = int(os.environ.get("ROUNDS", "20"))
PW = "Test-Passw0rd!x"
KEEP = "Keep at least one active administrator"
RESULTS = []
JARS = []  # (trình duyệt, cookie lúc mới đăng nhập)


def check(name, cond, detail=""):
    RESULTS.append(bool(cond))
    print("PASS" if cond else "FAIL", name, "" if cond else f":: {str(detail)[:500]}", flush=True)


def argv():
    try:
        from amp import argv as amp_argv
        return amp_argv(PORT)
    except ImportError:  # nhánh main: chỉ có bản Python
        return [sys.executable, "-m", "uvicorn", "app.main:app", "--port", str(PORT)]


def sql(q, *args):
    con = sqlite3.connect(D / "appmanager.db", timeout=15)
    try:
        rows = con.execute(q, args).fetchall()
        con.commit()
        return rows
    finally:
        con.close()


def admins():
    return [r[0] for r in sql("SELECT username FROM users WHERE role = 'admin' AND disabled = 0 ORDER BY username")]


def snapshot():
    return sql("SELECT * FROM users")


def restore(rows):
    """Trả bảng users + cookie đăng nhập về như trước (cả session_ver nên phiên cũ dùng lại được)."""
    con = sqlite3.connect(D / "appmanager.db", timeout=15)
    with con:
        con.execute("DELETE FROM users")
        con.executemany(f"INSERT INTO users VALUES ({','.join('?' * len(rows[0]))})", rows)
    con.close()
    for c, jar in JARS:
        c.cookies.clear()
        c.cookies.update(jar)


def together(*calls):
    out = [None] * len(calls)
    gate = threading.Barrier(len(calls))

    def run(i):
        gate.wait()
        out[i] = calls[i]()
    ts = [threading.Thread(target=run, args=(i,)) for i in range(len(calls))]
    for t in ts:
        t.start()
    for t in ts:
        t.join()
    return out


env = {**os.environ, "APP_DATA_DIR": str(D), "NO_PROXY": "127.0.0.1,localhost", "no_proxy": "127.0.0.1,localhost"}
procs = [subprocess.Popen(argv(), cwd=ROOT, env=env, stdout=open(S / "server.log", "w"), stderr=subprocess.STDOUT),
         subprocess.Popen([sys.executable, str(Path(__file__).resolve().parent / "oidc_mock.py"), str(PORT + 1)], env=env)]
try:
    for _ in range(80):
        try:
            if httpx.get(B + "/login", timeout=2, trust_env=False).status_code < 500 and httpx.get(MOCK + "/jwks", timeout=2, trust_env=False).status_code == 200:
                break
        except httpx.HTTPError:
            time.sleep(0.25)

    def browser():
        return httpx.Client(base_url=B, headers={"Origin": B}, timeout=60, trust_env=False)

    def sign_in(name):
        c = browser()
        r = c.post("/api/auth/login", json={"username": name, "password": PW})
        assert r.status_code == 200, r.text
        JARS.append((c, dict(c.cookies)))
        return c

    browser().post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW})
    a = sign_in("admin")
    r = a.post("/api/users", json={"username": "boss2", "role": "admin", "password": PW, "new": True})
    assert r.status_code == 200, r.text
    b = sign_in("boss2")
    two = snapshot()

    def edit(c, name, **kw):
        return lambda: c.post("/api/users", json={"username": name, **kw})

    def remove(c, name):
        return lambda: c.post("/api/users/delete", json={"username": name})

    new_pw = "Other-Passw0rd!y"
    cases = {
        "demote each other": lambda: (edit(a, "boss2", role="viewer"), edit(b, "admin", role="viewer")),
        "step down together": lambda: (edit(a, "admin", role="operator"), edit(b, "boss2", role="operator")),
        "demote each other + reset the password": lambda: (edit(a, "boss2", role="viewer", password=new_pw), edit(b, "admin", role="viewer", password=new_pw)),
        "step down together + new password": lambda: (edit(a, "admin", role="viewer", password=new_pw), edit(b, "boss2", role="viewer", password=new_pw)),
        "disable each other": lambda: (edit(a, "boss2", role="admin", disabled=True), edit(b, "admin", role="admin", disabled=True)),
        "disable each other + reset the password": lambda: (edit(a, "boss2", role="admin", disabled=True, password=new_pw), edit(b, "admin", role="admin", disabled=True, password=new_pw)),
        "delete each other": lambda: (remove(a, "boss2"), remove(b, "admin")),
        "demote + reset the password while being deleted": lambda: (edit(a, "boss2", role="viewer", password=new_pw), remove(b, "admin")),
    }
    for name, make in cases.items():
        lost, odd = 0, []
        for _ in range(ROUNDS):
            res = together(*make())
            left = admins()
            lost += not left
            oks = [x.status_code for x in res].count(200)
            bad = [x for x in res if x.status_code not in (200, 400, 401, 403)]
            if left and (len(left) != 1 or oks != 1 or bad):
                odd.append((left, [(x.status_code, x.text[:120]) for x in res]))
            after = {u[0]: u for u in sql("SELECT username, password_hash, session_ver FROM users")}
            before = {u[1]: u for u in two}
            for u in left:  # yêu cầu bị từ chối không được đổi gì của Quản trị còn lại
                if after[u][1] not in before[u]:
                    odd.append(("password of the remaining administrator changed", u))
            restore(two)
        check(f"{name}: one administrator left ({ROUNDS} rounds)", lost == 0, f"no administrator left in {lost}/{ROUNDS} rounds")
        check(f"{name}: one request passes, the other is refused and changes nothing", lost > 0 or not odd, odd[:2])

    # Tài khoản bị xoá đúng lúc đang được sửa: không lỗi 5xx, không báo xoá hai lần
    lost, errs = 0, []
    for i in range(ROUNDS * 5):
        res = together(edit(a, "admin", role="viewer"), remove(b, "admin"))
        lost += not admins()
        errs += [x.text[:120] for x in res if x.status_code >= 500]
        restore(two)
    check(f"step down while being deleted: no server error, one administrator left ({ROUNDS * 5} rounds)", not errs and not lost, (len(errs), lost, errs[:2]))
    sql("INSERT INTO users (username, password_hash, role, session_ver) SELECT 'third', password_hash, 'viewer', 1 FROM users WHERE username = 'admin'")
    three, odd = snapshot(), []
    n0 = sql("SELECT COUNT(*) FROM audit_log WHERE action = 'user_delete' AND target = 'third'")[0][0]
    for _ in range(ROUNDS):
        res = sorted(x.status_code for x in together(remove(a, "third"), remove(b, "third")))
        if res != [200, 404]:
            odd.append(res)
        restore(three)
    n1 = sql("SELECT COUNT(*) FROM audit_log WHERE action = 'user_delete' AND target = 'third'")[0][0]
    check("two administrators delete the same account: one 200, one 404, logged once", not odd and n1 - n0 == ROUNDS, (odd[:3], n1 - n0))
    restore(two)

    def vanish(column):
        """Trigger: tài khoản biến mất ngay trước khi cột này được ghi (dựng lại đúng khe đua, lần nào cũng trúng)."""
        sql(f"CREATE TRIGGER vanish BEFORE UPDATE OF {column} ON users BEGIN DELETE FROM users WHERE id = OLD.id; SELECT RAISE(IGNORE); END")

    # Chỉ bản Go: Python xử lý mỗi yêu cầu liền một mạch trong một luồng nên không có khe này
    GO = os.environ.get("AMP_IMPL") == "go"
    if GO:
        for name, column, call in (
            ("role change, before the write", "role", edit(a, "boss2", role="viewer")),
            ("role change, while sessions are revoked", "session_ver", edit(a, "boss2", role="viewer")),
            ("own password, before the write", "password_hash", lambda: b.post("/api/auth/password", json={"current_password": PW, "new_password": new_pw})),
            ("2FA setup", "totp_pending", lambda: b.post("/api/auth/2fa/setup", json={})),
        ):
            vanish(column)
            r = call()
            sql("DROP TRIGGER vanish")
            check(f"account deleted meanwhile, {name}: 404", r.status_code == 404 and admins() == ["admin"], (r.status_code, r.text, admins()))
            restore(two)
        vanish("session_ver")
        r = b.post("/api/auth/password", json={"current_password": PW, "new_password": new_pw})
        sql("DROP TRIGGER vanish")
        check("account deleted meanwhile, own password while sessions are revoked: no server error, signed out",
              r.status_code == 200 and b.get("/api/auth/me").status_code == 401, (r.status_code, r.text))
        restore(two)

    # Một mình: báo lỗi rõ như trước, không đổi gì
    sql("UPDATE users SET role = 'viewer' WHERE username = 'boss2'")
    one = snapshot()
    r = edit(a, "admin", role="viewer", password=new_pw)()
    check("the only administrator cannot step down (400 + message), password unchanged", r.status_code == 400 and KEEP in r.text and snapshot() == one, r.text)
    restore(two)
    r = edit(a, "boss2", role="viewer", password=new_pw)()
    check("one of two administrators can still be demoted with a new password", r.status_code == 200 and admins() == ["admin"], r.text)
    r = remove(a, "boss2")()
    check("a demoted account can be deleted", r.status_code == 200 and len(snapshot()) == 1, r.text)
    restore(two)
    sql("UPDATE users SET disabled = 1 WHERE username = 'boss2'")
    r = edit(a, "admin", role="viewer")()
    check("a disabled administrator does not count", r.status_code == 400 and KEEP in r.text and admins() == ["admin"], r.text)
    r = remove(a, "boss2")()
    check("a disabled administrator can be deleted", r.status_code == 200, r.text)
    restore(two)

    # SSO: hai Quản trị do SSO tạo cùng bị nhà cung cấp chuyển sang nhóm Chỉ xem
    r = a.post("/api/sso", json={"enabled": True, "label": "Mock", "issuer": MOCK, "client_id": "appmanager", "client_secret": "s3cret-value",
                                 "admin_groups": "amp-admins", "viewer_groups": "amp-view", "default_role": "none"})
    assert r.status_code == 200, r.text

    def ticket(n, group):
        """Đi tới bước quay lại AppManager (chưa gọi callback)."""
        httpx.post(MOCK + "/admin", json={"user": {"sub": f"s-{n}", "preferred_username": f"sso{n}", "email": f"sso{n}@example.com", "groups": [group]}}, trust_env=False)
        c = browser()
        to = c.get("/api/auth/oidc/login").headers["location"]
        back = httpx.get(to, trust_env=False).headers["location"]
        return lambda: c.get(back)

    for n in (1, 2):
        r = ticket(n, "amp-admins")()
        assert r.headers.get("location") == "/", r.headers
    sql("UPDATE users SET role = 'viewer' WHERE username IN ('admin', 'boss2')")
    sso_two = snapshot()
    check("two administrators created by SSO", admins() == ["sso1", "sso2"], admins())
    lost, odd = 0, []
    for _ in range(ROUNDS):
        res = together(ticket(1, "amp-view"), ticket(2, "amp-view"))
        left = admins()
        lost += not left
        if left and (len(left) != 1 or [x.headers.get("location") for x in res] != ["/", "/"]):
            odd.append((left, [(x.status_code, x.headers.get("location")) for x in res]))
        restore(sso_two)
    check(f"SSO groups demote both at the same moment: one administrator left ({ROUNDS} rounds)", lost == 0, f"no administrator left in {lost}/{ROUNDS} rounds")
    check("SSO: both sign-ins still work, exactly one keeps the role", lost > 0 or not odd, odd[:2])
    sql("UPDATE users SET role = 'viewer' WHERE username = 'sso2'")
    n0 = sql("SELECT COUNT(*) FROM audit_log WHERE action = 'user_edit' AND target = 'sso1'")[0][0]
    r = ticket(1, "amp-view")()
    check("SSO: the last administrator keeps the role and is signed in; no role change in the activity log",
          r.headers.get("location") == "/" and admins() == ["sso1"]
          and sql("SELECT COUNT(*) FROM audit_log WHERE action = 'user_edit' AND target = 'sso1'")[0][0] == n0, r.headers)
    restore(sso_two)

    if GO:
        for name, column, group in (("role sync", "role", "amp-view"), ("sign-in time", "last_login", "amp-admins")):
            go = ticket(1, group)
            vanish(column)
            r = go()
            sql("DROP TRIGGER vanish")
            check(f"SSO account deleted meanwhile ({name}): back to the sign-in page, no session",
                  r.status_code == 303 and "/login?sso_error=" in r.headers.get("location", "") and "amp_session" not in r.cookies, (r.status_code, r.headers))
            restore(sso_two)

    # SSO hạ một người trong lúc người đó hạ người kia (kèm mật khẩu mới)
    sql("UPDATE users SET role = 'admin' WHERE username = 'admin'")
    sql("UPDATE users SET role = 'viewer' WHERE username = 'sso2'")
    mixed = snapshot()
    lost = 0
    for _ in range(ROUNDS):
        together(ticket(1, "amp-view"), edit(a, "admin", role="viewer", password=new_pw))
        lost += not admins()
        restore(mixed)
    check(f"SSO sync while another administrator steps down: one administrator left ({ROUNDS} rounds)", lost == 0, f"no administrator left in {lost}/{ROUNDS} rounds")
finally:
    for p in procs:
        p.terminate()
    for p in procs:
        p.wait(10)
print("SUMMARY", sum(RESULTS), "/", len(RESULTS), flush=True)
sys.exit(0 if all(RESULTS) else 1)
