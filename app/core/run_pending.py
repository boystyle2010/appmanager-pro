"""
Dấu "container cũ đang được giữ tạm" (FIX-43): <data>/run-pending/<tên app>.json, ghi TRƯỚC khi đổi tên container cũ
thành <tên>-amp-old / <tên>-pre-compose-<số>, xoá khi xong việc. Riêng cái tên không chứng minh container đó do
AppManager để lại: người dùng cũng đặt tên vậy được. Bản Go đọc / ghi cùng file này.
"""
from __future__ import annotations

import json
import logging
import threading
from contextlib import contextmanager
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Iterator, Optional

from app.core.database import DATA_DIR
from app.core.safe_write import write_over

logger = logging.getLogger(__name__)
PENDING_DIR = DATA_DIR / "run-pending"


def _path(name: str) -> Path:
    if not name or "/" in name or "\0" in name:
        raise ValueError("invalid container name")
    return PENDING_DIR / f"{name}.json"


def save(name: str, leftover: str, old_id: str, was_running: bool, kept: bool = False, done: bool = False) -> None:
    """
    Lỗi -> người gọi phải dừng TRƯỚC khi đụng vào container.
    kept: đã xong, cố ý giữ container cũ (tắt tự trả lại) -> không bao giờ tự xoá / tự trả lại.
    done: bản mới đã chạy ổn, chỉ còn xoá container cũ -> không trả lại nữa.
    """
    if not old_id:
        raise ValueError("invalid container id")
    path = _path(name)
    path.parent.mkdir(parents=True, exist_ok=True)
    write_over(path, json.dumps({"name": name, "leftover": leftover, "old_id": old_id,
                                 "was_running": bool(was_running), "kept": kept, "done": done}))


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


def container_state(attrs: dict[str, Any], startup: bool = True, was_running: bool = True) -> str:
    """
    Container MỚI đã chắc chắn chạy được chưa: "ok" / "bad" / "wait" (chưa kết luận được: healthcheck chưa báo, vừa chạy,
    mới khởi động lại vài lần) / "stopped" (người dùng tắt lúc còn đang chờ).
    startup=False: lần xem lại định kỳ, không phải lúc AppManager khởi động sau sự cố.
    was_running=False: app vốn đang dừng nên bản mới được tạo mà chưa chạy lần nào -> "stopped", không phải "bad".
    """
    st = attrs.get("State") or {}
    health = (st.get("Health") or {}).get("Status") or ""
    if health == "unhealthy" and st.get("Running"):
        return "bad"
    restarts = attrs.get("RestartCount") or 0
    if st.get("Restarting"):
        return "bad" if restarts >= MAX_RESTARTS else "wait"
    if st.get("Running"):
        if health == "healthy":
            return "ok"
        if health == "starting":
            return "wait"
        if _age(st.get("StartedAt") or "") >= SETTLE_SECONDS:
            return "ok"
        return "bad" if restarts >= MAX_RESTARTS else "wait"
    if not startup and not was_running and st.get("Status") == "created":
        return "stopped"
    if not startup and st.get("Status") == "exited" and st.get("ExitCode") in (0, 137, 143) and not st.get("OOMKilled"):
        return "stopped"
    return "bad"


def unproven(attrs: dict[str, Any], old_id: str, was_running: bool) -> str:
    """Vì sao CHƯA được xoá container cũ, dù lượt kiểm tra vừa báo bản mới ổn. "" = bản mới chắc chắn còn đó và chạy được."""
    st = attrs.get("State") or {}
    health = (st.get("Health") or {}).get("Status") or ""
    if not attrs.get("Id") or attrs["Id"] == old_id:
        return "the new container is not there"
    if health == "starting" and st.get("Running"):
        return "its healthcheck has not reported yet"
    if health == "unhealthy" and st.get("Running"):
        return "its healthcheck reports unhealthy"
    if st.get("Restarting") or st.get("Dead"):
        return f"its state is {st.get('Status')}"
    if st.get("Running") or (not was_running and st.get("Status") == "created"):
        return ""
    return f"its state is {st.get('Status') or 'unknown'}"


SETTLE_SECONDS = 25  # không có healthcheck: chạy liền ngần này giây mới coi là ổn
MAX_RESTARTS = 5


def _age(started: str) -> float:
    try:
        at = datetime.fromisoformat(started[:19]).replace(tzinfo=timezone.utc)
        return (datetime.now(timezone.utc) - at).total_seconds()
    except ValueError:
        return float("inf")  # không biết


_WORKING: set[str] = set()
_WORK_LOCK = threading.Lock()


@contextmanager
def working(name: str) -> Iterator[bool]:
    """Giữ app trong lúc tạo lại / phục hồi container của nó. False = nơi khác đang làm với app này, không được đụng vào."""
    with _WORK_LOCK:
        free = name not in _WORKING
        _WORKING.add(name)
    try:
        yield free
    finally:
        if free:
            with _WORK_LOCK:
                _WORKING.discard(name)


BUSY = "This app is being changed or recovered right now, try again in a moment; nothing was changed"


def set_aside(old: Any, name: str) -> str:
    """Container cũ không còn dùng để trả lại: KHÔNG xoá, đổi sang tên thường để hiện trong danh sách app."""
    kept = f"{name}-kept-{old.id[:8]}"
    old.rename(kept)
    clear(name)
    return f"the earlier container of {name} is now called {kept}; it is stopped, not deleted"


def release_uninstalled(client: Any, name: str) -> str:
    """App vừa được gỡ mà AppManager còn giữ container cũ của nó -> set_aside. "" = không có."""
    p = load(name)
    if not p:
        return ""
    try:
        old = client.containers.get(p["old_id"])
        if old.name == p.get("leftover"):
            return set_aside(old, name)
    except Exception as exc:
        logger.warning("Cannot rename the container kept for %s: %s", name, exc)
    return ""


def clear_stale(client: Any, name: str, backup: str) -> str:
    """
    Dọn container giữ tạm của lần trước để lấy lại tên `backup`; trả câu nhật ký ("" = không có gì).
    Container trùng tên mà không phải của AppManager -> lỗi, không đụng vào. Bản cũ được cố ý giữ lại, hoặc bản hiện tại
    chưa chắc chạy được -> KHÔNG xoá, chỉ đổi sang tên thường (hiện trong danh sách app để người dùng tự quyết định).
    """
    import docker

    try:
        stale = client.containers.get(backup)
    except docker.errors.NotFound:
        return ""
    p = load(name)
    if not p or p["old_id"] != stale.id or p.get("leftover") != backup:
        raise RuntimeError(f"A container named {backup} already exists and was not left by AppManager. "
                           "Rename or remove it first; nothing was changed")
    try:
        state = container_state(client.containers.get(name).attrs or {})
    except docker.errors.NotFound:
        state = "bad"
    try:
        if p.get("done") or (state == "ok" and not p.get("kept")):
            stale.remove(force=True)
            clear(name)
            return f"==> Removed the leftover container {backup}\n"
        return f"==> {set_aside(stale, name)}\n"
    except Exception as exc:
        raise RuntimeError(f"Cannot move the leftover container {backup} away: {exc}; nothing was changed") from exc
