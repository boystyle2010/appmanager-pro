"""Lọc bí mật khỏi câu lỗi trước khi lưu / trả về (lần gửi thông báo gần nhất, nhật ký hoạt động).

Câu lỗi của thư viện mạng hay chứa nguyên URL (Telegram: Token nằm trong đường dẫn), máy chủ nhận cũng có thể lặp lại
thứ vừa nhận trong câu trả lời. Bản Go (`go/internal/redact`) làm giống hệt — sửa một bên thì sửa cả hai.
"""
import re
from typing import Iterable
from urllib.parse import quote

MASK = "***"
_URL = re.compile(r"([A-Za-z][A-Za-z0-9+.\-]*)://([^\x00-\x20\"'<>\\]+)")
_SPLIT = re.compile(r"[,;\s]+")


def _short_url(m: "re.Match[str]") -> str:
    """http(s): chỉ giữ máy chủ + cổng. Kiểu khác (tgram://<token>/…): phần sau :// có thể là bí mật."""
    scheme, rest = m.group(1), m.group(2)
    if scheme.lower() not in ("http", "https"):
        return f"{scheme}://{MASK}"
    host = re.split(r"[/?#]", rest, maxsplit=1)[0]
    tail = rest[len(host):]
    return f"{scheme}://{host.rsplit('@', 1)[-1]}" + ("" if tail in ("", "/") else f"/{MASK}")


def _parts(values: Iterable[str]) -> list[str]:
    out: set[str] = set()
    for value in values:
        value = str(value or "").strip()
        for v in {value, *_SPLIT.split(value)}:
            if len(v) >= 3:
                out.add(v)
            m = _URL.fullmatch(v)
            if m:  # máy chủ trả "Cannot POST /hooks/<bí mật>": lọc cả đường dẫn và từng đoạn dài
                rest = m.group(2)
                http = m.group(1).lower() in ("http", "https")
                host = re.split(r"[/?#]", rest, maxsplit=1)[0]
                path = rest[len(host):]
                if len(path) >= 5:
                    out.add(path)
                secret = f"{host.rpartition('@')[0]} {path}" if http else rest
                out.update(x for x in re.split(r"[/?&=#@: ]", secret) if len(x) >= 8)
    for v in list(out):
        out.add(quote(v, safe=""))
    return sorted(out, key=lambda x: (-len(x), x))


def redact(text: str, values: Iterable[str] = ()) -> str:
    text = _URL.sub(_short_url, str(text or ""))
    for v in _parts(values):
        text = text.replace(v, MASK)
    return text
