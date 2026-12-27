"""
Xoá dữ liệu khi gỡ app (FIX-45): chỉ xoá thư mục thật sự của riêng app, không đụng thư mục app khác đang dùng hay ổ đĩa
được mount bên trong, và chỉ báo "đã xoá" khi đã xoá được.
"""
from __future__ import annotations

import os
import re
import shutil
from pathlib import Path
from typing import Any, Callable


def _within(path: str, folder: str) -> bool:
    return path == folder or path.startswith(folder.rstrip("/") + "/")


def _binds(name: str) -> list[str]:
    from app.core.docker_client import get_docker_client

    try:
        mounts = get_docker_client().containers.get(name).attrs.get("Mounts") or []
    except Exception:
        return []
    return [m.get("Source") or "" for m in mounts if m.get("Type") == "bind" and m.get("Source")]


def targets(app: dict[str, Any]) -> list[str]:
    """
    Thư mục AppData suy từ mount đầu tiên có thể là thư mục chung (vd /DATA/AppData/media): chỉ xoá cả thư mục khi nó
    mang tên app / chứa file compose của app / được mount nguyên; còn lại chỉ xoá đúng các thư mục con mà app mount.
    """
    if not app.get("appdata_path"):
        return []
    folder = os.path.normpath(app["appdata_path"])
    base = os.path.basename(folder).lower()
    if base in {str(app.get("name") or "").lower(), str(app.get("project") or "").lower()} - {""}:
        return [folder]
    if app.get("compose_path") and _within(os.path.dirname(app["compose_path"]), folder):
        return [folder]
    real = os.path.realpath(folder)
    out: list[str] = []
    for src in sorted(os.path.realpath(b) for b in _binds(app["name"])):
        if src == real:
            return [folder]
        if _within(src, real) and not (out and _within(src, out[-1])):  # bỏ thư mục nằm trong thư mục đã có
            out.append(src)
    return out


def users(paths: list[str], exclude: str, folder_users: Callable[[str, str], list[str]]) -> list[str]:
    return list(dict.fromkeys(u for p in paths for u in folder_users(p, exclude)))


def remove(app: dict[str, Any], paths: list[str], folder_users: Callable[[str, str], list[str]],
           is_safe: Callable[[str], bool]) -> list[str]:
    """Trả các dòng nhật ký đúng với việc đã làm. `paths` = targets(app) lấy TRƯỚC khi gỡ container."""
    if not paths:
        return [f"Skipped AppData deletion: {app['appdata_path']} is not a folder of this app only"]
    try:
        used = users(paths, app["name"], folder_users)
    except Exception as exc:
        return [f"Kept the AppData folder: cannot check whether other apps use it ({exc})"]
    if used:
        return [f"Kept the AppData folder because it is also used by {', '.join(used)}: {', '.join(paths)}"]
    logs = []
    for p in paths:
        if not is_safe(p) or os.path.islink(p) or not os.path.isdir(p):
            logs.append(f"Skipped AppData deletion (unsafe or missing path): {p}")
            continue
        logs.append(delete_folder(p, "Deleted AppData folder", "AppData folder"))
    top = os.path.normpath(app["appdata_path"])
    if paths != [top]:
        for p in paths:  # thư mục cha còn trống thì dọn luôn (rmdir không xoá thư mục có nội dung)
            d = os.path.dirname(p)
            while _within(d, os.path.realpath(top)) and is_safe(d):
                try:
                    os.rmdir(d)
                except OSError:
                    break
                d = os.path.dirname(d)
    return logs


def delete_folder(folder: str, done: str, what: str) -> str:
    """Không đi qua ổ đĩa / thư mục khác được mount bên trong."""
    try:
        mounts = mounts_under(folder)
    except OSError as exc:
        return f"Kept the {what}: cannot check for mounted folders inside it ({exc})"
    if mounts:
        return f"Kept the {what} because another disk or folder is mounted there ({', '.join(mounts)}): {folder}"
    try:
        shutil.rmtree(folder)
    except OSError as exc:
        return f"[ERROR] Could not delete the {what} completely: {exc}"
    return f"{done}: {folder}"


def mounts_under(folder: str, table: str = "/proc/self/mountinfo") -> list[str]:
    try:
        text = Path(table).read_text(encoding="utf-8", errors="surrogateescape")
    except FileNotFoundError:  # không phải Linux (chạy thử)
        return []
    out = []
    names = {os.path.normpath(folder), os.path.realpath(folder)}
    for line in text.splitlines():
        parts = line.split(" ")
        if len(parts) > 4:
            point = re.sub(r"\\([0-7]{3})", lambda m: chr(int(m.group(1), 8)), parts[4])
            if any(_within(point, n) for n in names):
                out.append(point)
    return out
