"""M — nhiều máy chủ + jobs (bước 3.6; docs/go/TESTS.md nhóm M-srv). Máy chính (bản AMP_IMPL) gọi một "AppManager máy phụ
giả" chạy trong tiến trình test (ghi lại mọi request: method, đường dẫn, header, thân) để kiểm từng trường hợp:
thêm / sửa / xoá / thử (kiểm tra dữ liệu, Token không bao giờ trả về, gợi ý Token), trạng thái (phiên bản quá cũ),
proxy apps (bớt trường, icon tuyệt đối), check, update-all, update 1 app (tag, tên có ký tự đặc biệt), job (mã sai),
start / stop / restart, log (lọc, giới hạn, tải luồng), sao lưu (lọc theo app) + khôi phục (nhật ký ok / lỗi),
lỗi máy phụ → mã + câu dễ hiểu (401 → 424, chuyển hướng, 403, 404, 409, 500, không phải JSON, không kết nối được,
chứng chỉ tự ký, 429 → tạm dừng nguồn), giới hạn 20 máy, quyền (Token / Chỉ xem), /api/jobs."""
import json
import os
import socket
import ssl
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from fakenet import _certs
from lib import IMPL, Server, check, summary

PW = "Admin-Passw0rd!1"
TOK = "amp_" + "k" * 40


class Fake:
    """AppManager máy phụ giả. routes[(method, path)] = (status, headers, body bytes | dict | list)."""

    def __init__(self, tls=None, host="127.0.0.1"):
        self.log, self.routes = [], {}
        fake = self

        class H(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *a):
                pass

            def _do(self):
                n = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(n) if n else b""
                path = self.path.split("?", 1)[0]
                fake.log.append({"method": self.command, "path": path, "target": self.path, "headers": dict(self.headers),
                                 "body": body})
                st, hdr, out = fake.route(self.command, path)
                if isinstance(out, (dict, list)):
                    out = json.dumps(out).encode()
                self.send_response(st)
                for k, v in hdr.items():
                    self.send_header(k, v)
                if "Content-Type" not in hdr:
                    self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(out)))
                self.end_headers()
                self.wfile.write(out)

            do_GET = do_POST = _do

        self.srv = ThreadingHTTPServer((host, 0), H)
        if tls:
            ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            ctx.load_cert_chain(tls[1], tls[2])
            self.srv.socket = ctx.wrap_socket(self.srv.socket, server_side=True)
        threading.Thread(target=self.srv.serve_forever, daemon=True).start()
        scheme = "https" if tls else "http"
        self.url = f"{scheme}://{host}:{self.srv.server_address[1]}"

    def route(self, method, path):
        if (method, path) in self.routes:
            return self.routes[(method, path)]
        if path == "/api/jobs":
            return 200, {}, {"jobs": []}
        if path == "/api/health":
            return 200, {}, {"status": "ok", "version": "0.32.0", "apps": {"total": 2, "running": 2}, "updates": ["web"],
                             "last_checked": "2026-12-18 10:00", "token_scope": "update"}
        return 404, {}, {"detail": "Not Found"}

    def last(self, path=None):
        items = [x for x in self.log if path is None or x["path"] == path]
        return items[-1] if items else {}


def audit_last(action):
    rows = M.sql("SELECT username, target, detail, ok FROM audit_log WHERE action=? ORDER BY id DESC LIMIT 1", (action,))
    return rows[0] if rows else None


def err(r):
    try:
        return r.json().get("detail")
    except Exception:
        return r.text


def fresh(cl):
    """Client mới cùng phiên: bản Python lỗi 500 (FIX-17) làm uvicorn đóng kết nối đang dùng lại."""
    n = M.client()
    n.cookies = cl.cookies
    return n


def closed_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


F = Fake()
M = Server()
try:
    c = M.client()
    assert c.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200

    # ---- danh sách rỗng, quyền
    r = c.get("/api/servers")
    check("M-srv-01", "GET /api/servers empty → {servers: []}", r.status_code == 200 and r.json() == {"servers": []}, r.text)
    anon = M.client()
    tok = c.post("/api/tokens", json={"name": "full", "scope": "full"}).json()["token"]
    bt = M.client(headers={"Authorization": f"Bearer {tok}"})
    check("M-srv-02", "no session → 401; API Token (even full) → 403 on /api/servers*",
          anon.get("/api/servers").status_code == 401 and bt.get("/api/servers").status_code == 403
          and bt.post("/api/servers", json={}).status_code == 403, bt.get("/api/servers").text)

    # ---- kiểm tra dữ liệu nhập
    def save(**kw):
        return c.post("/api/servers", json=kw)
    cases = [({"name": "", "url": F.url, "token": TOK}, "Name must be 1-40 characters"),
             ({"name": "x" * 41, "url": F.url, "token": TOK}, "Name must be 1-40 characters"),
             ({"name": "B", "url": "", "token": TOK}, "Enter the address of the other AppManager, e.g. http://192.168.1.20:8098"),
             ({"name": "B", "url": "ftp://h", "token": TOK}, "Enter the address of the other AppManager, e.g. http://192.168.1.20:8098"),
             ({"name": "B", "url": "http://u:p@h", "token": TOK}, "The address must not contain a user name, password, ? or #"),
             ({"name": "B", "url": "http://h/?a=1", "token": TOK}, "The address must not contain a user name, password, ? or #"),
             ({"name": "B", "url": F.url, "token": "abc"},
              "Paste an API Token created on the other AppManager (Settings → API Token), it starts with amp_"),
             ({"name": "B", "url": F.url, "token": "amp_" + "x" * 97},
              "Paste an API Token created on the other AppManager (Settings → API Token), it starts with amp_"),
             ({"id": "nope", "name": "B", "url": F.url, "token": TOK}, "Server not found")]
    bad = [(kw, err(save(**kw))) for kw, want in cases]
    check("M-srv-03", "save validation → 400 with exact message (name, URL, user/password/query, Token, unknown id)",
          all(got == want for (_, got), (_, want) in zip(bad, cases)), str([b for b, cs in zip(bad, cases) if b[1] != cs[1]]))
    r = save(name=5, url=F.url, token=TOK)
    check("M-srv-04", "save name not a string → 422", r.status_code == 422, r.text)
    check("M-srv-04b", "nothing was called on the other server by validation errors", F.log == [], str(F.log[:1]))

    # ---- thêm
    r = save(name="  Máy   B ", url=F.url + "/", token=f"  {TOK}  ", verify_tls=True)
    j = r.json()
    sv = j.get("server", {})
    sid = sv.get("id", "")
    check("M-srv-05", "add → server (id 8 hex, name collapsed, URL without /, token_hint, https false) + status probed",
          r.status_code == 200 and list(j) == ["server", "status"]
          and list(sv) == ["id", "name", "url", "verify_tls", "has_token", "token_hint", "created", "https", "status"]
          and len(sid) == 8 and sv["name"] == "Máy B" and sv["url"] == F.url and sv["has_token"] is True
          and sv["token_hint"] == TOK[:8] + "…" + TOK[-4:] and sv["https"] is False and isinstance(sv["created"], float)
          and sv["status"] == j["status"], r.text)
    st = j.get("status", {})
    check("M-srv-06", "status: ok, checked, version, apps, updates, last_checked, scope, latency_ms (in order)",
          list(st) == ["ok", "checked", "version", "apps", "updates", "last_checked", "scope", "latency_ms"]
          and st["ok"] is True and st["version"] == "0.32.0" and st["apps"] == {"total": 2, "running": 2}
          and st["updates"] == ["web"] and st["scope"] == "update" and isinstance(st["checked"], int), str(st))
    calls = [(x["method"], x["path"]) for x in F.log]
    h = F.last("/api/health").get("headers", {})
    check("M-srv-07", "probe = GET /api/jobs then /api/health with Bearer Token, Accept json, User-Agent multi-server",
          calls == [("GET", "/api/jobs"), ("GET", "/api/health")] and h.get("Authorization") == f"Bearer {TOK}"
          and h.get("Accept") == "application/json" and h.get("User-Agent") == "AppManager-Pro (multi-server)", f"{calls} {h}")
    check("M-srv-08", "audit server_add (target name, detail URL)", audit_last("server_add") == ("admin", "Máy B", F.url, 1),
          str(audit_last("server_add")))
    r = c.get("/api/servers")
    check("M-srv-09", "list: Token never returned (only hint), status kept in memory",
          r.status_code == 200 and TOK not in r.text and r.json()["servers"][0]["status"]["ok"] is True, r.text)
    stored = json.loads(M.sql("SELECT value FROM settings WHERE key='remote_servers'")[0][0])
    check("M-srv-10", "setting remote_servers: id, name, url, token, verify_tls, created",
          list(stored[0]) == ["id", "name", "url", "token", "verify_tls", "created"] and stored[0]["token"] == TOK, str(stored))

    # ---- trùng tên / địa chỉ, sửa giữ Token
    F2 = Fake()
    check("M-srv-11", "duplicate name (case-insensitive) / address → 400",
          err(save(name="máy b", url=F2.url, token=TOK)) == "A server with this name already exists"
          and err(save(name="C", url=F.url, token=TOK)) == "This address is already added", "")
    r = save(id=sid, name="Máy B2", url=F.url, token="", verify_tls=False)
    stored = json.loads(M.sql("SELECT value FROM settings WHERE key='remote_servers'")[0][0])
    check("M-srv-12", "edit with empty Token keeps the Token, keeps id + created; audit server_edit",
          r.status_code == 200 and stored[0]["token"] == TOK and stored[0]["id"] == sid and stored[0]["verify_tls"] is False
          and stored[0]["created"] == sv["created"] and audit_last("server_edit") == ("admin", "Máy B2", F.url, 1), r.text)

    # ---- thử kết nối
    n0 = len(F2.log)
    r = c.post("/api/servers/test", json={"name": "T", "url": F2.url, "token": TOK})
    check("M-srv-13", "test new server → status (not saved)", r.status_code == 200 and r.json()["ok"] is True
          and len(F2.log) == n0 + 2 and len(c.get("/api/servers").json()["servers"]) == 1, r.text)
    r = c.post("/api/servers/test", json={"id": "nope", "name": "T", "url": F2.url, "token": TOK})
    r2 = c.post("/api/servers/test", json={"id": sid, "name": "T", "url": F2.url, "token": ""})
    check("M-srv-14", "test unknown id → 404; test with id + empty Token uses saved Token",
          r.status_code == 404 and err(r) == "Server not found" and r2.json().get("ok") is True
          and F2.last("/api/jobs")["headers"].get("Authorization") == f"Bearer {TOK}", r.text + r2.text)
    F.routes[("GET", "/api/health")] = (200, {}, {"version": "0.16.2"})
    r = c.post("/api/servers/test", json={"name": "T", "url": F.url, "token": TOK})
    st = r.json()
    check("M-srv-15", "other AppManager too old → ok false + error",
          st.get("ok") is False and st.get("error") == "AppManager 0.16.2 on that server is too old; update it to 0.17.0 or newer"
          and list(st)[-1] == "error", r.text)
    F.routes[("GET", "/api/health")] = (200, {}, {"status": "ok"})
    st = c.post("/api/servers/test", json={"name": "T", "url": F.url, "token": TOK}).json()
    check("M-srv-15b", "no version → '?' in the message, version ''", st.get("version") == "" and "AppManager ? on" in st.get("error", ""), str(st))
    del F.routes[("GET", "/api/health")]
    r = c.get("/api/servers/status")
    check("M-srv-16", "GET /api/servers/status → probes every server", r.status_code == 200
          and r.json()["servers"][0]["status"]["ok"] is True, r.text)

    # ---- proxy apps
    F.routes[("GET", "/api/apps")] = (200, {}, {"apps": [
        {"name": "web", "title": "Web", "icon": "/static/icons/web.png", "status": "running", "version": "1.0", "has_update": True,
         "secret_env": "x", "compose_path": "/DATA/x"},
        {"name": "db", "icon": "https://cdn/x.png"}], "summary": {"total": 2}, "last_checked": "now", "checking_updates": 1})
    r = c.get(f"/api/servers/{sid}/apps")
    j = r.json()
    a0 = j.get("apps", [{}])[0]
    check("M-srv-17", "apps proxy: server, apps (16 fields, internal fields dropped, icon made absolute), summary, last_checked, checking",
          r.status_code == 200 and list(j) == ["server", "apps", "summary", "last_checked", "checking"]
          and list(a0) == ["name", "title", "icon", "status", "version", "remote_version", "has_update", "can_update", "is_self",
                           "manage", "source", "image", "image_tag", "uptime", "auto_update", "is_skipped"]
          and a0["icon"] == F.url + "/static/icons/web.png" and a0["remote_version"] is None and "secret_env" not in r.text
          and j["apps"][1]["icon"] == "https://cdn/x.png" and j["checking"] is True and j["summary"] == {"total": 2}, r.text)
    F.routes[("GET", "/api/apps")] = (200, {}, {})
    r = c.get(f"/api/servers/{sid}/apps")
    check("M-srv-18", "apps proxy with empty answer → defaults", r.json() == {"server": r.json()["server"], "apps": [], "summary": {},
                                                                              "last_checked": "", "checking": False}, r.text)
    F.routes[("GET", "/api/apps")] = (200, {}, [1, 2])
    r = fresh(c).get(f"/api/servers/{sid}/apps")
    check("M-srv-18b", "apps proxy: answer not an object → 502 friendly error (FIX-17)", r.status_code == 502
          and err(r) == f"{F.url} did not answer like AppManager (is it the right address and port?)", r.text, py_bug="FIX-17")
    check("M-srv-19", "unknown server id → 404 Server not found", c.get("/api/servers/zzz/apps").status_code == 404, "")

    # ---- check / update-all / update / jobs / start-stop
    F.routes[("POST", "/api/updates/check")] = (200, {}, {"checked": 3})
    r = c.post(f"/api/servers/{sid}/check")
    check("M-srv-20", "check → POST /api/updates/check {} → {ok: true}; audit remote_check",
          r.json() == {"ok": True} and F.last()["path"] == "/api/updates/check" and json.loads(F.last()["body"]) == {}
          and F.last()["headers"].get("Content-Type") == "application/json"
          and audit_last("remote_check") == ("admin", "Máy B2", "", 1), r.text)
    F.routes[("POST", "/api/update-all")] = (202, {}, {"id": "abc123", "kind": "update_all", "url": "/api/jobs/abc123"})
    r = c.post(f"/api/servers/{sid}/update-all")
    check("M-srv-21", "update-all → remote answer as-is (key order kept); audit remote_update_all",
          r.status_code == 200 and list(r.json()) == ["id", "kind", "url"] and audit_last("remote_update_all")[1] == "Máy B2", r.text)
    F.routes[("POST", "/api/apps/my%20app/update")] = (202, {}, {"id": "a1b2c3"})
    r = c.post(f"/api/servers/{sid}/apps/my%20app/update", json={"tag": "1.2"})
    r2 = c.post(f"/api/servers/{sid}/apps/my%20app/update")
    check("M-srv-22", "update 1 app: name quoted, body {tag}, no body → tag ''; audit remote_update (name/app, tag)",
          r.json() == {"id": "a1b2c3"} and r2.status_code == 200 and F.last()["target"] == "/api/apps/my%20app/update"
          and json.loads(F.last()["body"]) == {"tag": ""} and audit_last("remote_update") == ("admin", "Máy B2/my app", "", 1), r.text + r2.text)
    r = c.post(f"/api/servers/{sid}/apps/web/update", json={"tag": 5})
    check("M-srv-22b", "update tag not a string → 422", r.status_code == 422, r.text)
    r = c.get(f"/api/servers/{sid}/jobs/XYZ")
    F.routes[("GET", "/api/jobs/abc123")] = (200, {}, {"id": "abc123", "status": "running", "progress": {"stage": "pull", "percent": 31}})
    r2 = c.get(f"/api/servers/{sid}/jobs/abc123")
    r3 = c.get(f"/api/servers/{sid}/jobs/abcdef")
    check("M-srv-23", "job: bad id → 400; ok → remote answer; remote 404 → 404 'does not know this request'",
          r.status_code == 400 and err(r) == "Invalid job id" and r2.json()["progress"]["percent"] == 31
          and r3.status_code == 404
          and err(r3) == "Máy B2 does not know this request (AppManager too old? Update it to the same version): Not Found",
          r.text + r2.text + r3.text)
    F.routes[("POST", "/api/apps/web/restart")] = (200, {}, {"ok": True, "message": "Restarted"})
    r = c.post(f"/api/servers/{sid}/apps/web/restart")
    r2 = c.post(f"/api/servers/{sid}/apps/web/kill")
    r3 = c.post("/api/servers/zzz/apps/web/kill")
    check("M-srv-24", "restart → remote answer + audit remote_restart; other action → 400 (before server lookup)",
          r.json() == {"ok": True, "message": "Restarted"} and audit_last("remote_restart") == ("admin", "Máy B2/web", "", 1)
          and r2.status_code == 400 and err(r2) == "Invalid action" and r3.status_code == 400, r.text + r2.text)

    # ---- log
    F.routes[("GET", "/api/apps/web/logs")] = (200, {}, {"lines": ["a"], "total": 1})
    r = c.get(f"/api/servers/{sid}/apps/web/logs", params={"range": "6h", "q": "err -x é", "level": "error", "limit": 99999})
    check("M-srv-25", "logs: query forwarded (range, q, level, limit clamped to 5000)",
          r.json() == {"lines": ["a"], "total": 1}
          and F.last()["target"] == "/api/apps/web/logs?range=6h&q=err+-x+%C3%A9&level=error&limit=5000", F.last().get("target", ""))
    c.get(f"/api/servers/{sid}/apps/web/logs", params={"limit": -3, "q": "y" * 300})
    t1 = F.last()["target"]
    c.get(f"/api/servers/{sid}/apps/web/logs", params={"limit": 0})
    check("M-srv-26", "logs defaults: range 1h, limit min 50, q cut to 200, limit 0 → no limit",
          t1 == "/api/apps/web/logs?range=1h&q=" + "y" * 200 + "&level=&limit=50"
          and F.last()["target"] == "/api/apps/web/logs?range=1h&q=&level=", t1)
    r = c.get(f"/api/servers/{sid}/apps/web/logs", params={"range": "2d"})
    r2 = c.get(f"/api/servers/{sid}/apps/web/logs", params={"level": "info"})
    r3 = c.get(f"/api/servers/{sid}/apps/web/logs", params={"limit": "abc"})
    check("M-srv-27", "logs: bad range / level → 400 Invalid log filter; limit not int → 422",
          r.status_code == 400 and err(r) == "Invalid log filter" and r2.status_code == 400 and r3.status_code == 422, r.text + r3.text)
    big = ("line é\n" * 50000).encode()
    F.routes[("GET", "/api/apps/web/logs/download")] = (200, {"Content-Type": "text/plain",
                                                              "Content-Disposition": 'attachment; filename="web-x.txt"'}, big)
    r = c.get(f"/api/servers/{sid}/apps/web/logs/download", params={"range": "7d"})
    check("M-srv-28", "logs download: bytes streamed as-is, Content-Disposition from the other server, audit remote_logs_download",
          r.status_code == 200 and r.content == big and r.headers.get("content-disposition") == 'attachment; filename="web-x.txt"'
          and r.headers.get("content-type") == "text/plain; charset=utf-8"
          and F.last()["target"] == "/api/apps/web/logs/download?range=7d&q=&level="
          and audit_last("remote_logs_download") == ("admin", "Máy B2/web", "7d", 1), r.headers.get("content-disposition", ""))
    F.routes[("GET", "/api/apps/web/logs/download")] = (200, {"Content-Type": "text/plain"}, b"x")
    r = c.get(f"/api/servers/{sid}/apps/web/logs/download")
    check("M-srv-28b", "logs download default range 24h + default file name <app>-logs.txt",
          r.headers.get("content-disposition") == 'attachment; filename="web-logs.txt"'
          and F.last()["target"].endswith("range=24h&q=&level="), r.headers.get("content-disposition", ""))
    F.routes[("GET", "/api/apps/web/logs/download")] = (403, {}, {"detail": "Token scope does not allow this"})
    r = c.get(f"/api/servers/{sid}/apps/web/logs/download")
    check("M-srv-29", "logs download: remote 403 → 403 'Not allowed by the API Token on …'",
          r.status_code == 403 and err(r) == "Not allowed by the API Token on Máy B2: Token scope does not allow this", r.text)

    # ---- sao lưu
    F.routes[("GET", "/api/backups")] = (200, {}, {"items": [{"app": "web", "file": "a.tar.gz"}, {"app": "db", "file": "b.tar.gz"}]})
    r = c.get(f"/api/servers/{sid}/backups")
    r2 = c.get(f"/api/servers/{sid}/backups", params={"app_name": "db"})
    check("M-srv-30", "backups: all items; app_name filters", len(r.json()["items"]) == 2
          and r2.json() == {"items": [{"app": "db", "file": "b.tar.gz"}]}, r.text + r2.text)
    F.routes[("POST", "/api/backups/restore")] = (200, {}, {"ok": False, "message": "partly"})
    r = c.post(f"/api/servers/{sid}/backups/restore", json={"app": "web", "file": "a.tar.gz"})
    check("M-srv-31", "restore: body {app, file}, answer as-is, audit ok = answer.ok",
          r.json() == {"ok": False, "message": "partly"} and json.loads(F.last()["body"]) == {"app": "web", "file": "a.tar.gz"}
          and audit_last("remote_backup_restore") == ("admin", "Máy B2/web", "a.tar.gz", 0), r.text)
    F.routes[("POST", "/api/backups/restore")] = (409, {}, {"detail": "Busy"})
    r = c.post(f"/api/servers/{sid}/backups/restore", json={"app": "web", "file": "a.tar.gz"})
    r2 = c.post(f"/api/servers/{sid}/backups/restore", json={"app": "web"})
    check("M-srv-32", "restore remote 409 → 409 '<name>: Busy' + audit failure; missing file → 422",
          r.status_code == 409 and err(r) == "Máy B2: Busy" and audit_last("remote_backup_restore")[3] == 0
          and r2.status_code == 422, r.text)

    # ---- lỗi máy phụ
    def call_err(st, hdr, body):
        F.routes[("POST", "/api/updates/check")] = (st, hdr, body)
        r = c.post(f"/api/servers/{sid}/check")
        return r.status_code, err(r)
    res = [call_err(401, {}, {"detail": "Invalid token"}),
           call_err(302, {"Location": "https://nas/amp/"}, b""),
           call_err(403, {}, b""),
           call_err(422, {}, {"detail": [{"loc": ["body"], "msg": "x"}]}),
           call_err(500, {"Content-Type": "text/html"}, b"<h1>Oops</h1>"),
           call_err(500, {}, b""),
           call_err(400, {}, {"error": "bad thing"}),
           call_err(200, {"Content-Type": "text/html"}, b"<html>router login</html>")]
    want = [(424, "The API Token was refused (wrong, deleted or expired). Create a new one on that server."),
            (502, f"{F.url} redirects to https://nas/amp/; enter that address instead"),
            (403, "Not allowed by the API Token on Máy B2: permission"),
            (502, "Máy B2: [{'loc': ['body'], 'msg': 'x'}]"),
            (502, "Máy B2: <h1>Oops</h1>"),
            (502, "Máy B2: HTTP 500"),
            (400, "Máy B2: bad thing"),
            (502, f"{F.url} did not answer like AppManager (is it the right address and port?)")]
    check("M-srv-33", "remote errors → status + message (401→424, redirect, 403, 422 list detail repr, HTML 500, empty 500, 400, non-JSON 200)",
          res == want, str([(a, b) for a, b in zip(res, want) if a != b]))
    dead = f"http://127.0.0.1:{closed_port()}"
    M.sql("UPDATE settings SET value=? WHERE key='remote_servers'",
          (json.dumps(json.loads(M.sql("SELECT value FROM settings WHERE key='remote_servers'")[0][0])
                      + [{"id": "dead0001", "name": "Dead", "url": dead, "token": TOK, "verify_tls": True, "created": 1.5}]),))
    r = c.post("/api/servers/dead0001/check")
    st = c.post("/api/servers/test", json={"name": "T", "url": dead, "token": TOK}).json()
    msg = f"Cannot connect to {dead}: check the address, port, firewall / VPN and that AppManager is running there."
    check("M-srv-34", "nothing listening → 504 'Cannot connect …' (also in test status)",
          r.status_code == 504 and err(r) == msg and st == {"ok": False, "checked": st.get("checked"), "error": msg}, r.text + str(st))

    # ---- HTTPS chứng chỉ tự ký
    d = tempfile.mkdtemp(prefix="amp-srv-tls-")
    TLS = Fake(tls=_certs(d))
    r = c.post("/api/servers/test", json={"name": "T", "url": TLS.url, "token": TOK})
    r2 = c.post("/api/servers/test", json={"name": "T", "url": TLS.url, "token": TOK, "verify_tls": False})
    check("M-srv-35", "HTTPS self-signed → certificate message; verify_tls false → ok",
          r.json().get("error") == f"HTTPS certificate of {TLS.url} is not trusted (self-signed?). Use a trusted certificate or "
                                   "turn off certificate checking for this server." and r2.json().get("ok") is True, r.text + r2.text)
    r = c.post("/api/servers/test", json={"name": "T", "url": F.url.replace("http://", "https://"), "token": TOK})
    check("M-srv-35b", "https:// to a plain HTTP server → certificate / TLS message",
          (r.json().get("error") or "").startswith("HTTPS certificate of"), r.text)

    # ---- giới hạn 20 máy
    items = json.loads(M.sql("SELECT value FROM settings WHERE key='remote_servers'")[0][0])
    items += [{"id": f"f{i:07d}", "name": f"S{i}", "url": f"http://10.9.9.{i}:1", "token": TOK, "verify_tls": True, "created": 1}
              for i in range(20 - len(items))]
    M.sql("UPDATE settings SET value=? WHERE key='remote_servers'", (json.dumps(items),))
    check("M-srv-36", "21st server → 400 At most 20 servers", err(save(name="New", url="http://10.8.8.8", token=TOK)) == "At most 20 servers", "")

    # ---- xoá
    r = c.post("/api/servers/delete", json={"id": "dead0001"})
    r2 = c.post("/api/servers/delete", json={"id": "dead0001"})
    r3 = c.post("/api/servers/delete", json={})
    check("M-srv-37", "delete → ok + audit server_delete; again → 404; no id → 422",
          r.json() == {"ok": True} and r2.status_code == 404 and err(r2) == "Server not found" and r3.status_code == 422
          and audit_last("server_delete") == ("admin", "Dead", dead, 1), r.text + r2.text)

    # ---- sai kiểu dữ liệu đã lưu (FIX-17)
    M.sql("UPDATE settings SET value=? WHERE key='remote_servers'", ('[{"id": "x1"}, 5, ' + json.dumps(items[0]) + "]",))
    r = fresh(c).get("/api/servers")
    check("M-srv-38", "remote_servers with broken items → list skips them (FIX-17)",
          r.status_code == 200 and [x["id"] for x in r.json()["servers"]] == [sid], r.text, py_bug="FIX-17")

    # ---- 429 → tạm dừng nguồn (dùng localhost: nguồn riêng, không chặn 127.0.0.1 của các ô khác)
    L = Fake(host="localhost") if IMPL else None
    M.sql("UPDATE settings SET value=? WHERE key='remote_servers'",
          (json.dumps([{"id": "loc00001", "name": "Loc", "url": L.url, "token": TOK, "verify_tls": True, "created": 2}]),))
    L.routes[("POST", "/api/updates/check")] = (429, {"Retry-After": "120"}, {"detail": "Too many"})
    r = c.post("/api/servers/loc00001/check")
    n = len(L.log)
    r2 = c.post("/api/servers/loc00001/check")
    check("M-srv-39", "remote 429 → 429 'refused for now … try again after HH:MM'; next call not sent",
          r.status_code == 429 and err(r).startswith("Loc refused for now (too many failed attempts from this server); try again after ")
          and r2.status_code == 429 and len(L.log) == n, r.text + r2.text)

    # ---- jobs
    r = c.get("/api/jobs")
    r2 = c.get("/api/jobs/abcdef")
    check("M-srv-40", "GET /api/jobs → {jobs: []}; unknown job → 404 detail",
          r.json() == {"jobs": []} and r2.status_code == 404
          and err(r2) == "Job not found (jobs are kept in memory until AppManager restarts)", r.text + r2.text)
    rt = M.client(headers={"Authorization": f"Bearer {c.post('/api/tokens', json={'name': 'ro', 'scope': 'read'}).json()['token']}"})
    check("M-srv-41", "read Token may read /api/jobs; anonymous → 401", rt.get("/api/jobs").status_code == 200
          and anon.get("/api/jobs").status_code == 401, "")
    c.post("/api/users", json={"new": True, "username": "view", "password": PW, "role": "viewer"})
    v = M.client()
    v.post("/api/auth/login", json={"username": "view", "password": PW})
    check("M-srv-42", "viewer: GET /api/servers allowed? (same as role_allows) / POST check → 403",
          v.post(f"/api/servers/{sid}/check").status_code == 403, v.get("/api/servers").text)
finally:
    M.destroy()
summary()
_ = os
