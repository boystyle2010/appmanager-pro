"""X — Thông báo (bước 3.2): hai bản chạy CÙNG LÚC trên cùng thư mục dữ liệu. GET /api/notify giống hệt từng byte;
cùng một thao tác lưu kênh / cài đặt (kể cả lỗi 400 / 422) do bản Python hay bản Go làm đều cho CÙNG phản hồi và CÙNG
chuỗi JSON lưu trong DB (setting notify_channels / notify_*). Cần AMP_PY + AMP_GO."""
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"


def same(code, desc, a, b):
    check(code, desc, a == b, f"\npy: {a!r}"[:900] + f"\ngo: {b!r}"[:900])


def raw(srv):
    return dict(srv.sql("SELECT key, value FROM settings WHERE key LIKE 'notify%'"))


py = go = None
try:
    py = Server("python")
    c = py.client()
    c.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    go = Server("go", data=py.data)
    cg = go.client()
    cg.cookies.set("amp_session", c.cookies.get("amp_session"))
    payloads = [
        {"id": "w1", "type": "webhook", "name": " Hook \u00e9 ", "events": ["security", "x", "security"],
         "config": {"url": "https://h.test/w", "secret": "s", "n": 1.5, "b": False, "l": [1, {"k": "v"}], "z": None, "has_q": 1}},
        {"id": "w1", "type": "webhook", "config": {"url": "https://h.test/w", "secret": "", "encrypt": "1", "enc_key": "k" * 16}},
        {"id": "b1", "type": "bark", "private": True, "enabled": "off", "config": {"device_key": "dk", "encrypt": "0", "enc_iv": "x"}},
        {"id": "e1", "type": "email", "config": {"host": "smtp", "sender": "a@b", "to": "c@d, e@f", "security": "ssl", "password": "p"}},
        {"id": "e1", "type": "email", "config": {"host": "smtp", "sender": "a@b", "to": "c@d", "port": "２５"}},
        {"id": "t1", "type": "telegram", "config": {"bot_token": "x"}},
        {"id": "t1", "type": "telegram", "events": "x"},
        {"id": "w1", "type": "ntfy", "config": {"topic": "t", "secret": ""}},
        {"type": "fax"},
    ]
    for i, p in enumerate(payloads):
        before = raw(py)
        rp = c.post("/api/notify/channels", json=p)
        ap = raw(py)
        py.sql("DELETE FROM settings WHERE key LIKE 'notify%'")
        for k, v in before.items():
            py.sql("INSERT INTO settings (key, value) VALUES (?, ?)", (k, v))
        rg = cg.post("/api/notify/channels", json=p)
        ag = raw(py)
        same(f"X-ch-{i:02d}", f"save {json.dumps(p)[:80]}: same response + same stored JSON", (rp.status_code, rp.text, ap), (rg.status_code, rg.text, ag))
        gp, gg = c.get("/api/notify"), cg.get("/api/notify")
        same(f"X-get-{i:02d}", "GET /api/notify identical", (gp.status_code, gp.text), (gg.status_code, gg.text))
    sets = [{"quiet_enabled": True, "quiet_start": "23:15", "quiet_end": "6:00", "disk_pct": 77, "lang": "ja"},
            {"disk_pct": 1}, {"lang": "vi", "quiet_end": "０６:００"}, {"quiet_enabled": "maybe"}]
    for i, p in enumerate(sets):
        before = raw(py)
        rp = c.post("/api/notify/settings", json=p)
        ap = raw(py)
        py.sql("DELETE FROM settings WHERE key LIKE 'notify%'")
        for k, v in before.items():
            py.sql("INSERT INTO settings (key, value) VALUES (?, ?)", (k, v))
        rg = cg.post("/api/notify/settings", json=p)
        ag = raw(py)
        same(f"X-set-{i}", f"settings {p}", (rp.status_code, rp.text, ap), (rg.status_code, rg.text, ag))
    # dữ liệu cũ / hỏng do người dùng sửa tay: cả hai đọc giống nhau và di chuyển sự kiện mới giống nhau
    for i, (chs, known) in enumerate([
        ('[{"id": "o", "type": "slack", "events": ["security"], "config": {"webhook_url": "https://s"}, "extra": 1}, 5, {"type": "x"}]', '["security"]'),
        ('{"a": 1}', "[]"), ("not json", "{bad"), ('[{"id": "o", "type": "slack", "events": "update_success"}]', '[1]'),
    ]):
        for srv, cl in ((py, c), (go, cg)):
            srv.sql("INSERT OR REPLACE INTO settings (key, value) VALUES ('notify_channels', ?)", (chs,))
            srv.sql("INSERT OR REPLACE INTO settings (key, value) VALUES ('notify_known_events', ?)", (known,))
            r = cl.get("/api/notify")
            if srv is py:
                a = (r.status_code, r.text, raw(py))
            else:
                b = (r.status_code, r.text, raw(py))
        same(f"X-old-{i}", f"old / broken stored channels {chs[:40]} known={known}", a, b)
finally:
    for s in (go, py):
        if s:
            s.stop()
    if py:
        py.destroy()
summary()
