"""X — Web Push + Email (bước 3.3): hai bản chạy CÙNG LÚC trên cùng thư mục dữ liệu. Khoá VAPID do bản Python tạo được bản
Go dùng tiếp (thiết bị KHÔNG phải đăng ký lại) và ngược lại; GET /api/notify/webpush giống từng byte; thiết bị đăng ký ở bản
này nhận được tin do bản kia gửi (giải mã được, chữ ký VAPID đúng khoá cũ); cùng thao tác đăng ký / xoá / lỗi 400 → cùng phản
hồi + cùng JSON lưu (trừ id / thời gian ngẫu nhiên); Email: bản Go gửi bằng kênh do bản Python lưu. Cần AMP_PY + AMP_GO."""
import json
import sys
import threading
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from fakenet import FakeNet, resp  # noqa: E402
from lib import Server, check, summary  # noqa: E402
from smtpfix import FakeSMTP  # noqa: E402
from pushdev import Device, vapid_ok  # noqa: E402

PW = "Cross-Passw0rd!"
net = FakeNet()
smtp = FakeSMTP(net.ctx)
got: list = []
glock = threading.Lock()


def push(req):
    with glock:
        got.append(req)
    return resp(201, b"", ctype="text/plain")


net.route("fcm.googleapis.com", push)
net.route("web.push.apple.com", push)


def take():
    with glock:
        out = list(got)
        got.clear()
    return out


def same(code, desc, a, b):
    check(code, desc, a == b, f"\npy: {a!r}"[:900] + f"\ngo: {b!r}"[:900])


def subs(srv):
    v = srv.sql("SELECT value FROM settings WHERE key='webpush_subs'")
    return json.loads(v[0][0]) if v else None


def norm(items):
    return [{k: v for k, v in x.items() if k not in ("id", "created")} for x in (items or [])]


py = go = None
try:
    py = Server("python", **net.env())
    c = py.client()
    c.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    gp = c.get("/api/notify/webpush")
    go = Server("go", data=py.data, **net.env())
    cg = go.client()
    cg.cookies.set("amp_session", c.cookies.get("amp_session"))
    gg = cg.get("/api/notify/webpush")
    same("X-wp-01", "VAPID key made by Python → Go returns the same key and an identical GET", (gp.status_code, gp.text),
         (gg.status_code, gg.text))
    pk = gp.json()["public_key"]

    dev = Device("https://fcm.googleapis.com/fcm/send/cross-1")
    r = c.post("/api/notify/webpush/subscribe", json={"subscription": dev.sub(), "name": "Phone"})
    same("X-wp-02", "device subscribed on Python → GET identical on both", c.get("/api/notify/webpush").text,
         cg.get("/api/notify/webpush").text)
    take()
    r = cg.post("/api/notify/webpush/test", json={"id": r.json()["device"]["id"]})
    reqs = take()
    ok_v, claims = vapid_ok(reqs[0], pk, "https://fcm.googleapis.com") if reqs else (False, "")
    msg = dev.decrypt(reqs[0].body) if reqs else {}
    check("X-wp-03", "Go pushes to the device Python registered: decrypts with the browser key, VAPID signed with the OLD key",
          r.json() == {"ok": True, "message": "Phone: OK"} and ok_v and msg.get("tag") == "test", r.text + claims)

    # cùng thao tác trên mỗi bản (khôi phục DB giữa hai lần) → cùng phản hồi (trừ id / created) + cùng JSON lưu
    dev2 = Device("https://web.push.apple.com/cross-2")
    ops = [("subscribe", {"subscription": dev2.sub(), "name": " Mac\tbook "}),
           ("subscribe", {"subscription": dev.sub(), "name": "again"}),
           ("subscribe", {"subscription": {"endpoint": "http://x"}}),
           ("subscribe", {"subscription": "nope"}),
           ("delete", {"id": "nope"}),
           ("test", {"id": "nope"})]
    for i, (op, body) in enumerate(ops):
        before = py.sql("SELECT key, value FROM settings WHERE key IN ('webpush_subs', 'notify_channels')")
        rp = c.post(f"/api/notify/webpush/{op}", json=body)
        ap = subs(py)
        py.sql("DELETE FROM settings WHERE key IN ('webpush_subs', 'notify_channels')")
        for k, v in before:
            py.sql("INSERT INTO settings (key, value) VALUES (?, ?)", (k, v))
        rg = cg.post(f"/api/notify/webpush/{op}", json=body)
        ag = subs(py)

        def shape(x):
            try:
                j = x.json()
                if isinstance(j.get("device"), dict):
                    j["device"] = {k: v for k, v in j["device"].items() if k not in ("id", "created", "ep")}
                return x.status_code, j
            except ValueError:
                return x.status_code, x.text
        same(f"X-wp-op-{i}", f"{op} {json.dumps(body)[:60]}: same response + same stored devices", (shape(rp), norm(ap)),
             (shape(rg), norm(ag)))

    did = cg.get("/api/notify/webpush").json()["devices"][-1]["id"]
    r = cg.post("/api/notify/webpush/delete", json={"id": did})
    same("X-wp-04", "device deleted on Go → GET identical on both afterwards", c.get("/api/notify/webpush").text,
         cg.get("/api/notify/webpush").text)

    # Email: kênh lưu ở bản Python, bản Go gửi
    smtp.starttls = False
    smtp.auth = ["LOGIN"]
    r = c.post("/api/notify/channels", json={"type": "email", "name": "mail", "config": {
        "host": "127.0.0.1", "port": str(smtp.port), "security": "none", "sender": "amp@home.test", "to": "me@home.test",
        "username": "mailer", "password": "s3cret-pw"}})
    cid = r.json()["id"]
    smtp.take()
    rp = c.post("/api/notify/test", json={"id": cid}).json()
    sp = smtp.take()
    rg = cg.post("/api/notify/test", json={"id": cid}).json()
    sg = smtp.take()
    same("X-mail-01", "e-mail channel saved by Python: both send it the same way (result, SMTP login, recipients)",
         (rp, [s["auth"] for s in sp], [[x.upper() for x in s["rcpt"]] for s in sp]),
         (rg, [s["auth"] for s in sg], [[x.upper() for x in s["rcpt"]] for s in sg]))

    py.sql("DELETE FROM settings WHERE key='webpush_vapid'")
    gg = cg.get("/api/notify/webpush")
    gp = c.get("/api/notify/webpush")
    v = json.loads(py.sql("SELECT value FROM settings WHERE key='webpush_vapid'")[0][0])
    same("X-wp-05", "VAPID key made by Go (same stored shape {d, public, created}) → Python returns the same key",
         (gg.status_code, gg.text, list(v)), (gp.status_code, gp.text, ["d", "public", "created"]))
    check("X-wp-06", "new key differs from the old one", gg.json()["public_key"] != pk, gg.text)
finally:
    for s in (go, py):
        if s:
            s.stop()
summary()
