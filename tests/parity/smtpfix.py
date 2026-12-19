"""Máy chủ SMTP giả cho test Email (t_n_webpush.py nhóm E): nghe trên 127.0.0.1, tuỳ chọn TLS ngay từ đầu (ssl) hoặc
STARTTLS, quảng bá AUTH tuỳ ý, ghi lại mọi lệnh của từng phiên + nội dung thư. Chỉ dùng thư viện chuẩn."""
import base64
import hashlib
import hmac
import socket
import ssl
import threading


class FakeSMTP:
    def __init__(self, ctx: ssl.SSLContext):
        self.ctx = ctx
        # cấu hình (test đổi giữa các lần gửi)
        self.implicit_tls = False
        self.starttls = True
        self.auth = ["CRAM-MD5", "PLAIN", "LOGIN"]   # [] = không quảng bá AUTH
        self.accept = {"PLAIN", "LOGIN"}              # cách đăng nhập nhận
        self.user, self.password = "mailer", "s3cret-pw"
        self.reject_rcpt = "reject"                    # người nhận chứa chuỗi này → 550
        self.reject_sender = "bad"                     # người gửi chứa chuỗi này → 553
        self.reject_data = False                       # True → 554 sau khi nhận thư
        self.sessions: list[dict] = []
        self.lock = threading.Lock()
        self.sock = socket.socket()
        self.sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(16)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self._accept, daemon=True).start()

    def take(self) -> list[dict]:
        with self.lock:
            out = list(self.sessions)
            self.sessions.clear()
        return out

    def _accept(self):
        while True:
            try:
                c, _ = self.sock.accept()
            except OSError:
                return
            threading.Thread(target=self._serve, args=(c,), daemon=True).start()

    def _serve(self, conn):
        sess = {"cmds": [], "auth": [], "tls": False, "mail": None, "rcpt": [], "data": None}
        with self.lock:
            self.sessions.append(sess)
        try:
            if self.implicit_tls:
                conn = self.ctx.wrap_socket(conn, server_side=True)
                sess["tls"] = True
            f = conn.makefile("rb")

            def send(line):
                conn.sendall(line.encode() + b"\r\n")

            def read():
                ln = f.readline()
                if not ln:
                    raise EOFError
                return ln.rstrip(b"\r\n").decode("utf-8", "replace")

            send("220 fake.smtp ESMTP ready")
            authed = False
            while True:
                line = read()
                sess["cmds"].append(line)
                verb = line.split(" ", 1)[0].upper()
                arg = line[len(verb) + 1:]
                if verb in ("EHLO", "HELO"):
                    ext = []
                    if self.starttls and not sess["tls"]:
                        ext.append("STARTTLS")
                    if self.auth:
                        ext.append("AUTH " + " ".join(self.auth))
                    lines = ["fake.smtp"] + ext
                    for i, x in enumerate(lines):
                        send(("250 " if i == len(lines) - 1 else "250-") + x)
                elif verb == "STARTTLS":
                    send("220 go ahead")
                    conn = self.ctx.wrap_socket(conn, server_side=True)
                    f = conn.makefile("rb")
                    sess["tls"] = True
                elif verb == "AUTH":
                    parts = arg.split(" ")
                    mech = parts[0].upper()
                    ok = False
                    if mech == "PLAIN":
                        raw = base64.b64decode(parts[1]) if len(parts) > 1 else b""
                        sess["auth"].append(("PLAIN", raw.decode()))
                        ok = raw == b"\0" + self.user.encode() + b"\0" + self.password.encode()
                    elif mech == "LOGIN":
                        u = base64.b64decode(parts[1]).decode() if len(parts) > 1 else None
                        if u is None:
                            send("334 " + base64.b64encode(b"Username:").decode())
                            u = base64.b64decode(read()).decode()
                        send("334 " + base64.b64encode(b"Password:").decode())
                        p = base64.b64decode(read()).decode()
                        sess["auth"].append(("LOGIN", u, p))
                        ok = (u, p) == (self.user, self.password)
                    elif mech == "CRAM-MD5":
                        chal = b"<1896.697170952@fake.smtp>"
                        send("334 " + base64.b64encode(chal).decode())
                        resp = base64.b64decode(read()).decode()
                        want = self.user + " " + hmac.new(self.password.encode(), chal, hashlib.md5).hexdigest()
                        sess["auth"].append(("CRAM-MD5", resp == want))
                        ok = resp == want
                    ok = ok and mech in self.accept
                    if ok:
                        authed = True
                        send("235 2.7.0 Authentication successful")
                    else:
                        send("535 5.7.8 bad credentials")
                elif verb == "MAIL":
                    if self.reject_sender and self.reject_sender in arg:
                        send("553 5.1.8 bad sender")
                    else:
                        sess["mail"] = arg
                        sess["authed"] = authed
                        send("250 ok")
                elif verb == "RCPT":
                    if self.reject_rcpt and self.reject_rcpt in arg:
                        send("550 5.1.1 no such user")
                    else:
                        sess["rcpt"].append(arg)
                        send("250 ok")
                elif verb == "DATA":
                    send("354 end with .")
                    buf = []
                    while True:
                        ln = f.readline()
                        if ln in (b".\r\n", b".\n", b""):
                            break
                        if ln.startswith(b".."):
                            ln = ln[1:]
                        buf.append(ln)
                    sess["data"] = b"".join(buf)
                    send("554 5.6.0 spam" if self.reject_data else "250 queued")
                elif verb == "RSET":
                    send("250 ok")
                elif verb == "QUIT":
                    send("221 bye")
                    return
                elif verb == "*":
                    send("501 cancelled")
                else:
                    send("502 unknown")
        except (EOFError, OSError, ssl.SSLError):
            return
        finally:
            try:
                conn.close()
            except OSError:
                pass
