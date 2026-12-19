"""X — Cài đặt chung (bước 3.1): hai bản chạy CÙNG LÚC trên cùng thư mục dữ liệu, so GIỐNG HỆT từng byte:
GET /api/settings (gồm Lịch sử), POST /api/settings (nhiều bộ giá trị, cả 422), /api/history/{id}/log, giờ dọn SSD kế tiếp.
Cần AMP_PY + AMP_GO."""
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"


def same(code, desc, a, b):
    check(code, desc, a == b, f"\npy: {a!r}"[:600] + f"\ngo: {b!r}"[:600])


py = go = None
try:
    py = Server("python")
    c = py.client()
    c.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    go = Server("go", data=py.data)
    cg = go.client()
    cg.cookies.set("amp_session", c.cookies.get("amp_session"))
    py.sql("INSERT INTO update_history (container_name, app_title, from_version, to_version, mode, status, message, log) "
           "VALUES ('a', 'Á <b>', '1', '2', 'manual', 'success', 'ok \u2028', 'l1\nl2 \u00e9')")
    rp, rg = c.get("/api/settings"), cg.get("/api/settings")
    same("X-set-01", "GET /api/settings", (rp.status_code, rp.text), (rg.status_code, rg.text))
    payloads = [
        {},
        {"check_interval_hours": 0, "auto_update_time": "7:5", "auto_prune_enabled": True, "auto_prune_freq": "daily", "auto_prune_time": "5:0"},
        {"auto_prune_enabled": True, "auto_prune_freq": "weekly", "auto_prune_weekday": 3, "github_token": " t ", "backup_keep": "4"},
        {"auto_prune_enabled": True, "auto_prune_freq": "monthly", "auto_prune_images": "all", "auto_prune_cache": False, "health_wait_seconds": 1e2},
        {"auto_prune_enabled": True, "auto_prune_images": "off", "auto_prune_cache": False, "auto_update_time": "24:00", "github_token": None},
        {"check_interval_hours": "x", "auto_rollback": "nope"},
        {"backup_max_mb": 99999999999999999999},
        {"auto_update_time": 5},
    ]
    for i, p in enumerate(payloads):
        rp = c.post("/api/settings", json=p)
        sp = c.get("/api/settings").text
        rg = cg.post("/api/settings", json=p)
        sg = cg.get("/api/settings").text
        same(f"X-set-{i + 2:02d}", f"POST {p}", (rp.status_code, rp.text, sp), (rg.status_code, rg.text, sg))
    hid = py.sql("SELECT id FROM update_history")[0][0]
    for i, path in enumerate([f"/api/history/{hid}/log", "/api/history/0/log", "/api/history/x/log", "/api/history/%20" + str(hid) + "/log"]):
        rp, rg = c.get(path), cg.get(path)
        same(f"X-his-{i}", f"GET {path}", (rp.status_code, rp.text), (rg.status_code, rg.text))
finally:
    for s in (go, py):
        if s:
            s.stop()
    if py:
        py.destroy()
summary()
