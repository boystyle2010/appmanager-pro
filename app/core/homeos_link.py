"""
Đăng nhập một lần từ Home OS (0.29) — Home OS mở AppManager trong khung (proxy cùng nguồn) mà không hỏi đăng nhập lại.

Quản trị bật "Đăng nhập từ Home OS", chọn tài khoản AppManager dùng cho việc này và tạo Mã liên kết (bí mật chung,
chỉ hiện 1 lần, dán vào Home OS → Cài đặt → AppManager Pro). Mỗi lần mở AppManager, máy chủ Home OS ký một vé
ngắn hạn bằng HMAC-SHA256:

    v1.<base64url(JSON {iss: "homeos", user, iat, exp, nonce})>.<base64url(HMAC(mã, "v1." + phần giữa))>

rồi chuyển khung tới /api/auth/homeos?ticket=…&next=/?embed=homeos… . AppManager kiểm chữ ký (so sánh hằng thời
gian), hạn dùng (≤ 2 phút, lệch giờ ≤ 30 giây), nonce chỉ dùng 1 lần, rồi mở phiên cho tài khoản đã chọn. KHÔNG tin
header hay tham số chưa ký; sai chữ ký tính vào khoá IP như đăng nhập sai.
"""
from __future__ import annotations

import base64
import hashlib
import hmac
import json
import secrets
import threading
import time
from typing import Any

from app.core.database import get_setting, set_setting

SETTING = "homeos_link"
DEFAULT = {"enabled": False, "account": "", "secret": "", "created": ""}
MAX_LIFETIME = 120   # giây: exp - iat
CLOCK_SKEW = 30      # giây
_seen: dict[str, float] = {}  # nonce -> hết hạn
_lock = threading.Lock()


class LinkError(Exception):
    """Vé không hợp lệ. `bad_signature` = có thể là dò mã -> tính vào khoá IP."""

    def __init__(self, msg: str, bad_signature: bool = False):
        super().__init__(msg)
        self.bad_signature = bad_signature


def config() -> dict[str, Any]:
    try:
        data = json.loads(get_setting(SETTING, "{}") or "{}")
    except Exception:
        data = {}
    return {**DEFAULT, **(data if isinstance(data, dict) else {})}


def public_config() -> dict[str, Any]:
    c = config()
    return {"enabled": bool(c["enabled"]), "account": c["account"], "has_secret": bool(c["secret"]), "created": c["created"]}


def save(enabled: bool | None = None, account: str | None = None) -> dict[str, Any]:
    c = config()
    if enabled is not None:
        c["enabled"] = bool(enabled)
    if account is not None:
        c["account"] = str(account).strip()
    set_setting(SETTING, json.dumps(c))
    return c


def new_secret() -> str:
    c = config()
    c["secret"] = "hos_" + secrets.token_urlsafe(32)
    c["created"] = time.strftime("%Y-%m-%d %H:%M:%S")
    set_setting(SETTING, json.dumps(c))
    return c["secret"]


def _b64d(s: str) -> bytes:
    return base64.urlsafe_b64decode(s + "=" * (-len(s) % 4))


def sign(secret: str, payload: dict[str, Any]) -> str:
    """Tạo vé (dùng trong test; Home OS có bản Go tương đương)."""
    body = base64.urlsafe_b64encode(json.dumps(payload, separators=(",", ":")).encode()).rstrip(b"=").decode()
    mac = hmac.new(secret.encode(), ("v1." + body).encode(), hashlib.sha256).digest()
    return f"v1.{body}.{base64.urlsafe_b64encode(mac).rstrip(b'=').decode()}"


def verify(ticket: str, now: float | None = None) -> dict[str, Any]:
    c = config()
    if not c["enabled"] or not c["secret"] or not c["account"]:
        raise LinkError("Sign-in from Home OS is off")
    parts = (ticket or "").split(".")
    if len(parts) != 3 or parts[0] != "v1" or len(ticket) > 2048:
        raise LinkError("Malformed ticket", bad_signature=True)
    want = hmac.new(c["secret"].encode(), ("v1." + parts[1]).encode(), hashlib.sha256).digest()
    try:
        got = _b64d(parts[2])
        data = json.loads(_b64d(parts[1]))
    except Exception:
        raise LinkError("Malformed ticket", bad_signature=True)
    if not hmac.compare_digest(want, got):
        raise LinkError("Bad ticket signature", bad_signature=True)
    if not isinstance(data, dict) or data.get("iss") != "homeos":
        raise LinkError("Wrong ticket issuer")
    now = time.time() if now is None else now
    try:
        iat, exp, nonce = int(data["iat"]), int(data["exp"]), str(data["nonce"])
    except Exception:
        raise LinkError("Incomplete ticket")
    if exp - iat > MAX_LIFETIME or iat > now + CLOCK_SKEW or now > exp + CLOCK_SKEW or not 16 <= len(nonce) <= 128:
        raise LinkError("Ticket expired")
    with _lock:
        for k in [k for k, v in _seen.items() if v < now]:
            _seen.pop(k, None)
        if nonce in _seen:
            raise LinkError("Ticket already used")
        _seen[nonce] = exp + CLOCK_SKEW
    return {"account": c["account"], "user": str(data.get("user") or "")[:64]}


def safe_next(raw: str) -> str:
    """Chỉ đường dẫn trong AppManager (không mở chuyển hướng ra ngoài, không vào /api)."""
    n = (raw or "/").strip()
    if not n.startswith("/") or n.startswith("//") or "\\" in n or n.startswith("/api/") or any(ord(ch) < 32 for ch in n) or len(n) > 1024:
        return "/"
    return n
