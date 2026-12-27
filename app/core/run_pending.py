"""
Dấu "container cũ đang được giữ tạm" (FIX-43): <data>/run-pending/<tên app>.json, ghi TRƯỚC khi đổi tên container cũ
thành <tên>-amp-old / <tên>-pre-compose-<số>, xoá khi xong việc. Riêng cái tên không chứng minh container đó do
AppManager để lại: người dùng cũng đặt tên vậy được. Bản Go đọc / ghi cùng file này.
"""
from __future__ import annotations

import json
import logging
from pathlib import Path
from typing import Any, Optional

from app.core.database import DATA_DIR
from app.core.safe_write import write_over

logger = logging.getLogger(__name__)
PENDING_DIR = DATA_DIR / "run-pending"


def _path(name: str) -> Path:
    if not name or "/" in name or "\0" in name:
        raise ValueError("invalid container name")
    return PENDING_DIR / f"{name}.json"


def save(name: str, leftover: str, old_id: str, was_running: bool, kept: bool = False) -> None:
    """Lỗi -> người gọi phải dừng TRƯỚC khi đụng vào container."""
    if not old_id:
        raise ValueError("invalid container id")
    path = _path(name)
    path.parent.mkdir(parents=True, exist_ok=True)
    write_over(path, json.dumps({"name": name, "leftover": leftover, "old_id": old_id,
                                 "was_running": bool(was_running), "kept": kept}))


def load(name: str) -> Optional[dict[str, Any]]:
    try:
        p = json.loads(_path(name).read_text(encoding="utf-8"))
    except Exception:
        return None
    return p if isinstance(p, dict) and p.get("old_id") and p.get("name") == name else None


def clear(name: str) -> None:
    try:
        _path(name).unlink(missing_ok=True)
    except Exception:
        logger.exception("Cannot clear the pending marker of %s", name)


def names() -> list[str]:
    return sorted(p.stem for p in PENDING_DIR.glob("*.json"))


def clear_stale(client: Any, name: str, backup: str) -> None:
    """Xoá container giữ tạm của lần trước. Container trùng tên mà không phải của AppManager -> lỗi, không đụng vào."""
    import docker

    try:
        stale = client.containers.get(backup)
    except docker.errors.NotFound:
        return
    p = load(name)
    if not p or p["old_id"] != stale.id or p.get("leftover") != backup:
        raise RuntimeError(f"A container named {backup} already exists and was not left by AppManager. "
                           "Rename or remove it first; nothing was changed")
    try:
        stale.remove(force=True)
    except Exception as exc:
        raise RuntimeError(f"Cannot remove the leftover container {backup}: {exc}; nothing was changed") from exc
