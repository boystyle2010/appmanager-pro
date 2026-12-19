"""N — Thông báo (bước 3.2; docs/go/TESTS.md nhóm N-ch / N-enc / N-priv / N-ev / N-lang): API /api/notify*, kiểm tra
cấu hình kênh (400 / 422 cùng câu), che bí mật, gửi thử thật tới 15 kênh HTTP qua "internet giả" (fakenet: HTTPS tới đúng
tên miền thật / hook.test), thử lại khi lỗi 5xx (3 lần) / không thử lại khi 4xx, giải mã Bark AES-CBC / Webhook AES-256-GCM
+ chữ ký HMAC, chế độ riêng tư, cài đặt (giờ im lặng, ngưỡng ổ đĩa, ngôn ngữ), sự kiện bảo mật (khoá IP, đổi mật khẩu,
Token mới) tới Webhook.
Byte của từng request so với Python ở `go test ./internal/notify` (TestBuildMatchesPython)."""
import base64
import hashlib
import hmac
import json
import re
import sys
import threading
import time
from pathlib import Path

from fakenet import FakeNet, resp
from lib import Server, check, summary

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from app.core import aes  # noqa: E402  (AES thuần Python của bản gốc: giải mã Bark / Webhook)

PW = "Test-Passw0rd!x"
net = FakeNet()
got: list = []
glock = threading.Lock()


def recv(req):
    with glock:
        got.append(req)
    if req.path.endswith("/fail500"):
        return resp(500, "boom " + "x" * 300, ctype="text/plain")
    if req.path.endswith("/fail404"):
        return resp(404, "not here", ctype="text/plain")
    return resp(200, {"ok": True})


for h in ("api.telegram.org", "api.pushover.net", "api.pushbullet.com", "ntfy.sh", "api.day.app", "hook.test"):
    net.route(h, recv)


def take():
    with glock:
        out = list(got)
        got.clear()
    return out


srv = Server(**net.env())
try:
    adm = srv.client()
    assert adm.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200
    r = adm.get("/api/notify")
    js = r.json()
    EVENTS = js.get("events")
    check("N-api-01", "GET /api/notify: keys, no channels, default settings, events, sorted critical",
          r.status_code == 200 and list(js) == ["channels", "settings", "events", "critical"] and js["channels"] == []
          and js["settings"] == {"quiet_enabled": False, "quiet_start": "22:00", "quiet_end": "07:00", "disk_pct": 90, "lang": "en"}
          and list(js["settings"]) == ["quiet_enabled", "quiet_start", "quiet_end", "disk_pct", "lang"]
          and js["events"] == ["update_available", "update_success", "update_failed", "self_update", "app_unhealthy", "server_offline",
                               "disk_low", "security", "vuln_found"]
          and js["critical"] == ["app_unhealthy", "disk_low", "security", "server_offline", "update_failed"], r.text)

    def save(**kw):
        return adm.post("/api/notify/channels", json=kw)

    bad = [
        ({"type": "fax"}, "Unknown channel type"),
        ({"type": "telegram"}, "Missing: bot_token, chat_id"),
        ({"type": "telegram", "config": {"bot_token": "  ", "chat_id": "1"}}, "Missing: bot_token"),
        ({"type": "webhook", "config": {"url": "ftp://x"}}, "url must start with http:// or https://"),
        ({"type": "gotify", "config": {"server": "gotify.local", "app_token": "t"}}, "server must start with http:// or https://"),
        ({"type": "email", "config": {"host": "h", "sender": "a@b", "to": "c@d", "security": "tls"}}, "security must be starttls, ssl or none"),
        ({"type": "email", "config": {"host": "h", "sender": "a@b", "to": "c@d", "port": "0"}}, "Invalid SMTP port"),
        ({"type": "email", "config": {"host": "h", "sender": "a@b", "to": "c@d", "port": "70000"}}, "Invalid SMTP port"),
        ({"type": "email", "config": {"host": "h", "sender": "a@b", "to": "c@d", "port": "2 5"}}, "Invalid SMTP port"),
        ({"type": "email", "config": {"host": "h", "sender": "ab", "to": "c@d"}}, "Enter valid e-mail addresses"),
        ({"type": "email", "config": {"host": "h", "sender": "a@b", "to": "c@d; e"}}, "Enter valid e-mail addresses"),
        ({"type": "apprise", "config": {"server": "http://a"}}, "Enter Apprise URLs or a configuration key"),
        ({"type": "telegram", "config": {"bot_token": "t", "chat_id": "1", "encrypt": "1"}}, "Content encryption is only available for Bark and Webhook"),
        ({"type": "bark", "config": {"device_key": "k", "encrypt": "1", "enc_key": "short", "enc_iv": "1234567890123456"}},
         "Bark encryption: the key must be 16, 24 or 32 characters (AES128/192/256) and the IV 16 characters"),
        ({"type": "bark", "config": {"device_key": "k", "encrypt": "1", "enc_key": "é" * 8, "enc_iv": "1234567890123456"}}, None),
        ({"type": "bark", "config": {"device_key": "k", "encrypt": "1", "enc_key": "1234567890123456", "enc_iv": "123"}},
         "Bark encryption: the key must be 16, 24 or 32 characters (AES128/192/256) and the IV 16 characters"),
        ({"type": "webhook", "config": {"url": "https://hook.test/", "encrypt": "1", "enc_key": "é" * 15}},
         "Webhook encryption: use a key of at least 16 characters"),
    ]
    res = []
    for body, want in bad:
        r = save(**body)
        res.append((r.status_code, r.json().get("detail")) if r.status_code != 200 else (200, None))
    exp = [(400, w) if w else (200, None) for _, w in bad]
    check("N-ch-18a", "invalid channel config → 400 with the same message (Bark key counted in bytes: 8×'é' = 16 bytes OK)",
          res == exp, "\n".join(f"{a} != {b}" for a, b in zip(res, exp) if a != b))
    adm.post("/api/notify/channels/delete", json={"id": next(c["id"] for c in adm.get("/api/notify").json()["channels"])})

    r422 = [save(), save(type=1), save(type="webhook", events="x"), save(type="webhook", events=["update_success", 2, None]),
            save(type="webhook", config=[]), save(type="webhook", enabled="maybe")]
    det = [x.json()["detail"] for x in r422]
    check("N-api-02", "422: body missing / type not str / events not list / non-str items (loc with index) / config not dict / bad bool",
          [x.status_code for x in r422] == [422] * 6 and det[1][0]["loc"] == ["body", "type"] and det[2][0]["type"] == "list_type"
          and [d["loc"] for d in det[3]] == [["body", "events", 1], ["body", "events", 2]] and det[4][0]["type"] == "dict_type"
          and det[5][0]["type"] == "bool_parsing", json.dumps(det)[:600])

    r = save(type="webhook", name="  ", events=["security", "nope", "security", "update_success"],
             config={"url": " https://hook.test/w ", "secret": "s3cr3t", "num": 1.0, "big": 10 ** 20, "flag": True, "nest": {"a": [1, "b'"]},
                     "none": None, "has_secret": True, "e": 1e2, "neg": -0, "uni": "\u2003x\u2003"})
    wid = r.json().get("id", "")
    ch = next((c for c in adm.get("/api/notify").json()["channels"] if c["id"] == wid), {})
    check("N-ch-18b", "save → {ok, id(12 hex)}; name '  ' → '' (only a missing / empty name becomes 'Webhook'); events filtered (dups kept); config values str()+strip, None / has_* dropped",
          r.status_code == 200 and list(r.json()) == ["ok", "id"] and re.fullmatch(r"[0-9a-f]{12}", wid) is not None
          and list(ch) == ["id", "type", "name", "enabled", "private", "events", "config", "last"] and ch["name"] == ""
          and ch["events"] == ["security", "security", "update_success"] and ch["enabled"] is True and ch["private"] is False
          and ch["last"] == {}
          and ch["config"] == {"url": "https://hook.test/w", "secret": "", "num": "1.0", "big": "100000000000000000000", "flag": "True",
                               "nest": "{'a': [1, \"b'\"]}", "e": "100.0", "neg": "0", "uni": "x", "has_secret": True}
          and list(ch["config"])[-1] == "has_secret", json.dumps(ch))

    # sửa: bí mật để trống = giữ bí mật cũ; tên dài cắt 60 ký tự; chuyển cuối danh sách
    tg = save(type="telegram", config={"bot_token": "123:AB", "chat_id": "-1"}).json()["id"]
    r0 = save(type="discord", config={"webhook_url": "https://hook.test/d"})
    dn = next(c["name"] for c in adm.get("/api/notify").json()["channels"] if c["id"] == r0.json()["id"])
    adm.post("/api/notify/channels/delete", json={"id": r0.json()["id"]})
    r = save(id=wid, type="webhook", name="Ü" * 70 + "  ", events=[], config={"url": "https://hook.test/w", "secret": ""})
    chans = adm.get("/api/notify").json()["channels"]
    check("N-ch-18c", "no name → type.title() ('Discord'); edit keeps same id, empty secret keeps the old one (has_secret), name cut to 60, edited channel moves last, events [] → all",
          dn == "Discord" and r.json().get("id") == wid and [c["id"] for c in chans] == [tg, wid] and chans[1]["name"] == "Ü" * 60
          and chans[1]["config"].get("has_secret") is True and len(chans[1]["events"]) == 9, json.dumps(chans)[:500])

    take()
    t0 = time.time()
    r = adm.post("/api/notify/test", json={"id": wid})
    reqs = take()
    body = reqs[0].body if reqs else b""
    p = json.loads(body or b"{}")
    sig = reqs[0].header("x-appmanager-signature") if reqs else ""
    check("N-enc-02", "Gửi thử Webhook: {ok, detail 'HTTP 200'}; JSON (event test, title, message, data {}, time, source) + HMAC-SHA256 with the kept secret",
          r.json() == {"ok": True, "detail": "HTTP 200"} and len(reqs) == 1 and reqs[0].method == "POST" and reqs[0].path == "/w"
          and list(p) == ["event", "title", "message", "data", "time", "source"] and p["event"] == "test"
          and p["title"] == "🔔 Test notification" and p["message"] == "AppManager Pro can reach this channel." and p["data"] == {}
          and abs(p["time"] - t0) < 30 and p["source"] == "appmanager-pro" and reqs[0].header("content-type") == "application/json"
          and sig == "sha256=" + hmac.new(b"s3cr3t", body, hashlib.sha256).hexdigest()
          and b'": ' in body and b'", "' in body, f"{r.text} {body[:300]!r} {sig}")
    last = next(c for c in adm.get("/api/notify").json()["channels"] if c["id"] == wid)["last"]
    check("N-ch-18d", "last result stored on the channel {ok, detail, at}", list(last) == ["ok", "detail", "at"] and last["ok"] is True
          and last["detail"] == "HTTP 200" and abs(last["at"] - time.time()) < 60, str(last))

    f5 = save(type="webhook", name="f5", config={"url": "https://hook.test/fail500"}).json()["id"]
    f4 = save(type="webhook", name="f4", config={"url": "https://hook.test/fail404"}).json()["id"]
    take()
    t0 = time.time()
    r5 = adm.post("/api/notify/test", json={"id": f5}).json()
    dt = time.time() - t0
    n5 = len(take())
    r4 = adm.post("/api/notify/test", json={"id": f4}).json()
    n4 = len(take())
    check("N-ch-19", "HTTP 500 → 3 tries (waits 2 + 4 + 6 s), detail 'HTTP 500: <first 150 chars>'; HTTP 404 → 1 try",
          r5 == {"ok": False, "detail": "HTTP 500: " + ("boom " + "x" * 300)[:150]} and n5 == 3 and 11.5 < dt < 40
          and r4 == {"ok": False, "detail": "HTTP 404: not here"} and n4 == 1, f"{r5} n5={n5} dt={dt:.1f} {r4} n4={n4}")
    r = adm.post("/api/notify/test", json={"id": "nope"})
    check("N-api-03", "test unknown channel → 404 'Channel not found'", r.status_code == 404 and r.json() == {"detail": "Channel not found"}, r.text)

    # ---- mỗi kênh HTTP: Gửi thử tới tên miền thật (fakenet)
    KEY16, IV16 = "0123456789abcdef", "fedcba9876543210"
    chans_def = [
        ("telegram", {"bot_token": "123:AB", "chat_id": "-100"}, "api.telegram.org", "/bot123:AB/sendMessage"),
        ("discord", {"webhook_url": "https://hook.test/discord"}, "hook.test", "/discord"),
        ("slack", {"webhook_url": "https://hook.test/slack"}, "hook.test", "/slack"),
        ("teams", {"webhook_url": "https://hook.test/teams"}, "hook.test", "/teams"),
        ("googlechat", {"webhook_url": "https://hook.test/gc?key=a&token=b"}, "hook.test", "/gc?key=a&token=b"),
        ("mattermost", {"webhook_url": "https://hook.test/mm"}, "hook.test", "/mm"),
        ("matrix", {"server": "https://hook.test/", "access_token": "syt", "room_id": "!r:hook.test"}, "hook.test",
         "/_matrix/client/v3/rooms/%21r%3Ahook.test/send/m.room.message/amp"),
        ("signal", {"server": "https://hook.test", "number": "+1", "recipients": "+2;+3"}, "hook.test", "/v2/send"),
        ("ntfy", {"topic": "amp", "token": "tk"}, "ntfy.sh", "/"),
        ("gotify", {"server": "https://hook.test/", "app_token": "a b"}, "hook.test", "/message?token=a+b"),
        ("bark", {"device_key": "dk"}, "api.day.app", "/push"),
        ("bark", {"device_key": "dk", "encrypt": "1", "enc_key": KEY16, "enc_iv": IV16}, "api.day.app", "/push"),
        ("pushover", {"app_token": "at", "user_key": "uk"}, "api.pushover.net", "/1/messages.json"),
        ("pushbullet", {"access_token": "pb"}, "api.pushbullet.com", "/v2/pushes"),
        ("apprise", {"server": "https://hook.test", "key": "k1"}, "hook.test", "/notify/k1"),
        ("webhook", {"url": "https://hook.test/enc", "encrypt": "1", "enc_key": "a long secret key!"}, "hook.test", "/enc"),
    ]
    for i, (t, cfg, host, path) in enumerate(chans_def):
        cid = save(type=t, name=f"{t}{i}", config=cfg).json()["id"]
        take()
        r = adm.post("/api/notify/test", json={"id": cid}).json()
        reqs = take()
        q = reqs[0] if reqs else None
        ok = r == {"ok": True, "detail": "HTTP 200"} and len(reqs) == 1 and q.host == host and q.target.startswith(path)
        detail = f"{r} {[(x.host, x.target) for x in reqs]}"
        if ok:
            ct = q.header("content-type")
            js = json.loads(q.body) if ct == "application/json" else None
            if t == "telegram":
                ok = js == {"chat_id": "-100", "text": "🔔 Test notification\nAppManager Pro can reach this channel.", "disable_web_page_preview": True}
            elif t == "pushover":
                ok = ct == "application/x-www-form-urlencoded" and q.body.startswith(b"token=at&user=uk&title=")
            elif t == "ntfy":
                ok = q.header("authorization") == "Bearer tk" and js["topic"] == "amp" and js["priority"] == 3
            elif t == "matrix":
                ok = q.method == "PUT" and q.header("authorization") == "Bearer syt" and js["format"] == "org.matrix.custom.html"
            elif t == "pushbullet":
                ok = q.header("access-token") == "pb" and js["type"] == "note"
            elif t == "bark" and "encrypt" in cfg:
                plain = aes.cbc_decrypt(KEY16.encode(), IV16.encode(), base64.b64decode(js["ciphertext"]))
                inner = json.loads(plain)
                ok = js["iv"] == IV16 and "title" not in js and inner["title"] == "Notifications are on" and inner["level"] == "active"
                detail += f" {inner}"
            elif t == "bark":
                ok = js["title"] == "Notifications are on" and js["body"] == "You'll get alerts on this device." and js["group"] == "AppManager Pro"
            elif t == "webhook":
                raw = base64.b64decode(json.loads(q.body)["encrypted"])
                inner = json.loads(aes.gcm_decrypt(hashlib.sha256(b"a long secret key!").digest(), raw[:12], raw[12:]))
                ok = list(json.loads(q.body)) == ["encrypted", "alg", "source"] and inner["event"] == "test" and inner["data"] == {}
            detail += f" {q.body[:200]!r}"
        check(f"N-ch-{i + 1:02d}", f"Gửi thử {t}{' (encrypted)' if 'encrypt' in cfg else ''} → right host / path / content", ok, detail)

    # ---- riêng tư + ngôn ngữ (tin thử luôn đầy đủ; tin sự kiện chỉ có câu chung)
    sec = save(type="webhook", name="sec", private=False, events=["security"], config={"url": "https://hook.test/sec"}).json()["id"]
    prv = save(type="webhook", name="prv", private=True, events=["security"], config={"url": "https://hook.test/prv"}).json()["id"]
    off = save(type="webhook", name="off", enabled=False, events=["security"], config={"url": "https://hook.test/off"}).json()["id"]
    for c in adm.get("/api/notify").json()["channels"]:
        if c["id"] not in (sec, prv, off):
            adm.post("/api/notify/channels/delete", json={"id": c["id"]})
    take()
    u = adm.post("/api/tokens", json={"name": "ci {scope}", "scope": "read", "days": 0})
    time.sleep(3)
    reqs = take()
    by = {q.path: json.loads(q.body) for q in reqs}
    s1, p1 = by.get("/sec", {}), by.get("/prv", {})
    check("N-ev-sec-01", "new Token → security event to enabled channels only; data {token, scope}; {scope} inside the name is filled in (trf order)",
          u.status_code == 200 and sorted(by) == ["/prv", "/sec"] and s1.get("event") == "security" and s1.get("title") == "🔒 Security"
          and s1.get("message") == 'A new API token "ci read" (read) was created by admin (IP 127.0.0.1).'
          and s1.get("data") == {"token": "ci {scope}", "scope": "read"}, json.dumps(by)[:600])
    check("N-priv-01", "private channel: generic text, empty data", p1.get("message") == "Open AppManager Pro to see the details." and p1.get("data") == {}
          and p1.get("title") == "🔒 Security", json.dumps(p1))

    r = adm.post("/api/notify/settings", json={"lang": "vi", "disk_pct": 10, "quiet_enabled": None, "quiet_start": "7:00", "quiet_end": "06:30"})
    st = r.json().get("settings", {})
    check("N-set-01", "settings: lang vi, disk_pct clamp 50, None ignored, bad HH:MM ignored, good one saved",
          r.status_code == 200 and list(r.json()) == ["ok", "settings"]
          and st == {"quiet_enabled": False, "quiet_start": "22:00", "quiet_end": "06:30", "disk_pct": 50, "lang": "vi"}, r.text)
    r2 = [adm.post("/api/notify/settings", json=x).json()["settings"] for x in ({"disk_pct": 0}, {"disk_pct": 500, "lang": "xx"},
                                                                                {"lang": "ja"}, {"quiet_enabled": "yes", "quiet_start": "２２:００"})]
    check("N-set-02", "disk_pct 0 = unchanged, 500 → 99, unknown lang ignored, ja accepted, quiet on, Unicode digits accepted (isdigit)",
          [x["disk_pct"] for x in r2] == [50, 99, 99, 99] and [x["lang"] for x in r2] == ["vi", "vi", "ja", "ja"]
          and r2[3]["quiet_enabled"] is True and r2[3]["quiet_start"] == "２２:００", json.dumps(r2, ensure_ascii=False))
    r = adm.post("/api/notify/settings", json={"disk_pct": "abc"})
    check("N-set-03", "settings 422 (disk_pct not int)", r.status_code == 422 and r.json()["detail"][0]["loc"] == ["body", "disk_pct"], r.text)
    adm.post("/api/notify/settings", json={"lang": "vi", "quiet_enabled": False})

    # đổi mật khẩu (tiếng Việt) → sự kiện bảo mật
    take()
    r = adm.post("/api/auth/password", json={"current_password": PW, "new_password": PW + "2"})
    time.sleep(3)
    by = {q.path: json.loads(q.body) for q in take()}
    s1 = by.get("/sec", {})
    check("N-ev-sec-02", "password change → security (vi): title / message / data {kind, user}", r.status_code == 200
          and s1.get("title") == "🔒 Bảo mật" and s1.get("message") == "Mật khẩu của admin vừa được đổi (IP 127.0.0.1)."
          and s1.get("data") == {"kind": "password_changed", "user": "admin"}, json.dumps(by, ensure_ascii=False)[:500])

    # 5 lần đăng nhập sai từ 1 IP → khoá → báo (data giữ username gốc)
    take()
    x = srv.client(headers={"X-Forwarded-For": "10.66.0.7"})
    codes = [x.post("/api/auth/login", json={"username": "", "password": "bad"}).status_code for _ in range(5)]
    time.sleep(3)
    by = {q.path: json.loads(q.body) for q in take()}
    s1 = by.get("/sec", {})
    check("N-ev-sec-03", "IP locked after failed sign-ins → one security event: '{user}' = '?' in text, data username ''",
          s1.get("message") == "IP 10.66.0.7 bị khoá 15 phút sau nhiều lần đăng nhập sai (tài khoản: ?)."
          and s1.get("data") == {"ip": "10.66.0.7", "username": "", "kind": "ip_locked"}, f"{codes} {json.dumps(by, ensure_ascii=False)[:500]}")

    # ui_lang: chỉ đặt ngôn ngữ tin nhắn khi chưa có
    srv.sql("DELETE FROM settings WHERE key='notify_lang'")
    save(ui_lang="de", type="webhook", config={"url": "https://hook.test/x"})
    l1 = adm.get("/api/notify").json()["settings"]["lang"]
    save(ui_lang="fr", type="webhook", config={"url": "https://hook.test/x"})
    l2 = adm.get("/api/notify").json()["settings"]["lang"]
    check("N-lang-01", "ui_lang sets the message language only the first time", (l1, l2) == ("de", "de"), f"{l1} {l2}")

    # sự kiện mới tự bật cho kênh cũ đúng 1 lần
    srv.sql("UPDATE settings SET value=? WHERE key='notify_known_events'", (json.dumps(["update_available", "security"]),))
    srv.sql("UPDATE settings SET value=? WHERE key='notify_channels'",
            (json.dumps([{"id": "old1", "type": "webhook", "name": "o", "enabled": True, "events": ["security"], "config": {"url": "https://hook.test/o"}},
                         {"id": "bad", "type": "fax"}, "junk"]),))
    c1 = adm.get("/api/notify").json()["channels"]
    srv.sql("UPDATE settings SET value=? WHERE key='notify_channels'",
            (json.dumps([{"id": "old1", "type": "webhook", "name": "o", "enabled": True, "events": ["security"], "config": {"url": "https://hook.test/o"}}]),))
    c2 = adm.get("/api/notify").json()["channels"]
    known = srv.sql("SELECT value FROM settings WHERE key='notify_known_events'")[0][0]
    check("N-ev-02", "notify_known_events: new events appended once to old channels (bad entries dropped); later edits kept",
          [c["id"] for c in c1] == ["old1"] and c1[0]["events"] == ["security", "update_success", "update_failed", "self_update", "app_unhealthy",
                                                                     "server_offline", "disk_low", "vuln_found"]
          and c2[0]["events"] == ["security"] and json.loads(known) == EVENTS, f"{c1} {c2} {known}")

    acts = [a[0] for a in srv.sql("SELECT action FROM audit_log WHERE action LIKE 'notify%' ORDER BY id")]
    check("N-api-04", "audit: notify_channel_save / notify_channel_delete / notify_test / notify_settings",
          {"notify_channel_save", "notify_channel_delete", "notify_test", "notify_settings"} <= set(acts)
          and srv.sql("SELECT target, detail, ok FROM audit_log WHERE action='notify_test' ORDER BY id LIMIT 1")[0] == ("webhook", "HTTP 200", 1),
          str(acts[:10]))
finally:
    srv.destroy()
summary()
