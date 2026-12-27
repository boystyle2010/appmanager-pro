"""
Ghi file compose an toàn (FIX-46). Chỉ dùng thư viện chuẩn: container phụ tự cập nhật cũng dùng module này.

Ghi ra file tạm cùng thư mục -> fsync -> đổi tên, giữ quyền và chủ của file cũ: mất điện / hết dung lượng giữa chừng thì
file cũ còn nguyên. File đích là symlink thì từ chối: thư mục app thường được mount vào container, container đó có thể
trỏ docker-compose.yml sang file của app khác.
"""
from __future__ import annotations

import errno
import os
import secrets
import stat
from pathlib import Path
from typing import Union


def write_text(path: Union[str, Path], text: str) -> None:
    _write(str(path), text, False)


def write_over(path: Union[str, Path], text: str) -> None:
    """Như write_text nhưng symlink ở đường dẫn đích bị THAY bằng file thật (file .bak, file tạm của mình)."""
    _write(str(path), text, True)


def _write(path: str, text: str, replace_link: bool) -> None:
    try:
        st = os.lstat(path)
    except FileNotFoundError:
        st = None
    if st is not None and stat.S_ISLNK(st.st_mode):
        if not replace_link:
            raise OSError(f"{path} is a symbolic link; AppManager does not write through links. "
                          "Replace it with a regular file first")
        st = None
    elif st is not None and not stat.S_ISREG(st.st_mode):
        raise OSError(f"{path} is not a regular file")
    data = text.encode("utf-8")
    folder, base = os.path.split(path)
    tmp = os.path.join(folder, f".{base}.amp-{secrets.token_hex(6)}")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o666)  # file mới: umask quyết định quyền
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(data)
            f.flush()
            if st is not None:
                try:
                    os.fchown(f.fileno(), st.st_uid, st.st_gid)
                except OSError:
                    pass  # không phải root thì chủ cũ có thể không đặt lại được
                os.fchmod(f.fileno(), stat.S_IMODE(st.st_mode))
            os.fsync(f.fileno())
        os.replace(tmp, path)
    except OSError as exc:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        if st is None or exc.errno != errno.EBUSY:
            raise
        # chính file này được mount riêng: không đổi tên đè được
        with os.fdopen(os.open(path, os.O_WRONLY | os.O_TRUNC | os.O_NOFOLLOW), "wb") as f:
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
        return
    try:
        dfd = os.open(folder or ".", os.O_RDONLY)
        try:
            os.fsync(dfd)
        finally:
            os.close(dfd)
    except OSError:
        pass
