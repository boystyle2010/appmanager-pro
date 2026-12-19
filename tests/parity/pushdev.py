"""Trình duyệt giả cho test Web Push (t_n_webpush.py, cross/x_webpush.py): cặp khoá P-256 + auth secret, giải mã tin đẩy
RFC 8291 bằng ec256 / aes thuần Python của bản gốc, kiểm chữ ký VAPID (ES256)."""
import base64
import hashlib
import hmac
import json
import struct
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from app.core import aes, ec256  # noqa: E402


def b64u(b: bytes) -> str:
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


def b64u_dec(s: str) -> bytes:
    return base64.urlsafe_b64decode(s + "=" * (-len(s) % 4))


class Device:
    """Một trình duyệt giả: cặp khoá P-256 + auth secret; giải mã được tin đẩy tới nó."""
    def __init__(self, endpoint):
        self.endpoint = endpoint
        self.d, self.pub = ec256.keypair()
        self.auth = bytes(range(16)) if "a" in endpoint else hashlib.sha256(endpoint.encode()).digest()[:16]

    def sub(self):
        return {"endpoint": self.endpoint, "keys": {"p256dh": b64u(self.pub), "auth": b64u(self.auth)}, "expirationTime": None}

    def decrypt(self, body: bytes) -> dict:
        salt, rs, idlen = body[:16], struct.unpack("!I", body[16:20])[0], body[20]
        as_pub = body[21:21 + idlen]
        ct = body[21 + idlen:]
        secret = ec256.ecdh(self.d, as_pub)
        def hkdf(salt_, ikm, info, n):
            prk = hmac.new(salt_, ikm, hashlib.sha256).digest()
            return hmac.new(prk, info + b"\x01", hashlib.sha256).digest()[:n]
        ikm = hkdf(self.auth, secret, b"WebPush: info\x00" + self.pub + as_pub, 32)
        cek = hkdf(salt, ikm, b"Content-Encoding: aes128gcm\x00", 16)
        nonce = hkdf(salt, ikm, b"Content-Encoding: nonce\x00", 12)
        plain = aes.gcm_decrypt(cek, nonce, ct)
        assert rs == 4096 and plain.endswith(b"\x02"), (rs, plain[-3:])
        return json.loads(plain[:-1].decode())


def vapid_ok(req, public_key: str, aud: str) -> tuple[bool, str]:
    a = req.header("Authorization")
    if not a.startswith("vapid t=") or ", k=" not in a:
        return False, a
    t, k = a[len("vapid t="):].split(", k=")
    h, c, s = t.split(".")
    claims = json.loads(b64u_dec(c))
    good = (k == public_key and json.loads(b64u_dec(h)) == {"typ": "JWT", "alg": "ES256"}
            and list(claims) == ["aud", "exp", "sub"] and claims["aud"] == aud
            and claims["sub"] == "mailto:appmanager-pro@users.noreply.github.com"
            and abs(claims["exp"] - (time.time() + 12 * 3600)) < 120
            and ec256.verify(b64u_dec(k), f"{h}.{c}".encode(), b64u_dec(s)))
    return good, json.dumps(claims)
