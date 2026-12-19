""""Internet giả" cho test registry / GitHub (docs/go/TESTS.md nhóm N): một proxy HTTPS (CONNECT) chạy trong tiến trình
test, tự ký chứng chỉ cho các tên miền thật (registry-1.docker.io, hub.docker.com, ghcr.io, api.github.com…) bằng một
CA riêng. Máy chủ AppManager (Python hay Go) chạy với `HTTPS_PROXY` + `SSL_CERT_FILE` của nó (`FakeNet.env()`) nên gọi
"đúng" địa chỉ thật mà không ra mạng. Test đổi dữ liệu thẳng trên các đối tượng FakeRegistry / FakeHub / FakeGitHub và
đọc `log` (mọi request: method, host, đường dẫn + query, header) để so 2 bản gọi ra ngoài GIỐNG NHAU.

Chỉ dùng thư viện chuẩn + lệnh `openssl`."""
import base64
import hashlib
import json
import socket
import ssl
import subprocess
import tempfile
import threading
from http.server import BaseHTTPRequestHandler
from urllib.parse import parse_qs, urlsplit

HOSTS = ["registry-1.docker.io", "auth.docker.io", "hub.docker.com", "index.docker.io", "api.github.com", "github.com",
         "raw.githubusercontent.com", "ghcr.io", "quay.io", "lscr.io", "mirror.gcr.io", "reg.test", "auth.reg.test",
         # kênh thông báo (t_n_notify.py)
         "api.telegram.org", "api.pushover.net", "api.pushbullet.com", "ntfy.sh", "api.day.app", "hook.test",
         # Web Push (t_n_webpush.py); "localhost" + IP 127.0.0.1 = máy chủ SMTP giả (smtpfix.py) dùng chung chứng chỉ
         "fcm.googleapis.com", "web.push.apple.com", "updates.push.services.mozilla.com", "wns2-par02p.notify.windows.com",
         "push.test", "localhost",
         # nhà cung cấp OIDC giả (t_o_sso.py)
         "sso.test"]


def _certs(d: str) -> tuple[str, str, str]:
    ca_key, ca_crt = f"{d}/ca.key", f"{d}/ca.crt"
    key, csr, crt = f"{d}/leaf.key", f"{d}/leaf.csr", f"{d}/leaf.crt"
    run = lambda *a: subprocess.run(a, check=True, capture_output=True)  # noqa: E731
    with open(f"{d}/ca.ext", "w") as f:
        f.write("basicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\n"
                "subjectKeyIdentifier=hash\n")
    with open(f"{d}/leaf.ext", "w") as f:
        f.write("basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\n"
                "extendedKeyUsage=serverAuth\nsubjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid\n"
                "subjectAltName=" + ",".join(f"DNS:{h}" for h in HOSTS) + ",IP:127.0.0.1\n")
    run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", ca_key, "-out", ca_crt, "-days", "3",
        "-subj", "/CN=AMP parity test CA", "-addext", "basicConstraints=critical,CA:TRUE",
        "-addext", "keyUsage=critical,keyCertSign,cRLSign")
    run("openssl", "req", "-newkey", "rsa:2048", "-nodes", "-keyout", key, "-out", csr, "-subj", "/CN=fakenet")
    run("openssl", "x509", "-req", "-in", csr, "-CA", ca_crt, "-CAkey", ca_key, "-CAcreateserial", "-out", crt,
        "-days", "3", "-extfile", f"{d}/leaf.ext")
    return ca_crt, crt, key


class Req:
    def __init__(self, method, host, target, headers, body):
        self.method, self.host, self.target, self.headers, self.body = method, host, target, headers, body
        u = urlsplit(target)
        self.path, self.query_string = u.path, u.query
        self.query = {k: v[0] for k, v in parse_qs(u.query, keep_blank_values=True).items()}

    def header(self, name: str) -> str:
        return next((v for k, v in self.headers.items() if k.lower() == name.lower()), "")


def resp(status=200, body=b"", headers=None, ctype="application/json"):
    if not isinstance(body, (bytes, str)):
        body = json.dumps(body)
    if isinstance(body, str):
        body = body.encode()
    h = {"Content-Type": ctype} if ctype else {}
    h.update(headers or {})
    return status, h, body


class FakeNet:
    def __init__(self):
        self.dir = tempfile.mkdtemp(prefix="amp-fakenet-")
        self.ca, crt, key = _certs(self.dir)
        self.ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        self.ctx.load_cert_chain(crt, key)
        self.routes: dict = {}         # host -> hàm(Req) -> (status, headers, body)
        self.overrides: list = []      # [(hàm khớp(Req) -> bool, phản hồi, số lần còn lại hoặc None)]
        self.log: list[dict] = []
        self.lock = threading.Lock()
        self.sock = socket.socket()
        self.sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(64)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self._accept, daemon=True).start()

    # ------------------------------------------------------------------ cấu hình
    def env(self) -> dict:
        p = f"http://127.0.0.1:{self.port}"
        return {"HTTPS_PROXY": p, "https_proxy": p, "HTTP_PROXY": p, "http_proxy": p, "ALL_PROXY": "", "all_proxy": "",
                "NO_PROXY": "127.0.0.1,localhost", "no_proxy": "127.0.0.1,localhost", "SSL_CERT_FILE": self.ca,
                "REQUESTS_CA_BUNDLE": self.ca, "SSL_CERT_DIR": ""}

    def route(self, host: str, fn) -> None:
        self.routes[host] = fn

    def override(self, match, response, times=None) -> None:
        """Trả `response` cho request khớp `match(req)` (vd 429 / 503), `times` lần (None = mãi)."""
        with self.lock:
            self.overrides.append([match, response, times])

    def clear_overrides(self) -> None:
        with self.lock:
            self.overrides.clear()

    def mark(self) -> int:
        with self.lock:
            return len(self.log)

    def since(self, mark: int) -> list[dict]:
        with self.lock:
            return list(self.log[mark:])

    # ------------------------------------------------------------------ phục vụ
    def _accept(self):
        while True:
            try:
                conn, _ = self.sock.accept()
            except OSError:
                return
            threading.Thread(target=self._conn, args=(conn,), daemon=True).start()

    def _conn(self, conn):
        try:
            f = conn.makefile("rb")
            line = f.readline().decode("latin-1").strip()
            while True:
                h = f.readline()
                if h in (b"\r\n", b"\n", b""):
                    break
            parts = line.split()
            if len(parts) < 2 or parts[0] != "CONNECT":
                conn.sendall(b"HTTP/1.1 405 Only CONNECT\r\nContent-Length: 0\r\n\r\n")
                conn.close()
                return
            host = parts[1].rsplit(":", 1)[0]
            conn.sendall(b"HTTP/1.1 200 Connection established\r\n\r\n")
            tls = self.ctx.wrap_socket(conn, server_side=True)
            _Handler(tls, ("127.0.0.1", 0), self, host)
        except Exception:
            try:
                conn.close()
            except Exception:
                pass

    def dispatch(self, req: Req):
        with self.lock:
            self.log.append({"method": req.method, "host": req.host, "target": req.target,
                             "auth": req.header("authorization"), "accept": req.header("accept"),
                             "inm": req.header("if-none-match")})
            for o in self.overrides:
                if o[0](req) and (o[2] is None or o[2] > 0):
                    if o[2] is not None:
                        o[2] -= 1
                    r = o[1]
                    return r(req) if callable(r) else r
        fn = self.routes.get(req.host)
        if not fn:
            return resp(404, {"errors": [{"code": "NAME_UNKNOWN", "message": f"no fake host {req.host}"}]})
        try:
            return fn(req)
        except Exception as exc:  # lỗi của dữ liệu giả -> 500 để test thấy
            return resp(500, {"fake_error": repr(exc)})


class _Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def __init__(self, sock, addr, fake, host):
        self.fake, self.fhost = fake, host
        super().__init__(sock, addr, None)

    def log_message(self, *a):
        pass

    def _any(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(n) if n else b""
        req = Req(self.command, self.fhost, self.path, dict(self.headers.items()), body)
        status, headers, data = self.fake.dispatch(req)
        self.send_response(status)
        for k, v in headers.items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(data)

    do_GET = do_HEAD = do_POST = do_PUT = do_DELETE = _any


# ---------------------------------------------------------------------- registry giả (Docker Registry HTTP API v2)
OCI_INDEX = "application/vnd.oci.image.index.v1+json"
OCI_MANIFEST = "application/vnd.oci.image.manifest.v1+json"


def sha(b: bytes) -> str:
    return "sha256:" + hashlib.sha256(b).hexdigest()


class FakeRegistry:
    """auth: "bearer" (token ở `realm`), "basic" (users {tên: mật khẩu}) hoặc "none"."""

    def __init__(self, fake: FakeNet, host: str, auth: str = "bearer", realm: str = "", service: str = "",
                 users: dict | None = None):
        self.host, self.auth, self.users = host, auth, users or {}
        self.realm = realm or f"https://{host}/token"
        self.service = service or host
        self.repos: dict[str, dict] = {}
        self.page = 0       # >0: chia tags/list theo trang (Link: rel="next")
        fake.route(host, self.handle)
        rh = urlsplit(self.realm).hostname
        if rh != host:
            fake.route(rh, self.handle)

    def repo(self, name: str) -> dict:
        return self.repos.setdefault(name, {"tags": {}, "manifests": {}, "blobs": {}, "updated": {}, "archs": {}})

    def push(self, repo: str, tag: str, labels: dict | None = None, archs=("amd64", "arm64"), config_digest: str = "",
             digest: str = "", updated: str = "2026-11-01T00:00:00") -> dict:
        """Đẩy một image (index nhiều kiến trúc). `digest` ép digest của index (vd = digest local), `config_digest`
        ép config của bản amd64 (vd = image ID local)."""
        r = self.repo(repo)
        out = {}
        mans = []
        for a in archs:
            cfg = json.dumps({"architecture": a, "os": "linux", "config": {"Labels": labels or {}}, "tag": tag}).encode()
            cd = config_digest if (config_digest and a == "amd64") else sha(cfg)
            r["blobs"][cd] = cfg
            m = json.dumps({"schemaVersion": 2, "mediaType": OCI_MANIFEST,
                            "config": {"mediaType": "application/vnd.oci.image.config.v1+json", "digest": cd, "size": len(cfg)},
                            "layers": []}).encode()
            md = sha(m)
            r["manifests"][md] = (OCI_MANIFEST, m)
            mans.append({"mediaType": OCI_MANIFEST, "digest": md, "size": len(m), "platform": {"architecture": a, "os": "linux"}})
            out[a] = md
            out["config_" + a] = cd
        idx = json.dumps({"schemaVersion": 2, "mediaType": OCI_INDEX, "manifests": mans, "tag": tag}).encode()
        dg = digest or sha(idx)
        r["manifests"][dg] = (OCI_INDEX, idx)
        r["tags"][tag] = dg
        r["updated"][tag] = updated
        r["archs"][tag] = list(archs)
        out["index"] = dg
        return out

    def alias(self, repo: str, tag: str, other: str, updated: str = "") -> None:
        r = self.repo(repo)
        r["tags"][tag] = r["tags"][other]
        r["updated"][tag] = updated or r["updated"][other]
        r["archs"][tag] = r["archs"][other]

    def _authorized(self, req: Req, repo: str) -> bool:
        a = req.header("authorization")
        if self.auth == "none":
            return True
        if self.auth == "basic":
            if not a.startswith("Basic "):
                return False
            u, _, p = base64.b64decode(a[6:]).decode().partition(":")
            return self.users.get(u) == p
        return a == f"Bearer tok-{repo}" or a == "Bearer tok-*"

    def handle(self, req: Req):
        if req.host != self.host:  # máy chủ token
            scope = req.query.get("scope", "")
            repo = scope.split(":")[1] if scope.count(":") >= 2 else "*"
            if self.users:
                a = req.header("authorization")
                if not a.startswith("Basic "):
                    return resp(401, {"details": "login required"})
                u, _, p = base64.b64decode(a[6:]).decode().partition(":")
                if self.users.get(u) != p:
                    return resp(401, {"details": "incorrect username or password"})
            return resp(200, {"token": f"tok-{repo}", "expires_in": 300})
        if req.path == "/token":
            return self.handle(Req(req.method, "token-of-" + self.host, req.target, req.headers, req.body))
        path = req.path
        if not path.startswith("/v2/"):
            return resp(404, {})
        if path == "/v2/":
            ok = self.auth == "none" or (self.auth == "basic" and self._authorized(req, ""))
            return resp(200, {}) if ok else self._challenge("")
        rest = path[4:]
        for kind in ("/manifests/", "/blobs/", "/tags/list"):
            if kind in rest:
                repo, _, ref = rest.partition(kind)
                break
        else:
            return resp(404, {})
        if not self._authorized(req, repo):
            return self._challenge(repo)
        r = self.repos.get(repo)
        if r is None:
            return resp(404, {"errors": [{"code": "NAME_UNKNOWN"}]})
        if kind == "/tags/list":
            tags = sorted(r["tags"])
            if self.page:
                last = req.query.get("last", "")
                rest_tags = [t for t in tags if t > last] if last else tags
                chunk = rest_tags[: self.page]
                h = {}
                if len(rest_tags) > self.page:
                    h["Link"] = f'</v2/{repo}/tags/list?n={self.page}&last={chunk[-1]}>; rel="next"'
                return resp(200, {"name": repo, "tags": chunk}, h)
            return resp(200, {"name": repo, "tags": tags})
        if kind == "/manifests/":
            dg = r["tags"].get(ref) or (ref if ref in r["manifests"] else "")
            if not dg or dg not in r["manifests"]:
                return resp(404, {"errors": [{"code": "MANIFEST_UNKNOWN"}]})
            ct, body = r["manifests"][dg]
            return resp(200, body, {"Docker-Content-Digest": dg}, ctype=ct)
        blob = r["blobs"].get(ref)
        if blob is None:
            return resp(404, {"errors": [{"code": "BLOB_UNKNOWN"}]})
        return resp(200, blob, ctype="application/octet-stream")

    def _challenge(self, repo: str):
        if self.auth == "basic":
            return resp(401, {"errors": [{"code": "UNAUTHORIZED"}]}, {"WWW-Authenticate": f'Basic realm="{self.host}"'})
        scope = f',scope="repository:{repo}:pull"' if repo else ""
        return resp(401, {"errors": [{"code": "UNAUTHORIZED"}]},
                    {"WWW-Authenticate": f'Bearer realm="{self.realm}",service="{self.service}"{scope}'})


class FakeHub:
    """hub.docker.com/v2/repositories/{repo}/tags (đọc từ registry-1.docker.io giả) + đăng nhập JWT."""

    def __init__(self, fake: FakeNet, reg: FakeRegistry, users: dict | None = None):
        self.reg, self.users = reg, users or {}
        self.page = 100
        fake.route("hub.docker.com", self.handle)

    def _tag(self, repo, name):
        r = self.reg.repos[repo]
        return {"name": name, "digest": r["tags"][name], "last_updated": r["updated"].get(name, "") + ".000000Z",
                "images": [{"architecture": a, "os": "linux"} for a in r["archs"].get(name, [])]}

    def handle(self, req: Req):
        if req.path == "/v2/users/login":
            d = json.loads(req.body or b"{}")
            if self.users.get(d.get("username")) == d.get("password"):
                return resp(200, {"token": "hubjwt-" + d["username"]})
            return resp(401, {"detail": "Incorrect authentication credentials"})
        if not req.path.startswith("/v2/repositories/"):
            return resp(404, {})
        rest = req.path[len("/v2/repositories/"):]
        repo, _, tail = rest.partition("/tags")
        r = self.reg.repos.get(repo)
        if r is None:
            return resp(404, {"message": "object not found"})
        if tail.startswith("/") and len(tail) > 1:
            name = tail[1:]
            return resp(200, self._tag(repo, name)) if name in r["tags"] else resp(404, {"message": "tag not found"})
        names = sorted(r["tags"], key=lambda n: (r["updated"].get(n, ""), n), reverse=True)
        f = req.query.get("name", "")
        if f:
            names = [n for n in names if f in n]
        size = min(int(req.query.get("page_size") or 10), self.page)
        page = int(req.query.get("page") or 1)
        chunk = names[(page - 1) * size: page * size]
        nxt = None
        if page * size < len(names):
            q = dict(req.query)
            q["page"] = str(page + 1)
            nxt = f"https://hub.docker.com{req.path}?" + "&".join(f"{k}={v}" for k, v in q.items())
        return resp(200, {"count": len(names), "next": nxt, "results": [self._tag(repo, n) for n in chunk]})


class FakeGitHub:
    """api.github.com: releases (latest / tags / danh sách), repo, contents, commits, compare. ETag + 304."""

    def __init__(self, fake: FakeNet):
        self.repos: dict[str, dict] = {}
        fake.route("api.github.com", self.handle)

    def repo(self, slug: str, default_branch: str = "main") -> dict:
        return self.repos.setdefault(slug, {"releases": [], "files": {}, "commits": [], "compare": {},
                                            "default_branch": default_branch})

    def release(self, slug, tag, body, prerelease=False, published="2026-11-01T00:00:00Z", draft=False):
        self.repo(slug)["releases"].insert(0, {"tag_name": tag, "html_url": f"https://github.com/{slug}/releases/tag/{tag}",
                                               "published_at": published, "body": body, "prerelease": prerelease,
                                               "draft": draft})

    def _ok(self, req, data):
        body = json.dumps(data).encode()
        etag = '"' + hashlib.md5(body).hexdigest() + '"'
        if req.header("if-none-match") == etag:
            return 304, {"ETag": etag}, b""
        return resp(200, body, {"ETag": etag, "X-RateLimit-Remaining": "59", "X-RateLimit-Limit": "60"})

    def handle(self, req: Req):
        p = req.path
        if not p.startswith("/repos/"):
            return resp(404, {"message": "Not Found"})
        parts = p[len("/repos/"):].split("/")
        slug = "/".join(parts[:2])
        r = self.repos.get(slug)
        if r is None:
            return resp(404, {"message": "Not Found"})
        tail = "/".join(parts[2:])
        rels = [x for x in r["releases"]]
        if tail == "":
            return self._ok(req, {"full_name": slug, "default_branch": r["default_branch"]})
        if tail == "releases/latest":
            st = next((x for x in rels if not x["prerelease"] and not x["draft"]), None)
            return self._ok(req, st) if st else resp(404, {"message": "Not Found"})
        if tail.startswith("releases/tags/"):
            t = tail[len("releases/tags/"):]
            x = next((x for x in rels if x["tag_name"] == t), None)
            return self._ok(req, x) if x else resp(404, {"message": "Not Found"})
        if tail == "releases":
            n = int(req.query.get("per_page") or 30)
            return self._ok(req, rels[:n])
        if tail.startswith("contents/"):
            f = tail[len("contents/"):]
            if f in r["files"]:
                return resp(200, r["files"][f], ctype="text/plain")
            return resp(404, {"message": "Not Found"})
        if tail == "commits":
            n = int(req.query.get("per_page") or 30)
            return self._ok(req, r["commits"][:n])
        if tail.startswith("compare/"):
            k = tail[len("compare/"):]
            if k in r["compare"]:
                return self._ok(req, {"commits": r["compare"][k]})
            return resp(404, {"message": "Not Found"})
        return resp(404, {"message": "Not Found"})


def commit(sha_: str, msg: str, date: str = "2026-11-02T00:00:00Z") -> dict:
    return {"sha": sha_, "commit": {"message": msg, "author": {"date": date}}}
