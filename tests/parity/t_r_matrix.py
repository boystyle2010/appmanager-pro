"""R-matrix — bảng quyền TỰ ĐỘNG trên MỌI route (docs/go/TESTS.md R-matrix-01; bước 1.5).

Danh sách route lấy từ /openapi.json của một máy chủ bản Python (tham chiếu, chạy song song). Với bản đang test:
- chưa đăng nhập: mã trạng thái phải giống bản Python (401 cho route cần đăng nhập, route công khai không 401);
- Chỉ xem / Cập nhật: ô bị cấm theo users.role_allows → 403 với đúng câu báo (kiểm tra TRƯỚC thân request, không có tác dụng phụ);
  ô được phép: GET (và POST của vai trò Cập nhật, thân {}) không được trả 401 / 403 — hết thời gian chờ cũng tính là qua
  (đã qua bước kiểm tra quyền, đang làm việc thật, vd gọi Docker / registry);
- Quản trị: mọi GET không 401 / 403 (POST của Quản trị không gọi để tránh tác dụng phụ: cài Trivy, dọn Docker…).
Bản Go: route chưa chuyển (404 / 405 trong khi bản Python khác) được bỏ qua và đếm riêng — danh sách thu hẹp dần qua các đợt.
Token (bước 1.6, R-matrix-01d/e): Token read / update / full — ô bị cấm (api_tokens.scope_allows, _NEVER, route chỉ cho
phiên web; /api/auth/me chỉ đọc cookie → 401) → 403 / 401 với ĐÚNG mã + câu báo như bản Python (gọi cùng ô ở máy tham chiếu); ô được phép: GET (và POST của
quyền Cập nhật) không 401 / 403. POST của Token full không gọi (tác dụng phụ). WebSocket (R-matrix-02) khi có WebSocket."""
import re
import sys
from pathlib import Path

import httpx

from lib import IMPL, Server, check, summary

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from app.core.api_tokens import scope_allows  # noqa: E402
from app.core.users import denied_detail, role_allows  # noqa: E402

PW = "Test-Passw0rd!x"
SAMPLE = {"name": "x", "id": "1", "job_id": "1", "server_id": "1", "app": "x", "filename": "x.tar.gz", "kind": "x"}


def prepare(srv):
    c = srv.client()
    assert c.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200
    for name, role in (("oper", "operator"), ("view", "viewer")):
        r = c.post("/api/users", json={"username": name, "role": role, "password": PW, "new": True})
        assert r.status_code == 200, r.text
    out = {"admin": c}
    for i, name in enumerate(("oper", "view")):
        s = srv.client()
        s.headers["X-Forwarded-For"] = f"10.30.0.{i + 1}"
        assert s.post("/api/auth/login", json={"username": name, "password": PW}).status_code == 200
        out[{"oper": "operator", "view": "viewer"}[name]] = s
    for scope in ("read", "update", "full"):
        r = c.post("/api/tokens", json={"name": scope, "scope": scope})
        assert r.status_code == 200, r.text
        out["token:" + scope] = srv.client(headers={"Authorization": "Bearer " + r.json()["token"]})
    return out


def fill(path):
    return re.sub(r"\{([^}:]+)(:[^}]*)?\}", lambda m: SAMPLE.get(m.group(1), "x"), path)


def req(c, method, path, timeout):
    """Gửi 1 request; kết nối keep-alive bị máy chủ đóng giữa chừng (uvicorn đóng kết nối rảnh sau 5 s) → thử lại 1 lần."""
    for attempt in (1, 2):
        try:
            return c.request(method, path, json={} if method in ("POST", "PUT", "PATCH", "DELETE") else None, timeout=timeout)
        except (httpx.ReadError, httpx.RemoteProtocolError, httpx.ConnectError):
            if attempt == 2:
                raise


def call(c, method, path, timeout=4.0):
    try:
        return req(c, method, path, timeout).status_code
    except httpx.TimeoutException:
        return "timeout"


ref = Server("python")
ref_sessions = prepare(ref)
spec = ref_sessions["admin"].get("/openapi.json").json()
routes = sorted((m.upper(), p) for p, ops in spec["paths"].items() for m in ops if m.upper() in ("GET", "POST", "PUT", "PATCH", "DELETE"))
anon_ref = {}
ra = ref.client()
for m, p in routes:
    anon_ref[(m, p)] = call(ra, m, fill(p))
check("R-matrix-00", f"reference route list from Python /openapi.json ({len(routes)} routes)", len(routes) > 100, str(len(routes)))

srv = ref if IMPL == "python" else Server()
sess = ref_sessions if IMPL == "python" else prepare(srv)
anon = srv.client()
skipped = []
ported = []
for m, p in routes:
    st = call(anon, m, fill(p))
    # chưa chuyển: 404, hoặc 405 khi một route khác cùng dạng đường dẫn đã có (vd POST /api/apps/{id}/{action})
    if IMPL != "python" and st in (404, 405) and anon_ref[(m, p)] not in (404, 405):
        skipped.append(f"{m} {p}")
        continue
    ported.append((m, p))
    check("R-matrix-01a", f"anonymous {m} {p} → {anon_ref[(m, p)]}", st == anon_ref[(m, p)], f"got {st}")
public = {(m, p) for (m, p) in ported if anon_ref[(m, p)] != 401}
for role in ("viewer", "operator", "admin"):
    c = sess[role]
    for m, p in ported:
        if (m, p) in public:
            continue
        path = fill(p)
        if role_allows(role, m, path):
            if m != "GET" and not (role == "operator" and m == "POST"):
                continue  # POST của Quản trị: không gọi (tác dụng phụ)
            st = call(c, m, path)
            check("R-matrix-01b", f"{role} {m} {p} allowed → not 401/403", st not in (401, 403), f"got {st}")
        else:
            r = req(c, m, path, 10)
            check("R-matrix-01c", f"{role} {m} {p} denied → 403", r.status_code == 403 and r.json() == {"detail": denied_detail(role)}, f"{r.status_code} {r.text[:120]}")
for scope in ("read", "update", "full"):
    c, cref = sess["token:" + scope], ref_sessions["token:" + scope]
    for m, p in ported:
        if (m, p) in public:
            continue
        path = fill(p)
        if scope_allows(scope, m, path):
            if m != "GET" and not (scope == "update" and m == "POST"):
                continue  # POST của Token full: không gọi (tác dụng phụ)
            st = call(c, m, path)
            check("R-matrix-01d", f"token {scope} {m} {p} allowed → not 401/403", st not in (401, 403), f"got {st}")
        else:
            r = req(c, m, path, 10)
            want = req(cref, m, path, 10) if srv is not ref else r
            check("R-matrix-01e", f"token {scope} {m} {p} denied → like Python", r.status_code in (401, 403)
                  and r.status_code == want.status_code and r.json() == want.json(), f"{r.status_code} {r.text[:120]} / python {want.status_code} {want.text[:120]}")
print(f"info: {len(ported)} routes checked, {len(skipped)} not ported to this implementation yet")
if srv is not ref:
    srv.destroy()
ref.destroy()
summary()
