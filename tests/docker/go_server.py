"""Chạy binary amp (bản Go) cho bộ test: tạo mount riêng cho file khoá rồi exec binary.

Bản Go chỉ khởi động khi APP_SECRET_DIR là một mount riêng, ngoài cây AppData (docs/go/SECRETS.md) — test đáp ứng
đúng điều kiện đó như máy thật, app không có cửa bỏ qua. Mỗi thư mục dữ liệu có khoá riêng `<data>.secret` (tmpfs),
giữ nguyên khi khởi động lại nên database đã mã hoá vẫn mở được. Cần root hoặc sudo không hỏi mật khẩu.
Dùng: python go_server.py <binary amp> [tham số…]   (exec nên PID / tín hiệu là của chính máy chủ)"""
import base64
import os
import re
import subprocess
import sys


def _root(*cmd) -> list:
    return list(cmd) if os.geteuid() == 0 else ["sudo", "-n", *cmd]


def secret_dir(data: str) -> str:
    return os.path.abspath(data) + ".secret"


def mount_secret(data: str) -> str:
    d = secret_dir(data)
    os.makedirs(d, exist_ok=True)
    if not os.path.ismount(d):
        opts = f"size=1m,mode=700,uid={os.getuid()},gid={os.getgid()}"
        subprocess.run(_root("mount", "-t", "tmpfs", "-o", opts, "amp-test-secret", d), check=True)
    return d


def unmount_secret(data: str) -> None:
    d = secret_dir(data)
    if os.path.ismount(d):
        subprocess.run(_root("umount", d), check=False)
    if os.path.isdir(d) and not os.path.ismount(d):
        os.rmdir(d)


# Ô bí mật bản Go đã bọc: v1:<keyid 16 hex>:<base64(nonce‖ciphertext‖tag)>, AAD = bảng, cột, khoá chính (go/internal/secrets).
_SEALED = re.compile(r"v1:([0-9a-f]{16}):([A-Za-z0-9+/]{38,})")
SETTING_KEYS = ("session_secret", "github_token", "registry_logins", "notify_channels", "oidc_config", "homeos_link",
                "webpush_vapid", "remote_servers")


def is_sealed(value) -> bool:
    return isinstance(value, str) and bool(_SEALED.fullmatch(value))


def unseal(data: str, value):
    """Mở một ô đọc thẳng từ database bằng file khoá của máy chủ test. Không phải ô đã bọc thì trả nguyên;
    sai khoá, hoặc ô nằm sai chỗ (AAD không khớp) thì báo lỗi."""
    if not is_sealed(value):
        return value
    from cryptography.exceptions import InvalidTag
    from cryptography.hazmat.primitives.ciphers.aead import AESGCM

    keyid, raw = _SEALED.fullmatch(value).groups()
    with open(os.path.join(secret_dir(data), "key")) as f:
        ring = dict(line.split() for line in f.read().splitlines()[1:] if line.strip())
    blob = base64.b64decode(raw + "=" * (-len(raw) % 4))
    gcm = AESGCM(base64.b64decode(ring[keyid]))
    places = [("settings", "value", k) for k in SETTING_KEYS]
    places += [("users", col, str(i)) for col in ("totp_secret", "totp_pending") for i in range(1, 100)]
    for place in places:
        try:
            return gcm.decrypt(blob[:12], blob[12:], "\0".join(place).encode()).decode()
        except InvalidTag:
            continue
    raise ValueError("sealed value does not belong to any known secret cell")


if __name__ == "__main__":
    if not os.environ.get("APP_SECRET_DIR"):
        os.environ["APP_SECRET_DIR"] = mount_secret(os.environ.get("APP_DATA_DIR", "/app/data"))
    os.execv(sys.argv[1], sys.argv[1:])
