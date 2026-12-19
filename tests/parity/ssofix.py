"""Nhà cung cấp OpenID Connect giả trên https://sso.test (qua fakenet) cho t_o_sso.py / cross/x_sso.py: discovery, JWKS
(RS256, khoá RSA tạo bằng openssl, ký bằng pow thuần Python), token endpoint kiểm PKCE S256 / redirect_uri / Client
Secret (Basic hoặc client_secret_post), userinfo; `code(query của login, claims, …)` = người dùng đăng nhập xong."""
import base64
import hashlib
import json
import secrets
import subprocess
import tempfile
import threading
import time
from urllib.parse import parse_qs, unquote_plus

from fakenet import resp

ISS = "https://sso.test/realms/home"


def b64u(b: bytes) -> str:
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


def rsa_key() -> tuple[int, int, int]:
    d = tempfile.mkdtemp(prefix="amp-sso-")
    subprocess.run(["openssl", "genrsa", "-out", f"{d}/k.pem", "2048"], check=True, capture_output=True)
    txt = subprocess.run(["openssl", "rsa", "-in", f"{d}/k.pem", "-text", "-noout"], check=True, capture_output=True, text=True).stdout
    vals, cur = {}, None
    for line in txt.splitlines():
        if not line.startswith(" ") and ":" in line:
            k, _, rest = line.partition(":")
            cur = k.strip()
            vals[cur] = rest.strip()
        elif cur:
            vals[cur] += line.strip()
    n = int(vals["modulus"].replace(":", ""), 16)
    e = int(vals["publicExponent"].split()[0])
    dd = int(vals["privateExponent"].replace(":", ""), 16)
    return n, e, dd


PREFIX = bytes.fromhex("3031300d060960864801650304020105000420")


def rs256(key, msg: bytes) -> bytes:
    n, _, d = key
    k = (n.bit_length() + 7) // 8
    t = PREFIX + hashlib.sha256(msg).digest()
    em = b"\x00\x01" + b"\xff" * (k - len(t) - 3) + b"\x00" + t
    return pow(int.from_bytes(em, "big"), d, n).to_bytes(k, "big")


class IdP:
    def __init__(self):
        self.key, self.kid = rsa_key(), "k1"
        self.old = None
        self.codes: dict = {}
        self.tokens: list = []      # các request tới token endpoint
        self.userinfo: dict = {}    # access_token -> dict
        self.disc_extra: dict = {}
        self.lock = threading.Lock()

    def jwk(self, key, kid):
        n, e, _ = key
        return {"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256",
                "n": b64u(n.to_bytes((n.bit_length() + 7) // 8, "big")), "e": b64u(e.to_bytes(3, "big"))}

    def disc(self, iss=ISS):
        d = {"issuer": iss, "authorization_endpoint": iss + "/protocol/openid-connect/auth",
             "token_endpoint": iss + "/protocol/openid-connect/token", "userinfo_endpoint": iss + "/protocol/openid-connect/userinfo",
             "jwks_uri": iss + "/protocol/openid-connect/certs", "scopes_supported": ["openid", "profile", "email", "roles"],
             "id_token_signing_alg_values_supported": ["RS256"], "code_challenge_methods_supported": ["S256", "plain"]}
        d.update(self.disc_extra)
        return {k: v for k, v in d.items() if v is not None}

    def jwt(self, claims, header=None, key=None, kid=None):
        h = header or {"alg": "RS256", "typ": "JWT", "kid": kid or self.kid}
        si = b64u(json.dumps(h).encode()) + "." + b64u(json.dumps(claims).encode())
        return si + "." + b64u(rs256(key or self.key, si.encode()))

    def handle(self, req):
        p = req.path
        if p == "/realms/home/.well-known/openid-configuration":
            return resp(200, self.disc())
        if p == "/realms/mismatch/.well-known/openid-configuration":
            return resp(200, self.disc("https://sso.test/realms/other"))
        if p == "/realms/broken/.well-known/openid-configuration":
            d = self.disc("https://sso.test/realms/broken")
            d.pop("jwks_uri")
            return resp(200, d)
        if p == "/realms/home/protocol/openid-connect/certs":
            keys = [self.jwk(self.key, self.kid)] + ([self.jwk(*self.old)] if self.old else [])
            return resp(200, {"keys": keys})
        if p == "/realms/home/protocol/openid-connect/token":
            return self.token(req)
        if p == "/realms/home/protocol/openid-connect/userinfo":
            at = req.header("authorization").removeprefix("Bearer ")
            u = self.userinfo.get(at)
            return resp(200, u) if u is not None else resp(401, {"error": "invalid_token"})
        return resp(404, {"error": "not found"})

    def token(self, req):
        form = {k: v[0] for k, v in parse_qs(req.body.decode(), keep_blank_values=True).items()}
        with self.lock:
            self.tokens.append({"form": form, "auth": req.header("authorization"), "ctype": req.header("content-type")})
            c = self.codes.pop(form.get("code", ""), None)
        bad = lambda m: resp(400, {"error": "invalid_grant", "error_description": m})  # noqa: E731
        if not c:
            return bad("Code not valid")
        if form.get("grant_type") != "authorization_code" or form.get("redirect_uri") != c["q"]["redirect_uri"]:
            return bad("Incorrect redirect_uri")
        if b64u(hashlib.sha256(form.get("code_verifier", "").encode()).digest()) != c["q"]["code_challenge"]:
            return bad("PKCE verification failed")
        auth = req.header("authorization")
        if auth:
            cid, _, sec = base64.b64decode(auth.removeprefix("Basic ")).decode().partition(":")
            cid, sec = unquote_plus(cid), unquote_plus(sec)  # RFC 6749 2.3.1: form-urlencoded
        else:
            cid, sec = form.get("client_id", ""), form.get("client_secret", "")
        if cid != "amp-client" or sec != c["secret"]:
            return resp(401, {"error": "unauthorized_client", "error_description": "Invalid client or Invalid client credentials"})
        if c.get("raw") is not None:
            return resp(200, c["raw"])
        at = secrets.token_hex(8)
        if c.get("userinfo") is not None:
            self.userinfo[at] = c["userinfo"]
        return resp(200, {"access_token": at, "token_type": "Bearer", "id_token": c["id_token"]})

    def code(self, q, claims, userinfo=None, secret="s3cret value/+", header=None, key=None, kid=None, raw=None, drop=()):
        now = int(time.time())
        cl = {"iss": ISS, "aud": "amp-client", "sub": "sub-1", "exp": now + 300, "iat": now, "nonce": q["nonce"],
              "azp": "amp-client", "preferred_username": "alice"}
        cl.update(claims)
        for k in drop:
            cl.pop(k, None)
        code = secrets.token_hex(8)
        with self.lock:
            self.codes[code] = {"q": q, "id_token": self.jwt(cl, header, key, kid), "userinfo": userinfo, "secret": secret, "raw": raw}
        return code
