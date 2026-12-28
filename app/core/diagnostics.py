"""Khối chữ chẩn đoán để dán vào báo lỗi (Cài đặt → Giới thiệu). DANH SÁCH TRƯỜNG CỐ ĐỊNH: chỉ thêm trường khi chắc nó
không bao giờ chứa Token, cài đặt, biến môi trường, compose, đường dẫn hay câu lỗi. Bản Go: go/internal/httpapi/diagnostics.go."""
import os
import platform
import re
import time
from pathlib import Path

from app.core.database import DATA_DIR, get_setting, get_update_history

_STARTED = time.monotonic()
_STATUSES = ("success", "failed", "rolled_back")
_SELF_FILES = ("job", "progress", "result", "leftover")


def _size(path: Path) -> str:
    try:
        return f"{path.stat().st_size / 1048576:.1f} MB"
    except OSError:
        return "none"


def _memory() -> str:
    try:
        m = re.search(r"^VmRSS:\s+(\d+) kB", Path("/proc/self/status").read_text(), re.M)
        return f"{int(m.group(1)) / 1024:.1f} MB" if m else "unknown"
    except OSError:
        return "unknown"


def _containers() -> tuple[str, str]:
    """(số container cũ còn sót, số container phụ của lần tự cập nhật)."""
    try:
        from app.core.docker_client import get_docker_client

        rows = get_docker_client().api.containers(all=True)
    except Exception:
        return "unknown", "unknown"
    old = sum(any(n.endswith("-amp-old") and n.count("/") == 1 for n in r.get("Names") or []) for r in rows)
    helpers = sum((r.get("Labels") or {}).get("appmanager-pro.helper") == "self-update" for r in rows)
    return str(old), str(helpers)


def text(version: str, build: str) -> str:
    up = int(time.monotonic() - _STARTED)
    old, helpers = _containers()
    yes = {True: "yes", False: "no"}
    lines = [
        "AppManager Pro diagnostics",
        f"version: {version}",
        f"build: {os.environ.get('AMP_GIT_SHA', '').strip() or build or 'unknown'}",
        f"runtime: python {platform.python_version()}",
        f"uptime: {up // 86400}d {up % 86400 // 3600}h {up % 3600 // 60}m",
        f"secrets sealed: {yes[get_setting('secrets_sealed', '') == '1']}",
        f"database: {_size(DATA_DIR / 'appmanager.db')}, WAL {_size(DATA_DIR / 'appmanager.db-wal')}",
        f"memory: {_memory()}",
        f"leftover -amp-old containers: {old}",
        f"self-update helper containers: {helpers}",
        "self-update files: " + ", ".join(f"{f} {yes[(DATA_DIR / f'self-update-{f}.json').exists()]}" for f in _SELF_FILES),
        "last updates (newest first):",
    ]
    rows = get_update_history(10)
    for r in rows:
        name = re.sub(r"[^A-Za-z0-9_.-]", "?", str(r["container_name"] or ""))[:64]
        lines.append(f"- {name}: {r['status'] if r['status'] in _STATUSES else 'other'}")
    if not rows:
        lines.append("- none")
    return "\n".join(lines) + "\n"
