"""B — sao lưu / khôi phục cấu hình AppManager `.ampbak` (bước 3.5; docs/go/TESTS.md nhóm B-cfg). Máy A (đủ cấu hình:
3 tài khoản + 2FA, Token, kênh thông báo + giờ yên lặng, máy chủ khác, SSO, tài khoản registry, quy tắc từng app, cài đặt
chung) → file → máy B mới (cùng bản AMP_IMPL). Kiểm: tóm tắt, mật khẩu ngắn, file không có bí mật đọc được, sai mật khẩu /
không phải file / phần đầu bị sửa / dữ liệu bị sửa / bản mới hơn, inspect, khôi phục một phần, khôi phục toàn bộ (đăng nhập
bằng mật khẩu + 2FA của A, chống dùng lại mã 2FA, vai trò, Token dùng được, SSO, registry → Docker, quy tắc, cài đặt,
người không có trong file bị đăng xuất), bản tự lưu (tải về, mở được, giữ 5, tên lạ bị từ chối), file không có Quản trị,
quyền (Chỉ xem / Token Toàn quyền), nhật ký."""
import base64
import hashlib
import hmac
import json
import struct
import time
from pathlib import Path

from lib import IMPL, Server, check, summary

import os  # noqa: E402
import sys  # noqa: E402
import tempfile  # noqa: E402
os.environ.setdefault("APP_DATA_DIR", tempfile.mkdtemp(prefix="amp-cfgtest-"))  # trước khi import app.core
sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from app.core import config_backup as cbk  # noqa: E402

PW_A, PW_M, PW_K, PW_B = "Boss-Passw0rd!1", "Minh-Passw0rd!1", "Khach-Passw0rd!1", "Bnew-Passw0rd!1"
BAK = "backup pass 123"
SECRETS = 6  # topic ntfy, 2FA của boss, Token máy phụ, Client Secret SSO, Token registry, GitHub Token
_ip = [0]


def totp(secret: str, step: int) -> str:
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    d = hmac.new(key, struct.pack(">Q", step), hashlib.sha1).digest()
    o = d[-1] & 15
    return str((struct.unpack(">I", d[o:o + 4])[0] & 0x7FFFFFFF) % 1000000).zfill(6)


def login(srv, name, pw, otp=None):
    _ip[0] += 1
    c = srv.client()
    c.headers["X-Forwarded-For"] = f"10.30.{_ip[0] // 250}.{_ip[0] % 250 + 1}"
    body = {"username": name, "password": pw}
    if otp:
        body["otp"] = otp
    return c, c.post("/api/auth/login", json=body)


A = Server()
B = Server()
try:
    a = A.client()
    assert a.post("/api/auth/setup", json={"username": "boss", "password": PW_A, "confirm_password": PW_A}).status_code == 200
    a.post("/api/users", json={"new": True, "username": "minh", "password": PW_M, "role": "operator"})
    a.post("/api/users", json={"new": True, "username": "khach", "password": PW_K, "role": "viewer"})
    tok = a.post("/api/tokens", json={"name": "Home Assistant", "scope": "update"}).json()["token"]
    a.post("/api/notify/channels", json={"type": "ntfy", "name": "Phone", "config": {"server": "https://ntfy.sh", "topic": "amp-cfg"},
                                         "events": ["update_failed"]})
    a.post("/api/notify/settings", json={"quiet_enabled": True, "quiet_start": "23:00", "quiet_end": "06:30"})
    A.sql("INSERT INTO settings (key, value) VALUES ('remote_servers', ?)",
          (json.dumps([{"id": "s1", "name": "NAS", "url": "http://127.0.0.1:9", "token": "amp_" + "z" * 40, "verify_tls": True}]),))
    a.post("/api/sso", json={"label": "Authentik", "issuer": "https://auth.example.com/application/o/amp", "client_id": "amp",
                             "client_secret": "sso-secret-xyz", "admin_groups": "admins", "enabled": True})
    A.sql("INSERT INTO settings (key, value) VALUES ('registry_logins', ?)",
          (json.dumps([{"registry": "registry.example.com", "username": "robot", "token": "reg-secret-1"}]),))
    a.post("/api/apps/bb-none/prefs", json={"auto_update": True, "policy": {"level": "patch", "min_age_days": 3, "days": [5, 6], "time": "02:15"}})
    st = a.get("/api/settings").json()["settings"]
    a.post("/api/settings", json={**st, "auto_update_enabled": True, "auto_update_time": "04:45", "check_interval_hours": 12,
                                  "github_token": "ghp_cfgtest123"})
    sec = a.post("/api/auth/2fa/setup").json()["secret"]
    used_code = totp(sec, int(time.time()) // 30)
    r = a.post("/api/auth/2fa/enable", json={"code": used_code})
    assert r.status_code == 200, r.text

    r = a.get("/api/config/sections")
    cur = r.json()
    c = cur.get("current", {})
    check("B-cfg-01", "sections: 8 parts in order, summary with counts (accounts 3 / admins 1, tokens, notify, servers, sso, registry, rules)",
          r.status_code == 200 and list(cur) == ["sections", "current", "safety", "sealed", "last_export"] and cur["last_export"] == 0 and cur["sealed"] is (IMPL == "go")
          and cur["sections"] == ["accounts", "sso", "tokens", "notify", "servers", "registry", "app_rules", "settings"]
          and list(c) == cur["sections"] and c["accounts"]["count"] == 3 and c["accounts"]["admins"] == 1
          and c["accounts"]["items"][1] == {"username": "minh", "role": "operator", "disabled": False, "sso": False}
          and c["tokens"] == {"count": 1, "items": ["Home Assistant (update)"]} and c["notify"] == {"count": 1, "items": ["Phone (ntfy)"]}
          and c["servers"] == {"count": 1, "items": ["NAS — http://127.0.0.1:9"]}
          and c["sso"] == {"count": 1, "enabled": True, "label": "Authentik", "issuer": "https://auth.example.com/application/o/amp"}
          and c["registry"] == {"count": 1, "items": ["registry.example.com (robot)"]} and c["app_rules"] == {"count": 1, "items": ["bb-none"]}
          and "github_token" in c["settings"]["items"] and c["settings"]["items"] == sorted(c["settings"]["items"]) and cur["safety"] == [], r.text)
    r = a.post("/api/config/export", json={"password": "1234567"})
    r2 = a.post("/api/config/export", json={})
    check("B-cfg-02", "password < 8 characters → 400; no password → 422",
          r.status_code == 400 and r.json() == {"detail": "The backup password must be at least 8 characters"} and r2.status_code == 422, r.text)

    t0 = time.time()
    r = a.post("/api/config/export", json={"password": BAK})
    dt = time.time() - t0
    ex = r.json()
    env = json.loads(ex["data"])
    check("B-cfg-03", "export: filename by date, all 8 parts, header (format / version / kdf scrypt 2^15 / AES-256-GCM), indent=1 layout",
          r.status_code == 200 and list(ex) == ["filename", "data", "sections"] and ex["filename"].startswith("appmanager-config-")
          and ex["filename"].endswith(".ampbak") and len(ex["filename"]) == len("appmanager-config-20261219-1015.ampbak")
          and ex["sections"] == cur["sections"] and env["sections"] == cur["sections"]
          and list(env) == ["format", "version", "app_version", "created", "host", "sections", "kdf", "cipher", "nonce", "data"]
          and env["kdf"]["name"] == "scrypt" and (env["kdf"]["n"], env["kdf"]["r"], env["kdf"]["p"]) == (32768, 8, 1)
          and env["cipher"] == "AES-256-GCM" and ex["data"].startswith('{\n "format": "appmanager-config",\n "version": 1,\n')
          and ex["data"].endswith("\n}\n") and len(env["created"]) == 24, ex["data"][:300])
    check("B-cfg-03b", f"export quick ({dt:.2f} s) and no secret readable in the file",
          dt < 10 and not any(x in ex["data"] for x in ("sso-secret-xyz", "reg-secret-1", "ghp_cfgtest123", "z" * 40, "argon2", sec)))
    check("B-cfg-03c", "audit config_export (detail = parts)",
          A.sql("SELECT username, detail, ok FROM audit_log WHERE action='config_export'") == [("boss", ", ".join(cur["sections"]), 1)])
    r = a.post("/api/config/export", json={"password": BAK, "sections": ["tokens", "nope", "sso", "tokens"]})
    check("B-cfg-03d", "export some parts: unknown dropped, duplicates once, order as asked",
          r.status_code == 200 and r.json()["sections"] == ["tokens", "sso"] and json.loads(r.json()["data"])["sections"] == ["tokens", "sso"], r.text)
    r = a.post("/api/config/export", json={"password": BAK, "sections": []})
    check("B-cfg-03e", "empty sections list = every part", r.json()["sections"] == cur["sections"], r.text)

    b = B.client()
    assert b.post("/api/auth/setup", json={"username": "newadmin", "password": PW_B, "confirm_password": PW_B}).status_code == 200
    data = ex["data"]
    bad_header = json.dumps({**env, "host": "evil"}, indent=1)
    raw = bytearray(base64.b64decode(env["data"]))
    raw[5] ^= 1
    bad_data = json.dumps({**env, "data": base64.b64encode(bytes(raw)).decode()}, indent=1)
    newer = json.dumps({**env, "version": 2}, indent=1)
    tests = [(data, "wrong password 1", "Wrong password, or the file was damaged / changed"),
             ("hello", BAK, "This is not an AppManager configuration backup (.ampbak)"),
             ("", BAK, "The file is empty or too large"),
             (bad_header, BAK, "Wrong password, or the file was damaged / changed"),
             (bad_data, BAK, "Wrong password, or the file was damaged / changed"),
             (newer, BAK, "This backup was made by a newer AppManager; update AppManager first"),
             (json.dumps({**env, "cipher": "x"}), BAK, "Unsupported encryption in this file"),
             (json.dumps({**env, "kdf": {**env["kdf"], "n": 2 ** 21}}), BAK, "Unsupported key settings in this file"),
             (json.dumps({**env, "nonce": "abcde"}), BAK, "The file is damaged")]
    res = [(b.post("/api/config/inspect", json={"data": d, "password": p}), m) for d, p, m in tests]
    check("B-cfg-04", "inspect refuses with the same reasons: wrong password / not a backup / empty / header changed / data changed / newer / cipher / kdf / damaged",
          all(x.status_code == 400 and x.json() == {"detail": m} for x, m in res), str([(x.status_code, x.text) for x, _ in res]))
    r = b.post("/api/config/inspect", json={"data": data, "password": BAK})
    ins = r.json()
    check("B-cfg-05", "inspect: header (app_version, created, host, sections) + summary identical to A's summary",
          r.status_code == 200 and list(ins) == ["header", "summary", "secrets"] and ins["secrets"] == SECRETS and list(ins["header"]) == ["app_version", "created", "host", "sections"]
          and ins["header"]["sections"] == cur["sections"] and ins["header"]["created"] == env["created"] and ins["summary"] == c, r.text)
    check("B-cfg-05b", "inspect changes nothing on B", B.sql("SELECT COUNT(*) FROM users") == [(1,)])

    r = b.post("/api/config/restore", json={"data": data, "password": BAK, "sections": []})
    r2 = b.post("/api/config/restore", json={"data": data, "password": BAK, "sections": ["nope"]})
    check("B-cfg-06", "restore with no part chosen → 400 (nothing saved, no safety copy)",
          r.status_code == 400 and r.json() == {"detail": "Choose at least one part to restore"} and r2.status_code == 400
          and not (Path(B.data) / "config-backups").exists(), r.text)
    check("B-cfg-06b", "failed restore audited (ok 0)",
          B.sql("SELECT detail, ok FROM audit_log WHERE action='config_restore'")[-1:] == [("Choose at least one part to restore", 0)])
    r = b.post("/api/config/restore", json={"data": data, "password": BAK, "sections": ["notify"]})
    part = r.json()
    q = b.get("/api/notify/channels").json() if b.get("/api/notify/channels").status_code == 200 else {}
    check("B-cfg-07", "partial restore (notify): channel + quiet hours restored, accounts untouched, still signed in",
          r.status_code == 200 and list(part) == ["restored", "safety_backup", "signed_out"] and part["restored"] == {"notify": 5}
          and part["signed_out"] is False and part["safety_backup"].startswith("before-restore-") and part["safety_backup"].endswith(".ampbak")
          and B.sql("SELECT value FROM settings WHERE key='notify_quiet_start'") == [("23:00",)]
          and [x["name"] for x in json.loads(B.sql("SELECT value FROM settings WHERE key='notify_channels'")[0][0])] == ["Phone"]
          and [u for (u,) in B.sql("SELECT username FROM users")] == ["newadmin"], r.text + str(q)[:100])

    r = b.post("/api/config/restore", json={"data": data, "password": BAK, "sections": cur["sections"]})
    full = r.json()
    check("B-cfg-08", "full restore: every part with counts; newadmin (not in the file) signed out",
          r.status_code == 200 and full["restored"] == {"accounts": 3, "sso": 1, "tokens": 1, "notify": 5, "servers": 1, "registry": 1,
                                                        "app_rules": 1, "settings": c["settings"]["count"]} and full["signed_out"] is True
          and b.get("/api/auth/me").status_code == 401, r.text)
    cb, lr = login(B, "boss", PW_A)
    check("B-cfg-09", "boss signs in on B with A's password and is asked for the 2FA code", lr.json() == {"ok": False, "otp_required": True}, lr.text)
    cb, lr = login(B, "boss", PW_A, used_code)
    check("B-cfg-09b", "the 2FA code already used on A is refused on B (replay step travels with the file)", lr.status_code == 401, lr.text)
    step = int(time.time()) // 30
    code = totp(sec, step + 1) if totp(sec, step) == used_code else totp(sec, step)
    if code == used_code:
        time.sleep(31)
        code = totp(sec, int(time.time()) // 30)
    cb, lr = login(B, "boss", PW_A, code)
    check("B-cfg-09c", "2FA code from the same authenticator works on B", lr.status_code == 200 and cb.get("/api/auth/me").json()["role"] == "admin", lr.text)
    users = {u: r for u, r in B.sql("SELECT username, role FROM users")}
    check("B-cfg-10", "accounts + roles restored; minh / khach sign in with A's passwords",
          users == {"boss": "admin", "minh": "operator", "khach": "viewer"} and login(B, "minh", PW_M)[1].status_code == 200
          and login(B, "khach", PW_K)[1].status_code == 200, str(users))
    tr = B.client(headers={"Authorization": f"Bearer {tok}"}).get("/api/settings")
    check("B-cfg-11", "API Token from A works on B", tr.status_code == 200, tr.text[:200])
    so = cb.get("/api/sso").json()["config"]
    check("B-cfg-12", "SSO restored (enabled, issuer, groups; secret kept but not shown)",
          so["enabled"] is True and so["issuer"] == "https://auth.example.com/application/o/amp" and so["admin_groups"] == "admins"
          and so["has_secret"] is True and "client_secret" not in so, str(so))
    rules = B.sql("SELECT container_name, auto_update, policy FROM app_prefs")
    check("B-cfg-13", "per-app rule restored", len(rules) == 1 and rules[0][0] == "bb-none" and rules[0][1] == 1
          and json.loads(rules[0][2])["min_age_days"] == 3, str(rules))
    st2 = cb.get("/api/settings").json()["settings"]
    check("B-cfg-14", "general settings restored (auto-update 04:45, every 12 h, GitHub token set)",
          st2["auto_update_enabled"] in (True, "true") and st2["auto_update_time"] == "04:45" and int(st2["check_interval_hours"]) == 12,
          str(st2)[:300])
    dcfg = Path(B.data) / "docker-config" / "config.json"
    dj = json.loads(dcfg.read_text()) if dcfg.exists() else {}
    check("B-cfg-15", "registry account handed to Docker (docker-config/config.json)",
          dj.get("auths", {}).get("registry.example.com", {}).get("auth") == base64.b64encode(b"robot:reg-secret-1").decode(), str(dj)[:200])
    check("B-cfg-16", "remote server restored with its Token",
          json.loads(B.sql("SELECT value FROM settings WHERE key='remote_servers'")[0][0])[0]["token"] == "amp_" + "z" * 40)
    au = B.sql("SELECT username, detail, ok FROM audit_log WHERE action='config_restore' ORDER BY id")
    check("B-cfg-17", "restore audited with counts per part",
          au[-1] == ("newadmin", "accounts: 3, sso: 1, tokens: 1, notify: 5, servers: 1, registry: 1, app_rules: 1, settings: "
                     + str(c["settings"]["count"]), 1) and au[-2] == ("newadmin", "notify: 5", 1), str(au))

    # bản tự lưu
    r = cb.get("/api/config/sections")
    saf = r.json()["safety"]
    check("B-cfg-18", "two automatic copies (newest first): name, size, created",
          len(saf) == 2 and [list(x) for x in saf] == [["name", "size", "created"]] * 2 and saf[0]["name"] == full["safety_backup"]
          and saf[1]["name"] == part["safety_backup"] and saf[0]["created"] >= saf[1]["created"], str(saf))
    r = cb.get(f"/api/config/safety/{saf[1]['name']}")
    check("B-cfg-18b", "download the copy: octet-stream + attachment name; it opens with the backup password and holds B's old accounts",
          r.status_code == 200 and r.headers["content-type"] == "application/octet-stream"
          and r.headers["content-disposition"] == f'attachment; filename="{saf[1]["name"]}"'
          and cb.post("/api/config/inspect", json={"data": r.text, "password": BAK}).json()["summary"]["accounts"]["items"][0]["username"] == "newadmin",
          f"{r.status_code} {r.headers}")
    bad = [cb.get(f"/api/config/safety/{n}") for n in ("x.ampbak", "before-restore-x.txt", "before-restore-nope.ampbak", "before-restore-..%2Fx.ampbak")]
    check("B-cfg-18c", "copy name tricks / missing → 404 with reason",
          [x.status_code for x in bad] == [404] * 4 and bad[0].json() == {"detail": "Invalid file name"}
          and bad[2].json() == {"detail": "File not found"}, str([(x.status_code, x.text) for x in bad]))
    perm = (Path(B.data) / "config-backups" / saf[0]["name"]).stat().st_mode & 0o777
    check("B-cfg-18d", "copies are stored with mode 600", perm == 0o600, oct(perm))
    undo = cb.post("/api/config/restore", json={"data": r.text, "password": BAK, "sections": ["accounts"]})
    lr3 = login(B, "newadmin", PW_B)[1]
    check("B-cfg-19", "undo: restoring the first copy brings back B's own admin (boss signed out)",
          undo.status_code == 200 and undo.json()["signed_out"] is True and lr3.status_code == 200, undo.text)
    b3, _ = login(B, "newadmin", PW_B)
    for _ in range(4):
        b3.post("/api/config/restore", json={"data": data, "password": BAK, "sections": ["notify"]})
    check("B-cfg-19b", "only the 5 newest copies are kept", len(b3.get("/api/config/sections").json()["safety"]) == 5)

    # file không có Quản trị đang hoạt động / tên trùng (dựng bằng config_backup.encrypt của bản Python — định dạng chung)
    acc = [{"username": "solo", "password_hash": "x", "role": "admin", "disabled": 1}, {"username": "op", "password_hash": "x", "role": "operator"}]
    f1 = cbk.encrypt({"accounts": acc}, BAK, "0.0.0")
    f2 = cbk.encrypt({"accounts": [{"username": "Ann", "role": "admin"}, {"username": "ann", "role": "viewer"}]}, BAK, "0.0.0")
    f3 = cbk.encrypt({"accounts": []}, BAK, "0.0.0")
    f4 = cbk.encrypt({"accounts": [{"username": "", "role": "admin"}]}, BAK, "0.0.0")
    res = [b3.post("/api/config/restore", json={"data": f, "password": BAK, "sections": ["accounts"]}) for f in (f1, f2, f3, f4)]
    check("B-cfg-20", "file with no active admin / duplicate (case-insensitive) or empty names / no accounts → 400, accounts kept",
          [(x.status_code, x.json()) for x in res] == [
              (400, {"detail": "The backup has no active administrator; accounts not restored"}),
              (400, {"detail": "The backup has duplicate or empty user names"}),
              (400, {"detail": "The backup has no accounts"}),
              (400, {"detail": "The backup has duplicate or empty user names"})] and b3.get("/api/auth/me").status_code == 200,
          str([x.text for x in res]))
    f5 = cbk.encrypt({"settings": {"check_interval_hours": "3", "session_secret": "hacked", "notify_lang": "de"},
                      "app_rules": [{"container_name": "x1", "auto_update": True, "bogus": 1}, {"auto_update": 1}]}, BAK, "0.0.0")
    sess = B.sql("SELECT value FROM settings WHERE key='session_secret'")
    r = b3.post("/api/config/restore", json={"data": f5, "password": BAK, "sections": ["settings", "app_rules"]})
    check("B-cfg-21", "only known setting keys are written (session_secret ignored); rules: unknown columns dropped, rows without name skipped, bool → 1",
          r.status_code == 200 and r.json()["restored"] == {"app_rules": 2, "settings": 1}
          and B.sql("SELECT value FROM settings WHERE key='session_secret'") == sess
          and B.sql("SELECT value FROM settings WHERE key='check_interval_hours'") == [("3",)]
          and B.sql("SELECT container_name, auto_update FROM app_prefs") == [("x1", 1)], r.text)

    # quyền
    B.sql("INSERT INTO users (username, password_hash, role) SELECT 'viewer1', password_hash, 'viewer' FROM users WHERE username='newadmin'")
    v, _ = login(B, "viewer1", PW_B)
    full_tok = b3.post("/api/tokens", json={"name": "full", "scope": "full"}).json()["token"]
    t = B.client(headers={"Authorization": f"Bearer {full_tok}"})
    codes = [v.get("/api/config/sections").status_code, v.post("/api/config/export", json={"password": BAK}).status_code,
             v.post("/api/config/restore", json={"data": data, "password": BAK, "sections": ["notify"]}).status_code,
             t.get("/api/config/sections").status_code, t.post("/api/config/export", json={"password": BAK}).status_code,
             t.post("/api/config/inspect", json={"data": data, "password": BAK}).status_code,
             B.client().get("/api/config/sections").status_code]
    check("B-cfg-22", "viewer and even a Full API Token cannot read / export / restore the configuration; anonymous 401",
          codes == [403] * 6 + [401], str(codes))
finally:
    A.destroy()
    B.destroy()
summary()
