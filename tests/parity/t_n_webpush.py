"""N — Web Push + Email (bước 3.3; docs/go/TESTS.md nhóm N-wp / N-mail).
Web Push: API /api/notify/webpush* (khoá VAPID, đăng ký / thay / tối đa 50 / xoá / gửi thử), dịch vụ push giả trên đúng
tên miền thật (fakenet), giải mã nội dung RFC 8291 bằng ec256 + aes thuần Python của bản gốc, kiểm chữ ký VAPID (ES256),
header TTL / Content-Encoding / Urgency, 404 / 410 → tự xoá thiết bị, lỗi khác → last_error, kênh "webpush" tự tạo,
gửi qua kênh thông báo (sự kiện nghiêm trọng → Urgency high).
Email: máy chủ SMTP giả (smtpfix.py): none / STARTTLS / SSL, đăng nhập CRAM-MD5 → PLAIN → LOGIN như smtplib (thử cách kế
tiếp trên cùng kết nối), các câu lỗi giống smtplib, người nhận bị từ chối một phần / toàn bộ, chặn chèn header."""
import email
import email.policy
import hashlib
import json
import sys
import threading
import time
from pathlib import Path

from fakenet import FakeNet, resp
from lib import IMPL, Server, check, summary
from pushdev import Device, b64u, b64u_dec, vapid_ok
from smtpfix import FakeSMTP

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from app.core import ec256  # noqa: E402

PW = "Test-Passw0rd!x"
net = FakeNet()
smtp = FakeSMTP(net.ctx)
got: list = []
glock = threading.Lock()
status_for: dict = {}   # đường dẫn → mã trả về


def push(req):
    with glock:
        got.append(req)
    st = status_for.get(req.path, 201)
    return resp(st, "gone away" if st >= 400 else b"", ctype="text/plain")


for h in ("fcm.googleapis.com", "web.push.apple.com", "updates.push.services.mozilla.com", "wns2-par02p.notify.windows.com",
          "push.test"):
    net.route(h, push)


def take():
    with glock:
        out = list(got)
        got.clear()
    return out


srv = Server(**net.env())
try:
    adm = srv.client()
    assert adm.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200

    # ================================================================ Web Push
    r = adm.get("/api/notify/webpush")
    js = r.json()
    pk = js.get("public_key", "")
    r2 = adm.get("/api/notify/webpush").json()
    check("N-wp-01", "GET: keys public_key/devices/channel; VAPID key = 65-byte P-256 point (b64url), created once, stable",
          r.status_code == 200 and list(js) == ["public_key", "devices", "channel"] and js["devices"] == [] and js["channel"] is False
          and len(b64u_dec(pk)) == 65 and ec256.on_curve(ec256.decode_point(b64u_dec(pk))) and r2["public_key"] == pk, r.text)
    vap = json.loads(srv.sql("SELECT value FROM settings WHERE key='webpush_vapid'")[0][0])
    check("N-wp-02", "setting webpush_vapid = {d (hex), public, created}; public = d·G",
          list(vap) == ["d", "public", "created"] and b64u(ec256.public_from_private(int(vap["d"], 16))) == pk, str(vap))

    dev_g = Device("https://fcm.googleapis.com/fcm/send/abc123")
    bad = [({"endpoint": "http://fcm.googleapis.com/x", "keys": dev_g.sub()["keys"]}, "Invalid push subscription (endpoint must be HTTPS)"),
           ({"endpoint": "https:///x", "keys": dev_g.sub()["keys"]}, "Invalid push subscription (endpoint must be HTTPS)"),
           ({"endpoint": "https://push.test/" + "x" * 2040, "keys": dev_g.sub()["keys"]}, "Invalid push subscription (endpoint must be HTTPS)"),
           ({"endpoint": "https://push.test/x", "keys": {"p256dh": b64u(b"\x04" + b"\x01" * 64), "auth": b64u(b"a" * 16)}},
            "Invalid push subscription keys"),
           ({"endpoint": "https://push.test/x", "keys": {"p256dh": b64u(dev_g.pub), "auth": b64u(b"a" * 15)}}, "Invalid push subscription keys"),
           ({"endpoint": "https://push.test/x"}, "Invalid push subscription keys")]
    res = [(adm.post("/api/notify/webpush/subscribe", json={"subscription": s}), m) for s, m in bad]
    r422 = adm.post("/api/notify/webpush/subscribe", json={"name": "x"})
    check("N-wp-03", "subscribe validation: HTTPS endpoint ≤ 2048, point on curve, auth 16 bytes → 400 same text; no subscription → 422",
          all(x.status_code == 400 and x.json() == {"detail": m} for x, m in res) and r422.status_code == 422
          and r422.json()["detail"][0]["loc"] == ["body", "subscription"], str([(x.status_code, x.text) for x, _ in res]) + r422.text)

    r = adm.post("/api/notify/webpush/subscribe", json={"subscription": dev_g.sub(), "name": "  My\t\n Phone  "})
    d1 = r.json().get("device", {})
    chans = adm.get("/api/notify").json()["channels"]
    check("N-wp-04", "subscribe → {ok, device}: name whitespace collapsed, service Google, ep = sha256(endpoint)[:16]; channel 'Web Push' created with every event",
          r.status_code == 200 and list(r.json()) == ["ok", "device"]
          and list(d1) == ["id", "name", "user", "service", "ep", "created", "last_ok", "last_error"]
          and d1["name"] == "My Phone" and d1["user"] == "admin" and d1["service"] == "Google" and len(d1["id"]) == 10
          and d1["ep"] == hashlib.sha256(dev_g.endpoint.encode()).hexdigest()[:16] and d1["last_ok"] == 0 and d1["last_error"] == ""
          and len(chans) == 1 and chans[0]["type"] == "webpush" and chans[0]["name"] == "Web Push"
          and chans[0]["events"] == adm.get("/api/notify").json()["events"], r.text + json.dumps(chans))
    r = adm.post("/api/notify/webpush/subscribe", json={"subscription": dev_g.sub(), "name": ""})
    devs = adm.get("/api/notify/webpush").json()
    check("N-wp-05", "same endpoint again → replaced (1 device, new id, empty name → 'Device'); channel not duplicated",
          r.status_code == 200 and len(devs["devices"]) == 1 and devs["devices"][0]["name"] == "Device"
          and devs["devices"][0]["id"] != d1["id"] and devs["channel"] is True
          and len(adm.get("/api/notify").json()["channels"]) == 1, json.dumps(devs))
    gid = devs["devices"][0]["id"]

    dev_a = Device("https://web.push.apple.com/a/QAbcd")
    dev_m = Device("https://updates.push.services.mozilla.com/wpush/v2/zz")
    dev_w = Device("https://wns2-par02p.notify.windows.com/w/?token=1")
    dev_x = Device("https://push.test:8443/p/1")
    ids = {}
    for nm, dv in (("iPhone", dev_a), ("Firefox", dev_m), ("Edge", dev_w), ("Other", dev_x)):
        ids[nm] = adm.post("/api/notify/webpush/subscribe", json={"subscription": dv.sub(), "name": nm}).json()["device"]["id"]
    svc = {d["name"]: d["service"] for d in adm.get("/api/notify/webpush").json()["devices"]}
    check("N-wp-06", "service names: Apple / Mozilla / Microsoft / host for others",
          svc == {"Device": "Google", "iPhone": "Apple", "Firefox": "Mozilla", "Edge": "Microsoft", "Other": "push.test"}, str(svc))

    # gửi thử tới 1 thiết bị
    take()
    r = adm.post("/api/notify/webpush/test", json={"id": ids["iPhone"]})
    reqs = take()
    ok_v, claims = vapid_ok(reqs[0], pk, "https://web.push.apple.com") if reqs else (False, "")
    msg = dev_a.decrypt(reqs[0].body) if reqs else {}
    check("N-wp-07", "test one device → {ok, message 'iPhone: OK'}; 1 POST to the endpoint path",
          r.status_code == 200 and r.json() == {"ok": True, "message": "iPhone: OK"} and len(reqs) == 1
          and reqs[0].method == "POST" and reqs[0].path == "/a/QAbcd", r.text + str([(x.host, x.path) for x in reqs]))
    check("N-wp-08", "headers: TTL 86400, Content-Encoding aes128gcm, octet-stream, Urgency normal; VAPID JWT ES256 verified (aud origin, exp +12 h, sub)",
          bool(reqs) and reqs[0].header("TTL") == "86400" and reqs[0].header("Content-Encoding") == "aes128gcm"
          and reqs[0].header("Content-Type") == "application/octet-stream" and reqs[0].header("Urgency") == "normal" and ok_v,
          str(reqs[0].headers if reqs else "") + claims)
    check("N-wp-09", "payload (RFC 8291, decrypted with the browser key): {title, body, url '/', tag 'test', ts}",
          list(msg) == ["title", "body", "url", "tag", "ts"] and msg["url"] == "/" and msg["tag"] == "test"
          and msg["title"] == "Notifications are on" and msg["body"] == "You'll get alerts on this device." and abs(msg["ts"] - time.time()) < 60, json.dumps(msg))
    last_ok = {d["name"]: d["last_ok"] for d in adm.get("/api/notify/webpush").json()["devices"]}
    check("N-wp-10", "successful send sets last_ok only on that device", last_ok["iPhone"] > 0 and last_ok["Firefox"] == 0, str(last_ok))

    # gửi tới mọi thiết bị: một hết hạn (410), một 404, một lỗi 500
    status_for.update({"/wpush/v2/zz": 410, "/w/": 404, "/p/1": 500})
    r = adm.post("/api/notify/webpush/test", json={})
    reqs = take()
    left = {d["name"]: d for d in adm.get("/api/notify/webpush").json()["devices"]}
    exp = ("Device: OK; iPhone: OK; Firefox: subscription expired — removed (turn notifications on again on that device); "
           "Edge: subscription expired — removed (turn notifications on again on that device); "
           "Other: push service answered HTTP 500 gone away")
    check("N-wp-11", "test all → 5 POSTs in order; 410 / 404 → device removed; 500 → last_error 'HTTP 500 gone away'; ok = any",
          r.json() == {"ok": True, "message": exp} and len(reqs) == 5 and sorted(left) == ["Device", "Other", "iPhone"]
          and left["Other"]["last_error"] == "HTTP 500 gone away" and left["Other"]["last_ok"] == 0,
          r.text + json.dumps(left))
    dec = [dv.decrypt(q.body)["title"] for dv, q in zip((dev_g, dev_a), reqs[:2])]
    check("N-wp-12", "each device gets its own encryption (decrypts with its key)", dec == ["Notifications are on"] * 2, str(dec))
    status_for.clear()

    r = adm.post("/api/notify/webpush/test", json={"id": "nope"})
    check("N-wp-13", "test unknown id → ok false 'No device has turned on push notifications yet'",
          r.json() == {"ok": False, "message": "No device has turned on push notifications yet"}, r.text)

    # gửi qua kênh thông báo: Gửi thử của kênh Web Push
    wch = adm.get("/api/notify").json()["channels"][0]["id"]
    take()
    r = adm.post("/api/notify/test", json={"id": wch})
    reqs = take()
    m0 = dev_g.decrypt(reqs[0].body) if reqs else {}
    check("N-wp-14", "notify channel test → pushes to every device (Urgency normal, tag 'test', url '/'), detail joins results",
          r.json() == {"ok": True, "detail": "Device: OK; iPhone: OK; Other: OK"} and len(reqs) == 3
          and m0.get("tag") == "test" and m0.get("url") == "/" and reqs[0].header("Urgency") == "normal", r.text + json.dumps(m0))

    # sự kiện bảo mật (nghiêm trọng): đổi mật khẩu → Urgency high, tag 'security', không có badge
    take()
    PW2 = "Other-Passw0rd!y"
    rp = adm.post("/api/auth/password", json={"current_password": PW, "new_password": PW2})
    assert rp.status_code == 200, rp.text
    deadline = time.time() + 15
    while time.time() < deadline and len(got) < 3:
        time.sleep(0.2)
    reqs = take()
    m1 = dev_g.decrypt(reqs[0].body) if reqs else {}
    check("N-wp-15", "critical event (security) → Urgency high, tag 'security', url '/', no badge; native title (no emoji)",
          len(reqs) == 3 and all(q.header("Urgency") == "high" for q in reqs) and m1.get("tag") == "security"
          and m1.get("url") == "/" and "badge" not in m1 and m1.get("title", "")[:1].isalnum(), json.dumps(m1))

    r = adm.post("/api/notify/webpush/delete", json={"id": "nope"})
    r2 = adm.post("/api/notify/webpush/delete", json={"id": ids["iPhone"]})
    left = [d["name"] for d in adm.get("/api/notify/webpush").json()["devices"]]
    check("N-wp-16", "delete: unknown → 404 'Device not found'; known → {ok: true}",
          r.status_code == 404 and r.json() == {"detail": "Device not found"} and r2.json() == {"ok": True}
          and left == ["Device", "Other"], r.text + r2.text + str(left))
    acts = srv.sql("SELECT action, target, detail FROM audit_log WHERE action LIKE 'webpush%' ORDER BY id")
    check("N-wp-17", "audit webpush_subscribe (name, service) ×6 and webpush_delete (name)",
          [a[0] for a in acts] == ["webpush_subscribe"] * 6 + ["webpush_delete"]
          and acts[0][1:] == ("My Phone", "Google") and acts[2][1:] == ("iPhone", "Apple") and acts[-1][1:] == ("iPhone", ""), str(acts))

    for i in range(48):
        dv = Device(f"https://push.test/many/{i}")
        rr = adm.post("/api/notify/webpush/subscribe", json={"subscription": dv.sub()})
        assert rr.status_code == 200, rr.text
    r = adm.post("/api/notify/webpush/subscribe", json={"subscription": Device("https://push.test/one-more").sub()})
    r2 = adm.post("/api/notify/webpush/subscribe", json={"subscription": Device("https://push.test/many/3").sub(), "name": "re"})
    n = len(adm.get("/api/notify/webpush").json()["devices"])
    check("N-wp-18", "at most 50 devices → 400 'At most 50 devices'; re-subscribing an existing endpoint still allowed",
          r.status_code == 400 and r.json() == {"detail": "At most 50 devices"} and r2.status_code == 200 and n == 50, r.text + r2.text)

    # ================================================================ Email
    def ch(**cfg):
        base = {"host": "127.0.0.1", "port": str(smtp.port), "security": "none", "sender": "amp@home.test", "to": "me@home.test",
                "username": "mailer", "password": "s3cret-pw"}
        base.update(cfg)
        r_ = adm.post("/api/notify/channels", json={"type": "email", "name": "mail", "config": base})
        assert r_.status_code == 200, r_.text
        return r_.json()["id"]

    def send(cid):
        smtp.take()
        rr = adm.post("/api/notify/test", json={"id": cid}).json()
        return rr, smtp.take()

    def parse(sess):
        return email.message_from_bytes(sess["data"], policy=email.policy.default)

    smtp.starttls = False
    res, ss = send(ch())
    m = parse(ss[0]) if ss and ss[0]["data"] else None
    check("N-mail-01", "security none + login: CRAM-MD5 (rejected by server) → PLAIN on the same connection → 'SMTP OK'",
          res == {"ok": True, "detail": "SMTP OK"} and len(ss) == 1 and ss[0]["auth"] == [("CRAM-MD5", True), ("PLAIN", "\0mailer\0s3cret-pw")]
          and not ss[0]["tls"] and [x.upper() for x in ss[0]["rcpt"]] == ["TO:<ME@HOME.TEST>"], f"{res} {ss}")
    body = m.get_content().replace("\r\n", "\n") if m else ""
    check("N-mail-02", "message: Subject = title, From, To, Date, Message-ID @appmanager-pro, text/plain utf-8, body 'title\\n\\nbody\\n\\n— AppManager Pro'",
          m is not None and m["From"] == "amp@home.test" and m["To"] == "me@home.test" and m["Subject"]
          and m["Message-ID"].endswith("@appmanager-pro>") and m["Date"] and m.get_content_type() == "text/plain"
          and m.get_content_charset() == "utf-8" and body.startswith(m["Subject"] + "\n\n") and body.endswith("\n\n— AppManager Pro\n")
          and m["Content-Transfer-Encoding"] == "8bit"
          and [k for k in m.keys()] == ["Subject", "From", "To", "Date", "Message-ID", "Content-Type", "Content-Transfer-Encoding",
                                        "MIME-Version"], str(m.items() if m else ss))

    smtp.auth = ["LOGIN"]
    res, ss = send(ch(to="me@home.test, you@home.test"))
    m = parse(ss[0]) if ss and ss[0]["data"] else None
    check("N-mail-03", "only LOGIN advertised → AUTH LOGIN <user> then password; several recipients → To 'a, b'",
          res == {"ok": True, "detail": "SMTP OK"} and ss[0]["auth"] == [("LOGIN", "mailer", "s3cret-pw")]
          and ss[0]["cmds"][1].startswith("AUTH LOGIN ") and m["To"] == "me@home.test, you@home.test"
          and len(ss[0]["rcpt"]) == 2, f"{res} {ss}")

    smtp.auth = ["CRAM-MD5", "PLAIN", "LOGIN"]
    smtp.accept = set()
    t0 = time.time()
    res, ss = send(ch(password="wrong"))
    dt = time.time() - t0
    check("N-mail-04", "every method rejected → 3 tries (like other channels), detail \"SMTP: (535, b'5.7.8 bad credentials')\"; tried CRAM-MD5, PLAIN, LOGIN",
          res == {"ok": False, "detail": "SMTP: (535, b'5.7.8 bad credentials')"} and len(ss) == 3
          and [a[0] for a in ss[0]["auth"]] == ["CRAM-MD5", "PLAIN", "LOGIN"] and 5.5 < dt < 30, f"{res} {ss[:1]} {dt:.1f}")
    smtp.accept = {"PLAIN", "LOGIN"}

    smtp.auth = []
    res, _ = send(ch())
    check("N-mail-05", "username set, server has no AUTH → 'SMTP: SMTP AUTH extension not supported by server.'",
          res == {"ok": False, "detail": "SMTP: SMTP AUTH extension not supported by server."}, str(res))
    res, ss = send(ch(username="", password=""))
    check("N-mail-06", "no username → no AUTH command, sent", res == {"ok": True, "detail": "SMTP OK"}
          and not any(c.upper().startswith("AUTH") for c in ss[0]["cmds"]), f"{res} {ss}")
    smtp.auth = ["PLAIN", "LOGIN"]

    res, _ = send(ch(security="starttls", host="localhost"))
    check("N-mail-07", "STARTTLS asked, server does not offer it → 'SMTP: STARTTLS extension not supported by server.'",
          res == {"ok": False, "detail": "SMTP: STARTTLS extension not supported by server."}, str(res))
    smtp.starttls = True
    res, ss = send(ch(security="starttls", host="localhost"))
    cmds = [c.split(" ")[0].upper() for c in ss[0]["cmds"]] if ss else []
    check("N-mail-08", "STARTTLS (certificate checked against the trusted CA): EHLO, STARTTLS, EHLO, AUTH PLAIN inside TLS, sent",
          res == {"ok": True, "detail": "SMTP OK"} and ss[0]["tls"] and cmds[:4] == ["EHLO", "STARTTLS", "EHLO", "AUTH"]
          and ss[0]["auth"][0][0] == "PLAIN", f"{res} {cmds}")
    smtp.implicit_tls = True
    res, ss = send(ch(security="ssl", host="localhost"))
    check("N-mail-09", "SSL (implicit TLS) → sent", res == {"ok": True, "detail": "SMTP OK"} and ss and ss[0]["tls"], f"{res} {ss}")
    smtp.implicit_tls = False

    res, ss = send(ch(to="me@home.test, reject@home.test"))
    check("N-mail-10", "one recipient refused → mail still sent to the others, ok false 'refused: reject@home.test' (counts as a failure: 3 tries)",
          res == {"ok": False, "detail": "refused: reject@home.test"} and ss[0]["data"] and len(ss) == 3, f"{res} {len(ss)}")
    res, ss = send(ch(to="reject@home.test"))
    check("N-mail-11", "all recipients refused → \"SMTP: {'reject@home.test': (550, b'5.1.1 no such user')}\", nothing sent",
          res == {"ok": False, "detail": "SMTP: {'reject@home.test': (550, b'5.1.1 no such user')}"} and not ss[0]["data"]
          and any(c.upper() == "RSET" for c in ss[0]["cmds"]), f"{res} {ss[:1]}")
    res, _ = send(ch(sender="bad@home.test"))
    check("N-mail-12", "sender refused → \"SMTP: (553, b'5.1.8 bad sender', 'bad@home.test')\"",
          res == {"ok": False, "detail": "SMTP: (553, b'5.1.8 bad sender', 'bad@home.test')"}, str(res))
    smtp.reject_data = True
    res, _ = send(ch())
    check("N-mail-13", "message refused after DATA → \"SMTP: (554, b'5.6.0 spam')\"",
          res == {"ok": False, "detail": "SMTP: (554, b'5.6.0 spam')"}, str(res))
    smtp.reject_data = False

    res, ss = send(ch(sender="amp@home.test\nBcc: x@evil.test"))
    check("N-mail-14", "line break in a header value → refused before connecting (no header injection)",
          res == {"ok": False, "detail": "SMTP: Header values may not contain linefeed or carriage return characters"} and ss == [],
          f"{res} {ss}")
    res, _ = send(ch(port="1"))
    check("N-mail-15", "connection refused → ok false, detail starts 'SMTP: ' (wording differs — ALLOWED_DIFF)",
          res["ok"] is False and res["detail"].startswith("SMTP: ") and len(res["detail"]) <= 186, str(res))
finally:
    srv.stop()
summary()
_ = IMPL
