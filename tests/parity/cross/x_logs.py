"""X — log / lịch sử tài nguyên / dung lượng / WebSocket trên Docker THẬT (bước 2.4): hai bản chạy CÙNG LÚC trên cùng
thư mục dữ liệu + cùng Docker, so GIỐNG HỆT từng byte: /logs (nhiều bộ lọc + lỗi), /logs/download (thân file),
/api/system/history, /api/system/storage, chữ nhận qua /ws/logs, mã đóng WebSocket; /ws/task-manager: cùng khoá / kiểu,
cùng trường không đổi theo thời gian (CPU / RAM đổi từng giây). Cần Docker + AMP_PY + AMP_GO."""
import json
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import dockerfix  # noqa: E402
from lib import Server, check, summary  # noqa: E402
from logfix import P, setup_containers, teardown_containers, ws_collect  # noqa: E402

PW = "Cross-Passw0rd!"


def same(code, desc, a, b):
    check(code, desc, a == b, f"\npy: {a!r}"[:700] + f"\ngo: {b!r}"[:700])


if not dockerfix.docker_ok():
    print("skip: Docker not available")
    summary()
setup_containers()
py = go = None
try:
    py = Server("python")
    c = py.client()
    c.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    go = Server("go", data=py.data)
    cg = go.client()
    cookie = c.cookies.get("amp_session")
    cg.cookies.set("amp_session", cookie)
    n = P + "log"
    cases = [{}, {"level": "error"}, {"level": "warn"}, {"q": "foo -baz"}, {"q": "ΟΔΟΣ"}, {"q": "error something"}, {"limit": "10"},
             {"limit": "0"}, {"range": "all", "q": "filler 1"}, {"range": "15m", "level": "warn", "q": "-deprecated"}, {"range": "7d"},
             {"range": "nope"}, {"level": "x"}, {"limit": "x"}, {"limit": " 77.0 "}, {"q": "  x  "}]
    for i, q in enumerate(cases):
        rp, rg = c.get(f"/api/apps/{n}/logs", params=q), cg.get(f"/api/apps/{n}/logs", params=q)
        same(f"X-log-{i:02d}", f"/logs {q}", (rp.status_code, rp.text), (rg.status_code, rg.text))
    for i, path in enumerate([f"/api/apps/{P}tty/logs", "/api/apps/ampl-none/logs", "/api/apps/-x/logs", "/api/apps/a%0A/logs"]):
        rp, rg = c.get(path), cg.get(path)
        same(f"X-log-e{i}", f"GET {path}", (rp.status_code, rp.text), (rg.status_code, rg.text))
    for i, q in enumerate([{}, {"range": "1h", "level": "error", "q": "raise"}, {"range": "all", "q": "-filler"}, {"range": "bad"}]):
        rp, rg = c.get(f"/api/apps/{n}/logs/download", params=q), cg.get(f"/api/apps/{n}/logs/download", params=q)
        same(f"X-dl-{i}", f"download {q}: status, type, body", (rp.status_code, rp.headers.get("content-type"), rp.text),
             (rg.status_code, rg.headers.get("content-type"), rg.text))
        if rp.status_code == 200:
            same(f"X-dl-{i}h", "Content-Disposition (same minute)", rp.headers.get("content-disposition")[:-10], rg.headers.get("content-disposition")[:-10])

    now = int(time.time())
    for ts, ct, cpu, mem in ((now - 7200, "a", 1.5, 100), (now - 7200, "b", 2.25, 50), (now - 600, "a", 3.0, 200), (now - 60, "b", 0.1, 7)):
        py.sql("INSERT INTO resource_samples (ts, container, cpu_pct, mem_bytes) VALUES (?, ?, ?, ?)", (ts, ct, cpu, mem))
    for i, q in enumerate([{}, {"container": "a"}, {"hours": "1"}, {"hours": "-5", "container": "b"}, {"hours": "1_0"}, {"hours": "z"}]):
        rp, rg = c.get("/api/system/history", params=q), cg.get("/api/system/history", params=q)
        same(f"X-his-{i}", f"history {q}", (rp.status_code, rp.text), (rg.status_code, rg.text))
    for _ in range(3):  # trạng thái Docker thật có thể đổi giữa 2 lần gọi (container khác vừa dừng / xoá) → thử lại
        rp, rg = c.get("/api/system/storage"), cg.get("/api/system/storage")
        if (rp.status_code, rp.text) == (rg.status_code, rg.text):
            break
        time.sleep(2)
    same("X-sto-1", "storage identical", (rp.status_code, rp.text), (rg.status_code, rg.text))

    # WebSocket: chữ nhận được + mã đóng
    for i, (path, ck, origin, secs) in enumerate([(f"/ws/logs/{n}", cookie, None, 2.5), (f"/ws/logs/{n}", "", None, 2),
                                                  (f"/ws/logs/{n}", cookie, "http://evil.example", 2), (f"/ws/logs/{P}short", cookie, None, 8),
                                                  ("/ws/task-manager", "bad", None, 2)]):
        mp, cp = ws_collect(py, path, ck, origin=origin, seconds=secs)
        mg, cgc = ws_collect(go, path, ck, origin=origin, seconds=secs)
        same(f"X-ws-{i}", f"{path} cookie={bool(ck)} origin={origin}: text + close code", ("".join(mp), cp), ("".join(mg), cgc))
    mp, _ = ws_collect(py, "/ws/logs/ampl-none", cookie, seconds=3)
    mg, _ = ws_collect(go, "/ws/logs/ampl-none", cookie, seconds=3)
    same("X-ws-5", "unknown container: one 'Stream closed' message (text after ': ' may differ)",
         [m.split(": ", 1)[0] for m in mp], [m.split(": ", 1)[0] for m in mg])

    def shape(msgs):
        if not msgs:
            return None
        s = json.loads(msgs[0])
        stable = ("id", "name", "title", "icon", "is_self", "status", "mem_limit")
        tasks = sorted(({k: (v if k in stable else type(v).__name__) for k, v in t.items()} for t in s["tasks"]), key=lambda t: t["name"])
        host = {k: (v if k in ("cpus", "mem_total", "mem_total_text", "running", "total") else type(v).__name__) for k, v in s["host"].items()}
        return list(s), list(s["host"]), [list(t) for t in s["tasks"]][:1], host, tasks
    mp, cp = ws_collect(py, "/ws/task-manager", cookie, seconds=4)
    mg, cgc = ws_collect(go, "/ws/task-manager", cookie, seconds=4)
    same("X-ws-6", "task-manager: keys / order / types / stable fields", (shape(mp), cp), (shape(mg), cgc))
    # cpu_pct / mem_pct của container đang chạy có thể là 0.0 ở cả hai — vẫn phải là float, mem_bytes là int
finally:
    for s in (go, py):
        if s:
            s.stop()
    if py:
        py.destroy()
    teardown_containers()
summary()
