"""
Việc chạy nền cho API (token / tự động hoá): cập nhật 1 app hoặc cập nhật tất cả.

Giao diện web dùng WebSocket để xem log trực tiếp; script / Home Assistant gọi HTTP nên cần
"bắt đầu việc -> trả mã việc ngay -> hỏi lại trạng thái". Việc chỉ giữ trong bộ nhớ (50 việc gần nhất);
kết quả lâu dài vẫn nằm trong Lịch sử cập nhật như mọi lần cập nhật khác.
"""
from __future__ import annotations

import asyncio
import re
import secrets
import time
from typing import Any, Awaitable, Callable, Optional

MAX_JOBS = 50
MAX_LOG = 200_000
_JOBS: dict[str, dict[str, Any]] = {}
_TASKS: set[asyncio.Task] = set()


_WINDOW = re.compile(r"Checking the new container[^\n]*? for (\d+)s")
_LAYER = ("Pull complete", "Pulled", "Already exists", "Download complete")


def _progress(j: dict[str, Any]) -> dict[str, Any]:
    """Bước + phần trăm của việc cập nhật (cho thanh tiến trình của Home OS / script).

    Đọc từ log của chính việc: sao lưu → tải image → tạo lại → kiểm tra sức khoẻ (theo thời gian
    của cửa sổ kiểm tra) → (quay về bản cũ) → xong. Phần trăm chỉ tăng.
    """
    if j["kind"] != "update":
        return {}
    if j["status"] == "success":
        return {"stage": "done", "percent": 100}
    log = j["log"]
    stage, pct = "start", 4
    i = log.rfind("Backing up")
    if i >= 0:
        stage, pct = "backup", (18 if "archive" in log[i:] else 10)
    pull = max(log.rfind(k) for k in ("$ docker compose pull", "$ docker pull", "Pulling "))
    if pull >= 0:
        layers = sum(log.count(k, pull) for k in _LAYER)
        stage, pct = "pull", 22 + min(33, layers * 3)
    if max(log.rfind(k) for k in ("$ docker compose up", "==> Creating ", "==> Stopping ")) > pull:
        stage, pct = "recreate", 60
    h = log.rfind("Checking the new container")
    if h >= 0:
        m = _WINDOW.search(log, h)
        window = int(m.group(1)) if m else 30
        since = j.setdefault("_health_at", time.time())
        stage, pct = "health", 70 + int(min(1.0, (time.time() - since) / max(1, window)) * 24)
    if "Helper launched" in log:
        stage, pct = "self", 55
    if "Rolling back" in log or "Rolled back" in log:
        stage, pct = "rollback", max(pct, 85)
    elif "Refreshing update status" in log:
        stage, pct = "finish", 97
    if j["status"] == "failed" and stage != "rollback":
        stage = "failed"
    pct = max(pct, j.get("_pct", 0))
    j["_pct"] = pct
    return {"stage": stage, "percent": pct}


def _public(j: dict[str, Any], log: bool = False) -> dict[str, Any]:
    out = {k: v for k, v in j.items() if k != "log" and not k.startswith("_")}
    prog = _progress(j)
    if prog:
        out["progress"] = prog
    if log:
        out["log"] = j["log"]
    return out


def get(job_id: str, log: bool = True) -> Optional[dict[str, Any]]:
    j = _JOBS.get(job_id)
    return _public(j, log) if j else None


def recent(limit: int = 20) -> list[dict[str, Any]]:
    return [_public(j) for j in sorted(_JOBS.values(), key=lambda x: x["started"], reverse=True)[:limit]]


def running(kind: str, target: str = "") -> Optional[dict[str, Any]]:
    return next((_public(j) for j in _JOBS.values() if j["status"] == "running" and j["kind"] == kind
                 and j["target"] == target), None)


def start(kind: str, target: str, user: str, runner: Callable[[Callable[[str], Awaitable[None]]], Awaitable[dict]]) -> dict:
    """runner(append_log) chạy việc và trả dict kết quả (ok, ...)."""
    if len(_JOBS) >= MAX_JOBS:
        for old in sorted((j for j in _JOBS.values() if j["status"] != "running"), key=lambda x: x["started"])[: len(_JOBS) - MAX_JOBS + 1]:
            _JOBS.pop(old["id"], None)
    job = {"id": secrets.token_hex(6), "kind": kind, "target": target, "user": user, "status": "running",
           "started": time.time(), "finished": 0, "result": {}, "log": ""}
    _JOBS[job["id"]] = job

    async def append(text: str) -> None:
        if "__SELF_UPDATE_RELOAD__" in text:
            return
        job["log"] = (job["log"] + text)[-MAX_LOG:]

    async def main() -> None:
        try:
            res = await runner(append) or {}
            job["result"] = {k: v for k, v in res.items() if isinstance(v, (str, int, float, bool, type(None)))}
            job["status"] = "success" if res.get("ok") else "failed"
        except Exception as exc:  # việc nền không được làm sập server
            job["status"] = "failed"
            job["result"] = {"error": str(exc)[:300]}
            await append(f"\n[ERROR] {exc}\n")
        finally:
            job["finished"] = time.time()

    task = asyncio.get_running_loop().create_task(main())
    _TASKS.add(task)
    task.add_done_callback(_TASKS.discard)
    return _public(job)
