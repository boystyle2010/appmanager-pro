"""X — nhiều máy chủ (bước 3.6): máy chính Python và máy chính Go trên CÙNG thư mục dữ liệu, mỗi bên gọi máy phụ THẬT
bản Python và bản Go (API Token quyền Cập nhật). Kiểm: thêm máy (bản này thêm, bản kia đọc), trạng thái (phiên bản, phạm
vi Token), danh sách app máy phụ, sao lưu, job / log không có → câu lỗi giống nhau, Token bị xoá trên máy phụ → 424.
Cần AMP_PY + AMP_GO."""
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"


def same(code, desc, a, b):
    check(code, desc, a == b, f"\npy: {a!r}"[:900] + f"\ngo: {b!r}"[:900])


def setup(srv, name):
    c = srv.client()
    c.post("/api/auth/setup", json={"username": name, "password": PW, "confirm_password": PW})
    return c


def strip_status(j):
    for s in j.get("servers", []):
        s.pop("status", None)
    return j


def stable(st):
    return {k: v for k, v in st.items() if k not in ("checked", "latency_ms")}


all_ = []
try:
    sec = {}
    for impl in ("python", "go"):
        s = Server(impl)
        all_.append(s)
        cs = setup(s, "sec")
        sec[impl] = (s, cs, cs.post("/api/tokens", json={"name": "primary", "scope": "update"}).json())
    pp = Server("python")
    all_.append(pp)
    cp = setup(pp, "boss")
    pg = Server("go", data=pp.data)
    all_.append(pg)
    cg = pg.client()
    cg.cookies.set("amp_session", cp.cookies.get("amp_session"))

    ids = {}
    for impl, (s, cs, tk) in sec.items():
        adder = cg if impl == "python" else cp     # Go thêm máy phụ Python, Python thêm máy phụ Go
        r = adder.post("/api/servers", json={"name": f"Sec {impl}", "url": s.url, "token": tk["token"]})
        j = r.json()
        ids[impl] = j.get("server", {}).get("id", "")
        st = j.get("status", {})
        check(f"X-srv-01-{impl}", f"{'go' if impl == 'python' else 'python'} primary adds a real {impl} secondary: status ok, scope update",
              r.status_code == 200 and st.get("ok") is True and st.get("scope") == "update" and st.get("version"), r.text)
    same("X-srv-02", "same data dir → GET /api/servers identical (without in-memory status)",
         strip_status(cp.get("/api/servers").json()), strip_status(cg.get("/api/servers").json()))
    sp, sg = cp.get("/api/servers/status").json(), cg.get("/api/servers/status").json()
    same("X-srv-03", "GET /api/servers/status: same status for both secondaries (time fields aside)",
         [stable(x["status"]) for x in sp["servers"]], [stable(x["status"]) for x in sg["servers"]])
    for impl, sid in ids.items():
        for _ in range(3):  # app thật có thể đổi trạng thái giữa 2 lần gọi → thử lại
            a, b = cp.get(f"/api/servers/{sid}/apps"), cg.get(f"/api/servers/{sid}/apps")
            ja, jb = a.json(), b.json()
            for x in (ja, jb):
                x.get("server", {}).pop("status", None)
            if (a.status_code, ja) == (b.status_code, jb):
                break
            time.sleep(2)
        same(f"X-srv-04-{impl}", f"apps of the {impl} secondary identical through both primaries", (a.status_code, ja), (b.status_code, jb))
        reqs = [("GET", f"/api/servers/{sid}/jobs/abcdef12"), ("GET", f"/api/servers/{sid}/backups"),
                ("GET", f"/api/servers/{sid}/apps/no-such-app-x/logs?range=15m"),
                ("POST", f"/api/servers/{sid}/apps/no-such-app-x/restart"),
                ("POST", f"/api/servers/{sid}/apps/no-such-app-x/update")]
        res_p = [(r.status_code, r.text) for r in (cp.request(m, u) for m, u in reqs)]
        res_g = [(r.status_code, r.text) for r in (cg.request(m, u) for m, u in reqs)]
        same(f"X-srv-05-{impl}", f"unknown job / backups / logs + restart + update of unknown app on the {impl} secondary: same answers",
             res_p, res_g)
    for impl, (s, cs, tk) in sec.items():
        cs.post("/api/tokens/delete", json={"id": tk["info"]["id"]})
        sid = ids[impl]
        a, b = cp.post(f"/api/servers/{sid}/check"), cg.post(f"/api/servers/{sid}/check")
        same(f"X-srv-06-{impl}", f"Token deleted on the {impl} secondary → 424 + same message", (a.status_code, a.text), (b.status_code, b.text))
        check(f"X-srv-06b-{impl}", "… and it is 424 (not 401: the browser would sign out)", a.status_code == 424, a.text)
finally:
    for s in all_:
        s.destroy()
summary()
