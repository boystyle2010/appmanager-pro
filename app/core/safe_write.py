"""
Ghi file compose an toàn (FIX-46). Chỉ dùng thư viện chuẩn: container phụ tự cập nhật cũng dùng module này.

Ghi ra file tạm cùng thư mục -> fsync -> đổi tên, giữ quyền và chủ của file cũ: mất điện / hết dung lượng giữa chừng thì
file cũ còn nguyên. File đích là symlink thì từ chối: thư mục app thường được mount vào container, container đó có thể
trỏ docker-compose.yml sang file của app khác. Thư mục chứa file cũng có thể bị thay bằng symlink như vậy (xem _check_folder).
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


def _within(path: str, folder: str) -> bool:
    return path == folder or path.startswith(folder.rstrip("/") + "/")


def _check_folder(path: str) -> None:
    """
    Từ chối khi một thư mục trên đường dẫn là symlink dẫn sang chỗ của app khác. Vẫn cho phép symlink người dùng tự đặt để
    chuyển dữ liệu sang ổ khác: cả /DATA, cả AppData, hoặc thư mục của riêng một app (AppData/<app> -> ổ khác).
    """
    folder = os.path.dirname(os.path.abspath(path))
    link = ""
    for env, default in (("APPDATA_DIR", "/DATA/AppData"), ("CASAOS_APPS_DIR", "/var/lib/casaos/apps")):
        root = os.path.abspath(os.getenv(env) or default)
        real = os.path.realpath(root)
        base = next((r for r in (root, real) if _within(folder, r)), "")
        if not base:
            continue
        cur = base
        for depth, part in enumerate(p for p in folder[len(base):].split("/") if p):
            cur = os.path.join(cur, part)
            if os.path.islink(cur) and (depth > 0 or _within(os.path.realpath(cur), real)):
                link = cur
                break
        break
    else:
        parent = os.path.realpath(os.path.dirname(folder))
        if os.path.islink(folder) and parent != "/" and _within(os.path.realpath(folder), parent):
            link = folder
    if link:
        raise OSError(f"{link} is a symbolic link to another folder; AppManager does not write through links. "
                      "Replace it with a real folder first")


def _write(path: str, text: str, replace_link: bool) -> None:
    _check_folder(path)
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
