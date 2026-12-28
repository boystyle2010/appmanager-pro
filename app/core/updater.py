import asyncio
import contextvars
import io
import os
import threading
import json
import logging
import time
from pathlib import Path
from typing import Any, Awaitable, Callable, Optional

from ruamel.yaml import YAML

from app.core.database import (
    DATA_DIR,
    add_update_history,
    attach_update_log,
    get_last_update_history_id,
    get_setting,
)
from app.core import yaml_safe
from app.core.safe_write import write_over, write_text
from app.core.compose_snapshot import rollback_compose_text, save_good
from app.core.docker_client import (
    GENERIC_VERSIONS,
    ComposeFilesError,
    check_compose_files,
    compose_cmd,
    get_app_by_name,
    get_docker_client,
    list_all_apps,
)
from app.core.registry_checker import check_one_app_by_name

LogCallback = Callable[[str], Awaitable[None]]
EventCallback = Callable[[dict[str, Any]], Awaitable[None]]


def _final_version(running: str, target: str, tag: str = "") -> str:
    """Phiên bản ghi vào Lịch sử / thông báo sau khi cập nhật. Image chạy tag kênh (beta, latest…) không có nhãn phiên bản
    thì `running` chỉ là tên tag -> dùng phiên bản thật đã tra được trên registry (vd "Updated to beta" -> "0.148.9")."""
    import re as _re

    v = (running or "").strip()
    generic = v.lower() in GENERIC_VERSIONS or (tag and v.lower() == tag.lower()) or not _re.search(r"\d", v)
    if generic and target and _re.search(r"\d", target):
        return target
    return v or target


async def _run_cmd_stream(
    cmd: list[str], cwd: str, send_log: LogCallback
) -> int:
    from app.core.run_manager import AUTH_HINT, needs_login

    proc = await asyncio.create_subprocess_exec(
        *cmd,
        cwd=cwd,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.STDOUT,
    )
    assert proc.stdout is not None
    out: list[str] = []
    while True:
        line = await proc.stdout.readline()
        if not line:
            break
        text = line.decode("utf-8", errors="replace")
        out.append(text)
        await send_log(text)
    rc = await proc.wait()
    if rc != 0 and needs_login("".join(out)):
        await send_log(AUTH_HINT)
    return rc


def _prune_old_image_sync(old_image_id: str, new_image_id: str) -> str:
    if not old_image_id or old_image_id == new_image_id:
        return ""
    from app.core.docker_client import image_users_sync

    try:
        users = image_users_sync(old_image_id)
        if users:  # giải thích vì sao image cũ còn lại trên ổ đĩa
            return (f"Old image {old_image_id[:19]} kept: still used by "
                    + ", ".join(f"{u['name']} ({u['status']})" for u in users))
        client = get_docker_client()
        client.images.remove(image=old_image_id, force=False)
        return f"Removed unused old image {old_image_id[:19]}"
    except Exception:
        return ""


def _split_image_ref(ref: str) -> tuple[str, str]:
    """'ghcr.io/a/b:tag' -> ('ghcr.io/a/b', 'tag'); không có tag -> 'latest'. Digest (@sha256) -> ('', '')."""
    if not ref or "@" in ref:
        return "", ""
    last = ref.rsplit("/", 1)[-1]
    if ":" in last:
        repo, tag = ref.rsplit(":", 1)
        return repo, tag
    return ref, "latest"


def _probe_container_sync(name: str) -> dict[str, Any]:
    client = get_docker_client()
    c = client.containers.get(name)
    c.reload()
    st = c.attrs.get("State", {}) or {}
    health = ((st.get("Health") or {}).get("Status")) or ""
    hc = (c.attrs.get("Config") or {}).get("Healthcheck") or {}
    test = hc.get("Test") or []
    has_hc = bool(test) and test[0] != "NONE"
    return {
        "id": c.id,
        "status": st.get("Status", ""),
        "restarting": bool(st.get("Restarting")),
        "exit_code": st.get("ExitCode", 0),
        "restart_count": c.attrs.get("RestartCount", 0) or 0,
        "health": health,
        "hc_limit": _healthcheck_limit(hc) if has_hc else 0,
    }


HEALTH_MAX_WAIT = 600  # app có start_period dài: chờ đúng theo healthcheck của nó, không coi "đang chạy" là đạt


def _healthcheck_limit(hc: dict[str, Any]) -> int:
    """Thời gian tối đa (giây) để healthcheck kịp báo healthy: start_period + (retries + 1) lần kiểm tra
    (mặc định Docker: interval 30 s, retries 3), tối đa HEALTH_MAX_WAIT."""
    ns = 1_000_000_000
    interval = (hc.get("Interval") or 30 * ns) / ns
    start = (hc.get("StartPeriod") or 0) / ns
    retries = hc.get("Retries") or 3
    return int(min(HEALTH_MAX_WAIT, max(10, start + interval * (retries + 1) + 5)))


# Báo tiến trình kiểm tra cho giao diện: callback(waited, total, waiting_healthcheck) — đặt bằng ContextVar để
# không phải truyền qua mọi hàm (cập nhật / docker run / sửa compose dùng chung _wait_healthy).
HEALTH_PROGRESS: "contextvars.ContextVar[Optional[Callable[[int, int, bool], None]]]" = contextvars.ContextVar(
    "amp_health_progress", default=None)


def _judge(info: dict[str, Any], base_count: int) -> Optional[tuple[bool, str]]:
    """Kết luận ngay từ một lần đo, hoặc None = chưa kết luận được."""
    if info["health"] == "unhealthy":
        return False, "Healthcheck reports unhealthy"
    if info["restarting"] or info["restart_count"] > base_count:
        return False, f"Container keeps restarting (count={info['restart_count']})"
    if info["status"] in ("exited", "dead"):
        if info["exit_code"] == 0:
            return True, "Container finished with exit code 0"
        return False, f"Container exited with code {info['exit_code']}"
    return None


async def _wait_healthy(
    name: str, send_log: LogCallback, window: int, baseline: Optional[dict] = None, max_wait: int = HEALTH_MAX_WAIT
) -> tuple[bool, str]:
    """
    Theo dõi container mới trong `window` giây. Coi là hỏng nếu: thoát với mã lỗi, đang restart liên tục,
    RestartCount tăng, hoặc healthcheck báo unhealthy. Có healthcheck 'healthy' thì kết luận ngay.
    Container có healthcheck mà hết `window` vẫn 'starting' -> đợi tiếp tới khi healthcheck kịp kết luận
    (start_period + vài lần kiểm tra, tối đa max_wait giây) thay vì coi "đang chạy" là đạt.
    """
    progress = HEALTH_PROGRESS.get()
    waited = 0
    last = ""
    limit = window
    while True:
        try:
            info = await asyncio.to_thread(_probe_container_sync, name)
        except Exception as exc:
            return False, f"Container not found after update ({exc})"
        last = info["status"]
        # Chỉ tính các lần restart xảy ra SAU khi cập nhật (container cũ có thể đã từng restart từ trước)
        base_count = baseline["restart_count"] if baseline and baseline.get("id") == info["id"] else 0
        verdict = _judge(info, base_count)
        if verdict:
            return verdict
        if info["health"] == "healthy":
            return True, "Healthcheck is healthy"
        waiting_hc = info["health"] == "starting" and info["hc_limit"] > 0
        if waiting_hc:
            limit = max(window, min(max_wait, info["hc_limit"]))
        if progress:
            try:
                progress(waited, limit, waiting_hc)
            except Exception:
                pass
        if waited >= limit:
            break
        step = min(3, limit - waited)
        await asyncio.sleep(step)
        waited += step
    if last == "running" and info["health"] == "starting":
        # hết max_wait mà healthcheck chưa kết luận -> đang chạy là đạt (docker run: container cũ còn được giữ, xem finish_old)
        return True, f"Running after {waited}s (healthcheck has not reported yet)"
    return (last == "running"), (f"Status after {waited}s: {last}")


def _diagnostics_sync(name: str, tail: int = 60) -> str:
    """Kết quả healthcheck gần nhất + log cuối của container — lưu lại trước khi rollback xoá mất nó."""
    client = get_docker_client()
    c = client.containers.get(name)
    c.reload()
    st = c.attrs.get("State", {}) or {}
    out = [
        f"--- Container state: status={st.get('Status')} exit_code={st.get('ExitCode')} "
        f"restarts={c.attrs.get('RestartCount', 0)} error={st.get('Error') or '-'}"
    ]
    for entry in ((st.get("Health") or {}).get("Log") or [])[-3:]:
        msg = str(entry.get("Output") or "").strip() or "(no output)"
        out.append(f"--- Healthcheck exit {entry.get('ExitCode')}: {msg[:500]}")
    try:
        logs = c.logs(tail=tail, timestamps=False).decode("utf-8", errors="replace").rstrip()
    except Exception as exc:
        logs = f"(cannot read logs: {exc})"
    out.append(f"--- Last {tail} log lines of {name}:")
    out.append(logs or "(empty)")
    return "\n".join(out) + "\n"


async def _send_diagnostics(name: str, send_log: LogCallback) -> None:
    try:
        text = await asyncio.to_thread(_diagnostics_sync, name)
    except Exception as exc:
        text = f"--- Cannot collect diagnostics: {exc}\n"
    await send_log("\n" + text)


def _retag_image_sync(old_image_id: str, image_ref: str) -> str:
    repo, tag = _split_image_ref(image_ref)
    if not repo:
        return "Image is pinned by digest; cannot retag"
    client = get_docker_client()
    img = client.images.get(old_image_id)
    img.tag(repo, tag=tag)
    return ""


async def _rollback_to_previous(
    *,
    compose_path: str,
    compose_dir: str,
    service: str,
    container_name: str,
    image_ref: str,
    old_image_id: str,
    rollback_compose: str,
    send_log: LogCallback,
    window: int,
    data_backup: str = "",
    base: Optional[list[str]] = None,
) -> tuple[bool, str]:
    """
    Quay về bản trước cập nhật, đụng tới dữ liệu ÍT NHẤT có thể:
      1. Trả docker-compose.yml chạy tốt + image cũ, GIỮ NGUYÊN dữ liệu (cài đặt, log hiện tại) -> kiểm tra.
         Lỗi cập nhật gần như luôn nằm ở image / compose, dữ liệu vẫn còn nguyên.
      2. Chỉ khi bản cũ vẫn không chạy được (bản mới đã đổi dữ liệu) mới khôi phục cấu hình từ bản sao lưu
         trước cập nhật (log hiện tại được giữ) rồi kiểm tra lại.
    """
    await send_log("\n==> New version is unhealthy. Rolling back to the previous version (app data is kept)...\n")
    compose_changed = False
    try:
        if Path(compose_path).read_text(encoding="utf-8") != rollback_compose:
            await asyncio.to_thread(write_text, compose_path, rollback_compose)
            compose_changed = True
            await send_log("==> docker-compose.yml restored to the previous working version.\n")
    except Exception as exc:
        await send_log(f"[ERROR] Cannot restore docker-compose.yml: {exc}\n")
    if old_image_id:
        try:
            err = await asyncio.to_thread(_retag_image_sync, old_image_id, image_ref)
        except Exception as exc:
            err = str(exc)
        if err:
            await send_log(f"[WARN] Cannot re-tag previous image: {err}\n")
            if not compose_changed and not data_backup:
                return False, f"Cannot restore previous image: {err}"
        else:
            await send_log(f"==> Previous image {old_image_id[:19]} re-tagged as {image_ref}\n")
    elif not compose_changed and not data_backup:
        return False, "Previous image is unknown"

    # base: lệnh đã dựng lúc bắt đầu cập nhật. Dựng lại ở đây có thể ra một file nếu danh sách app vừa được đọc lại
    base = base or compose_cmd(compose_path, container_name)
    cmd = [*base, "up", "-d", "--force-recreate", "--no-deps"]
    if service:
        cmd.append(service)

    async def recreate_and_check() -> tuple[bool, str]:
        try:
            check_compose_files(base, container_name)
        except ComposeFilesError as exc:
            return False, f"Rollback was not started: {exc}"
        await send_log(f"$ {' '.join(cmd)}\n")
        rc = await _run_cmd_stream(cmd, compose_dir, send_log)
        if rc != 0:
            return False, f"Rollback up failed (exit {rc})"
        return await _wait_healthy(container_name, send_log, window)

    ok, reason = await recreate_and_check()
    if ok:
        await send_log("==> Previous version is running with the current app data (nothing was restored).\n")
        return ok, reason
    await send_log(f"==> Previous version does not start with the current data: {reason}\n")
    await _send_diagnostics(container_name, send_log)
    if not data_backup:
        return ok, reason

    # Bước 2: bản mới có thể đã đổi dữ liệu -> trả cấu hình về bản sao lưu ngay trước cập nhật
    from app.core.app_backup import restore_backup

    await send_log(f"==> Restoring the app configuration backed up before the update ({data_backup})...\n")
    try:
        res = await asyncio.to_thread(restore_backup, container_name, data_backup, start=False, restore_version=False)
    except Exception as exc:
        res = {"ok": False, "error": str(exc)}
    if not res.get("ok"):
        await send_log(f"[ERROR] Configuration restore failed: {res.get('error')}\n")
        return False, f"{reason}; configuration restore failed"
    await send_log(f"==> {res.get('message')}\n")
    ok, reason = await recreate_and_check()
    if not ok:
        await send_log(f"==> Previous version is not healthy either: {reason}\n")
        await _send_diagnostics(container_name, send_log)
    return ok, reason


_RECOVERED = False  # đã phục hồi xong một lượt kể từ khi AppManager khởi động


def recover_and_record() -> None:
    """
    Phục hồi container bị cắt ngang lúc cập nhật / sửa + ghi Lịch sử. Gọi khi khởi động và mỗi phút (xem lại những app mà
    lần trước healthcheck của container mới chưa kết luận).
    """
    global _RECOVERED
    from app.core import run_pending
    from app.core.run_manager import recover_interrupted_sync

    startup = not _RECOVERED
    if not startup and not any(not (run_pending.load(n) or {"kept": True}).get("kept") for n in run_pending.names()):
        return
    busy = {n for n, lock in _UPDATE_LOCKS.items() if lock.locked()}
    if SELF_JOB_FILE.exists():  # container phụ đang cập nhật AppManager: nó tự lo container cũ / rollback
        try:
            busy.add(_own_container(get_docker_client()).name)
        except Exception:
            busy.add("appmanager-pro")
    lines = recover_interrupted_sync(busy, startup)
    _RECOVERED = True
    for line in lines:
        logger.warning("Recovery: %s", line)
        if not startup and "could not recover" in line:
            continue  # thử lại mỗi phút: không ghi Lịch sử mỗi lần
        name = line.split(":", 1)[0]
        add_update_history(name, name, "", "", "recovery", "rolled_back" if "restored" in line else "success", line[:300])


SELF_HELPER_NAME = "appmanager-pro-self-updater"
SELF_JOB_FILE = DATA_DIR / "self-update-job.json"
SELF_RESULT_FILE = DATA_DIR / "self-update-result.json"


def _own_container(client):
    import socket

    try:
        return client.containers.get(socket.gethostname())
    except Exception:
        return client.containers.get("appmanager-pro")


def _trigger_self_update_helper(
    compose_path: str,
    *,
    mode: str = "update",
    title: str = "AppManager Pro",
    from_version: str = "",
    to_version: str = "",
    compose_original: Optional[str] = None,
    history_mode: str = "manual",
    extra_job: Optional[dict] = None,
) -> None:
    """
    Chạy container phụ (bằng image hiện tại — bản đang chạy ổn) để cập nhật / tạo lại AppManager Pro,
    kiểm tra sức khoẻ bản mới và tự rollback nếu hỏng. Kết quả được ghi vào Lịch sử khi AppManager chạy lại.
    mode: "update" (pull + tạo lại) hoặc "recreate" (sau khi sửa compose).
    compose_original: nội dung compose trước khi đổi (để trả lại khi rollback); None = compose không đổi.
    """
    client = get_docker_client()
    try:
        client.containers.get(SELF_HELPER_NAME).remove(force=True)
    except Exception:
        pass
    collect_self_update_result()  # kết quả cũ chưa đọc (nếu có) -> ghi lại trước khi ghi đè

    own = _own_container(client)
    folders: set[str] = set()  # thư mục (đường dẫn host) container phụ cần: của mọi file compose + thư mục project
    base_cmd: list[str] = []
    if compose_path:
        try:
            get_app_by_name(own.name)  # cập nhật COMPOSE_SETS
        except Exception:
            logger.exception("Cannot list the compose files of AppManager")
        base_cmd = compose_cmd(compose_path, own.name)
        files = ((own.attrs.get("Config") or {}).get("Labels") or {}).get("com.docker.compose.project.config_files") or ""
        if "," in files and not Path(files).is_file() and base_cmd.count("-f") < 2:
            raise RuntimeError(f"AppManager runs from several compose files and not all of them can be read: {files}")
        folders = {str(Path(compose_path).parent)} | {str(Path(v).parent) for k, v in zip(base_cmd, base_cmd[1:]) if k == "-f"}
        folders |= {v for k, v in zip(base_cmd, base_cmd[1:]) if k == "--project-directory"}
    labels = (own.attrs.get("Config") or {}).get("Labels") or {}
    data_volume: dict[str, dict[str, str]] = {}
    for m in own.attrs.get("Mounts") or []:
        if m.get("Destination") == str(DATA_DIR):
            key = m.get("Name") if m.get("Type") == "volume" else m.get("Source")
            if key:
                data_volume = {key: {"bind": str(DATA_DIR), "mode": "rw"}}
    if not data_volume:
        raise RuntimeError(f"{DATA_DIR} is not mounted from the host; cannot run a safe self-update")

    try:
        window = max(90, min(300, int(get_setting("health_wait_seconds", "25")) * 4))
    except Exception:
        window = 120
    job = {
        "container": own.name,
        "service": labels.get("com.docker.compose.service") or "",
        "compose_path": compose_path,
        "compose_cmd": base_cmd,
        "compose_original": compose_original,
        "old_image_id": own.image.id,
        "old_container_id": own.id,
        "image_ref": (own.attrs.get("Config") or {}).get("Image") or "",
        "mode": mode,
        "history_mode": history_mode,
        "title": title,
        "from_version": from_version,
        "to_version": to_version,
        "window": window,
        "prune_old_image": get_setting("prune_old_images", "true").lower() == "true",
        "started": int(time.time()),
        **(extra_job or {}),
    }
    # Sao lưu database (cài đặt, tài khoản, lịch sử) — bản mới có thể đổi cấu trúc; rollback sẽ trả lại.
    import sqlite3

    from app.core.database import DB_PATH

    db_bak = DATA_DIR / "self-update-db.bak"
    src = sqlite3.connect(str(DB_PATH))
    dst = sqlite3.connect(str(db_bak))
    try:
        src.backup(dst)
    finally:
        dst.close()
        src.close()
    job["db_backup"] = db_bak.name
    job["db_name"] = DB_PATH.name
    SELF_JOB_FILE.write_text(json.dumps(job), encoding="utf-8")
    try:
        client.containers.run(
            image=own.image.id,  # image hiện tại: có Docker CLI + Compose + chính script phụ này
            command=["python", "-m", "app.self_update_helper"],
            working_dir="/app",
            environment={"APP_DATA_DIR": str(DATA_DIR),
                         # tài khoản registry của AppManager (image riêng tư) cho docker pull trong container phụ
                         **({"DOCKER_CONFIG": str(DATA_DIR / "docker-config")} if (DATA_DIR / "docker-config" / "config.json").exists() else {})},
            # Không tự xoá + on-failure: mất điện / Docker khởi động lại giữa chừng -> Docker chạy lại container phụ,
            # nó thấy việc dang dở và trả AppManager về trạng thái chạy được. Xong việc luôn thoát mã 0 (không lặp lại).
            restart_policy={"Name": "on-failure", "MaximumRetryCount": 5},
            detach=True,
            volumes={
                "/var/run/docker.sock": {"bind": "/var/run/docker.sock", "mode": "rw"},
                **{d: {"bind": d, "mode": "rw"} for d in sorted(folders)},
                **data_volume,
            },
            name=SELF_HELPER_NAME,
            labels={"appmanager-pro.helper": "self-update"},
        )
    except Exception:
        SELF_JOB_FILE.unlink(missing_ok=True)
        raise


def trigger_self_run(
    *, mode: str = "update", image_ref: str = "", yaml_text: str = "", from_version: str = "",
    to_version: str = "", history_mode: str = "manual",
) -> None:
    """
    AppManager chạy bằng `docker run`: dựng sẵn cấu hình container mới (image mới hoặc cấu hình đã sửa) rồi giao cho
    container phụ tạo lại AppManager (kiểm tra /login, hỏng thì chạy lại container cũ, cần thì trả database).
    """
    from app.core.run_manager import body_from_yaml, build_create_config

    client = get_docker_client()
    own = _own_container(client)
    attrs = own.attrs or {}
    try:
        img_cfg = client.images.get(attrs.get("Image")).attrs.get("Config") or {}
    except Exception:
        img_cfg = {}
    if yaml_text:
        built = body_from_yaml(attrs, img_cfg, yaml_text, own.name)
    else:
        built = build_create_config(attrs, img_cfg, image_ref or (attrs.get("Config") or {}).get("Image") or "")
    host = built["body"].get("HostConfig") or {}
    targets = {b.split(":")[1] for b in (host.get("Binds") or []) if ":" in b} | {m.get("Target") for m in (host.get("Mounts") or [])}
    if str(DATA_DIR) not in targets:
        raise ValueError(f"The new settings would remove AppManager's data folder ({DATA_DIR}); not applied")
    if not any(t in targets for t in ("/var/run/docker.sock", "/run/docker.sock")):
        raise ValueError("The new settings would remove the Docker socket; not applied")
    _trigger_self_update_helper(
        "", mode="update" if mode == "update" else "recreate", title="AppManager Pro", from_version=from_version,
        to_version=to_version, history_mode=history_mode,
        extra_job={"run_body": built["body"], "run_extra_networks": built["extra_networks"],
                   "run_image_ref": built["body"].get("Image") or ""},
    )


def collect_self_update_result() -> None:
    """Ghi kết quả tự cập nhật (do container phụ để lại) vào Lịch sử. Gọi lúc khởi động và mỗi phút."""
    with _COLLECT_LOCK:
        _collect_self_update_result_locked()


_COLLECT_LOCK = threading.Lock()


def _remove_finished_helper() -> None:
    try:
        h = get_docker_client().containers.get(SELF_HELPER_NAME)
        if h.status in ("exited", "dead", "created"):
            h.remove(force=True)
    except Exception:
        pass


def _collect_self_update_result_locked() -> None:
    try:
        if SELF_RESULT_FILE.exists():
            # Nhận file kết quả bằng đổi tên (nguyên tử): nhiều nơi gọi cùng lúc cũng chỉ ghi Lịch sử MỘT lần
            claimed = SELF_RESULT_FILE.with_name(f"{SELF_RESULT_FILE.name}.{os.getpid()}.claimed")
            try:
                os.replace(SELF_RESULT_FILE, claimed)
            except FileNotFoundError:
                return
            res = json.loads(claimed.read_text(encoding="utf-8"))
            claimed.unlink(missing_ok=True)
            before = get_last_update_history_id()
            add_update_history(
                res.get("container") or "appmanager-pro", res.get("title") or "AppManager Pro",
                res.get("from_version") or "", res.get("to_version") or "",
                res.get("history_mode") or "manual", res.get("status") or "failed", (res.get("message") or "")[:300],
            )
            attach_update_log(res.get("container") or "appmanager-pro", before, res.get("log") or "")
            _remove_finished_helper()
            return
        if SELF_JOB_FILE.exists():
            job = json.loads(SELF_JOB_FILE.read_text(encoding="utf-8"))
            if time.time() - int(job.get("started") or 0) < 20 * 60:
                return  # container phụ có thể vẫn đang chạy
            try:
                get_docker_client().containers.get(SELF_HELPER_NAME)
                return
            except Exception:
                pass
            add_update_history(
                job.get("container") or "appmanager-pro", job.get("title") or "AppManager Pro",
                job.get("from_version") or "", job.get("to_version") or "", job.get("history_mode") or "manual",
                "failed", "Self-update helper stopped without reporting a result",
            )
            SELF_JOB_FILE.unlink(missing_ok=True)
    except Exception:
        logger.exception("Cannot collect self-update result")


def _bump_compose_image_tag(
    compose_path: str,
    service_name: str,
    container_name: str,
    old_image: str,
    new_tag: str,
) -> tuple[bool, str, str, str]:
    """
    Nâng tag mới vào docker-compose.yml bằng ruamel.yaml (bảo toàn comment & x-casaos).
    Trả về: (đã_đổi, image_mới, đường_dẫn_backup, thông_báo_lỗi)
    """
    path = Path(compose_path)
    backup_path = path.with_name(path.name + ".bak")
    original_text = path.read_text(encoding="utf-8")

    ryaml = YAML()
    ryaml.preserve_quotes = True
    data = yaml_safe.load(ryaml, original_text) or {}
    services = data.get("services") or {}

    target_svc = None
    if service_name and service_name in services:
        target_svc = services[service_name]
    else:
        for svc_cfg in services.values():
            if isinstance(svc_cfg, dict) and (
                svc_cfg.get("container_name") == container_name
                or svc_cfg.get("image") == old_image
            ):
                target_svc = svc_cfg
                break

    if not isinstance(target_svc, dict) or "image" not in target_svc:
        return False, "", "", "Could not locate service image in docker-compose.yml"

    cur_img = str(target_svc["image"]).strip()
    if "$" in cur_img:
        return False, cur_img, "", "Image tag uses an env variable; please edit compose manually."

    base_img = cur_img.split("@sha256:", 1)[0]
    last_slash = base_img.rfind("/")
    last_colon = base_img.rfind(":")
    repo_part = base_img[:last_colon] if last_colon > last_slash else base_img
    new_img = f"{repo_part}:{new_tag}"

    if new_img == cur_img:
        return False, cur_img, "", ""

    target_svc["image"] = new_img
    buf = io.StringIO()
    ryaml.dump(data, buf)
    try:
        write_over(backup_path, original_text)
        write_text(path, buf.getvalue())
    except OSError as exc:
        return False, "", "", str(exc)

    return True, new_img, str(backup_path), ""


def get_update_all_excluded() -> list[str]:
    """App bị loại khỏi "Cập nhật tất cả" (người dùng tự chọn); rỗng = cập nhật tất cả."""
    try:
        data = json.loads(get_setting("update_all_excluded", "[]") or "[]")
        return [str(x) for x in data if isinstance(x, str)]
    except Exception:
        return []


def _container_attrs_sync(name: str) -> dict[str, Any]:
    try:
        return get_docker_client().containers.get(name).attrs or {}
    except Exception:
        return {}


def _restore_compose_backup(compose_path: str, backup_path: str) -> None:
    if backup_path and Path(backup_path).exists():
        write_text(compose_path, Path(backup_path).read_text(encoding="utf-8"))


logger = logging.getLogger("appmanager.updater")
_UPDATE_LOCKS: dict[str, asyncio.Lock] = {}


async def update_app_stream(
    container_name: str,
    send_log: LogCallback,
    mode: str = "manual",
    force_tag: str = "",
) -> dict:
    """Mỗi app chỉ được cập nhật 1 tiến trình tại một thời điểm (tay / tự động / Update All)."""
    lock = _UPDATE_LOCKS.setdefault(container_name, asyncio.Lock())
    if lock.locked():
        msg = "This app is already being updated. Please wait for it to finish."
        await send_log(f"[ERROR] {msg}\n")
        return {"ok": False, "error": msg}
    async with lock:
        chunks: list[str] = []

        async def tee_log(text: str) -> None:
            if "__SELF_UPDATE_RELOAD__" not in text:  # tín hiệu nội bộ cho trình duyệt, không lưu vào nhật ký
                chunks.append(text)
            await send_log(text)

        try:
            before_id = await asyncio.to_thread(get_last_update_history_id)
        except Exception:
            before_id = None
        try:
            return await _update_app_stream_impl(container_name, tee_log, mode, force_tag)
        except Exception as exc:  # không để một app lỗi làm dừng cả Update All / cập nhật tự động
            logger.exception("Update of %s crashed", container_name)
            msg = f"Unexpected error: {exc}"
            try:
                await send_log(f"\n[ERROR] {msg}\n")
            except Exception:
                pass
            chunks.append(f"\n[ERROR] {msg}\n")
            try:
                add_update_history(container_name, container_name, "", "", mode, "failed", msg[:300])
            except Exception:
                pass
            return {"ok": False, "error": msg}
        finally:
            if before_id is not None:
                try:
                    await asyncio.to_thread(attach_update_log, container_name, before_id, "".join(chunks))
                except Exception:
                    logger.exception("Cannot save update log of %s", container_name)


async def _update_app_stream_impl(
    container_name: str,
    send_log: LogCallback,
    mode: str = "manual",
    force_tag: str = "",
) -> dict:
    app_info = await asyncio.to_thread(get_app_by_name, container_name)
    if not app_info:
        await send_log(f"[ERROR] Container '{container_name}' not found.\n")
        return {"ok": False, "error": "Container not found"}

    if app_info.get("manage") == "run" and not app_info.get("is_self"):
        return await _update_run_app(app_info, send_log, mode, force_tag)
    if app_info.get("manage") == "run" and app_info.get("is_self"):
        from app.core.registry_checker import pinned_version_label
        from app.core.run_manager import image_ref_with_tag

        tag = force_tag or app_info.get("target_tag") or ""
        image_ref = image_ref_with_tag(app_info["image"], tag) if tag else app_info["image"]
        to_ver = (pinned_version_label(force_tag) or force_tag) if force_tag else (app_info.get("remote_version") or tag or "latest")
        await send_log(f"==> Detected self-update of {app_info['title']} (docker run): {app_info['image']} -> {image_ref}\n")
        await send_log("==> Launching detached helper container to pull & recreate...\n")
        try:
            await asyncio.to_thread(lambda: trigger_self_run(
                mode="update", image_ref=image_ref, from_version=app_info.get("version") or "", to_version=to_ver,
                history_mode=mode))
        except Exception as exc:
            await send_log(f"[ERROR] Self-update failed: {exc}\n")
            add_update_history(container_name, app_info["title"], app_info.get("version") or "", to_ver, mode, "failed", str(exc)[:300])
            return {"ok": False, "error": str(exc)}
        await send_log("==> Helper launched! AppManager Pro restarts in a few seconds. The new version is checked and "
                       "rolled back automatically if it does not start; the result appears in Settings → History.\n")
        await send_log("__SELF_UPDATE_RELOAD__\n")
        return {"ok": True, "self_update": True, "to_version": to_ver}

    compose_path = app_info.get("compose_path") or ""
    if not compose_path or not Path(compose_path).exists():
        msg = "No accessible docker-compose.yml found for this container."
        await send_log(f"[ERROR] {msg}\n")
        return {"ok": False, "error": msg}

    try:
        base_cmd = compose_cmd(compose_path, container_name)  # dùng cho cả pull, up lẫn rollback của lần này
    except ComposeFilesError as exc:
        await send_log(f"[ERROR] {exc}\n")
        return {"ok": False, "error": str(exc)}

    title = app_info["title"]
    from_ver = app_info.get("version") or ""
    target_tag = app_info.get("target_tag") or ""
    target_ver = app_info.get("remote_version") or target_tag or "latest"
    if force_tag:
        # Chuyển kênh phát hành (vd latest -> beta): đổi tag trong compose rồi cập nhật như bình thường
        target_tag = force_tag
        ch = next((c for c in (app_info.get("channels") or []) if c.get("tag") == force_tag), {})
        if ch:
            target_ver = ch.get("version") or force_tag
            await send_log(f"==> Switching release channel: {app_info.get('image_tag') or '?'} -> {force_tag}\n")
        else:
            from app.core.registry_checker import pinned_version_label

            target_ver = pinned_version_label(force_tag) or force_tag
            await send_log(f"==> Switching image version: {app_info.get('image_tag') or '?'} -> {force_tag}\n")
    old_image_id = app_info.get("image_id") or ""
    compose_dir = str(Path(compose_path).parent)
    service = app_info.get("service") or ""

    # Bản compose để quay về nếu hỏng: file hiện tại, hoặc bản chạy tốt gần nhất nếu file đã bị sửa
    # sau lúc tạo container (chỗ sửa đó chưa từng chạy -> có thể chính nó gây lỗi).
    pre_compose = Path(compose_path).read_text(encoding="utf-8")
    attrs = await asyncio.to_thread(_container_attrs_sync, container_name)
    rollback_compose, drift_note = rollback_compose_text(container_name, compose_path, pre_compose, attrs)
    if drift_note:
        await send_log(f"==> [NOTE] {drift_note}.\n")

    # Nếu app đang ghim cứng tag -> sao lưu .bak và nâng tag trong docker-compose.yml
    bumped = False
    backup_path = ""
    if target_tag:
        bumped, new_img, backup_path, bump_err = await asyncio.to_thread(
            _bump_compose_image_tag,
            compose_path,
            service,
            container_name,
            app_info["image"],
            target_tag,
        )
        if bump_err:
            await send_log(f"[ERROR] {bump_err}\n")
            return {"ok": False, "error": bump_err}
        if bumped:
            try:
                from app.core.compose_manager import _create_backup as _compose_backup

                await asyncio.to_thread(_compose_backup, container_name, pre_compose)
            except Exception as exc:
                logger.exception("Cannot add compose backup for %s", container_name)
                await send_log(f"[WARN] Cannot add this docker-compose.yml to the backup list: {exc}\n")
            await send_log(f"==> Backup created: {backup_path}\n")
            await send_log(f"==> Updated compose image: {app_info['image']} -> {new_img}\n\n")

    # Xử lý riêng nếu đang tự cập nhật chính AppManager Pro
    if app_info.get("is_self"):
        await send_log(f"==> Detected self-update for {title}.\n")
        await send_log("==> Launching detached helper container to pull & recreate...\n")
        try:
            await asyncio.to_thread(
                lambda: _trigger_self_update_helper(
                    compose_path, mode="update", title=title, from_version=from_ver, to_version=target_ver,
                    compose_original=rollback_compose, history_mode=mode,
                )
            )
            await send_log(
                "==> Helper launched! AppManager Pro restarts in a few seconds. The new version is checked and "
                "rolled back automatically if it does not start; the result appears in Settings → History.\n"
            )
            await send_log("__SELF_UPDATE_RELOAD__\n")
            return {"ok": True, "self_update": True, "to_version": target_ver}
        except Exception as exc:
            try:
                await asyncio.to_thread(write_text, compose_path, pre_compose)
            except OSError as werr:
                await send_log(f"[ERROR] Cannot restore docker-compose.yml: {werr}\n")
            await send_log(f"[ERROR] Self-update failed: {exc}\n")
            add_update_history(
                container_name, title, from_ver, target_ver, mode, "failed", str(exc)
            )
            return {"ok": False, "error": str(exc)}

    await send_log(f"==> Updating {title} ({container_name})\n")
    await send_log(f"==> Compose file: {compose_path}\n\n")

    # Sao lưu dữ liệu app trước khi cập nhật (tuỳ chọn trong Settings)
    backup_name = ""
    if get_setting("backup_before_update", "true").lower() == "true":
        from app.core.app_backup import create_backup

        await send_log(f"==> Backing up image + docker-compose.yml and config files ({app_info.get('appdata_path') or 'no config folder'})...\n")
        try:
            max_mb = int(get_setting("backup_max_mb", "2048") or 2048)
            keep = int(get_setting("backup_keep", "3") or 3)
            file_max_mb = int(get_setting("backup_file_max_mb", "50") or 50)
        except ValueError:
            max_mb, keep, file_max_mb = 2048, 3, 50
        bres = await asyncio.to_thread(
            create_backup, container_name, app_info.get("appdata_path") or "", from_ver, max_mb, keep,
            mounts=attrs.get("Mounts") or [], file_max_mb=file_max_mb, image_id=old_image_id,
            image_digest=(app_info.get("local_digests") or [""])[0], image_ref=app_info["image"], compose_path=compose_path, service=service,
            compose_text=rollback_compose,
        )
        if bres.get("ok"):
            backup_name = bres["file"]
            await send_log(f"==> {bres['message']} — archive {bres.get('size', '')}\n")
            await send_log(f"    Included: {', '.join(bres.get('roots') or [])}\n")
            for sm in bres.get("skipped_mounts") or []:
                await send_log(f"    Skipped mount: {sm}\n")
            skipped = bres.get("skipped") or []
            for item in skipped[:15]:
                await send_log(f"    Skipped: {item}\n")
            if len(skipped) > 15:
                await send_log(f"    ... and {len(skipped) - 15} more skipped item(s)\n")
            await send_log("\n")
        else:
            await send_log(
                f"==> [WARN] {bres.get('message')} — continuing without data backup "
                "(a failed update still restores docker-compose.yml and the previous image).\n\n"
            )

    # Ghi nhận trạng thái container trước khi cập nhật (để kiểm tra sức khoẻ chính xác)
    try:
        baseline = await asyncio.to_thread(_probe_container_sync, container_name)
    except Exception:
        baseline = None

    # Bước 1: docker compose pull
    async def stopped_early(line: str, detail: str, error: str) -> dict:
        """Dừng trước khi đụng tới container: trả lại tag trong compose rồi ghi Lịch sử."""
        if bumped:
            try:
                await asyncio.to_thread(write_text, compose_path, pre_compose)
                await send_log("==> docker-compose.yml restored (nothing else was changed).\n")
            except OSError as werr:
                await send_log(f"[ERROR] Cannot restore docker-compose.yml: {werr}\n")
        await send_log(line)
        add_update_history(container_name, title, from_ver, target_ver, mode, "failed", detail[:300])
        return {"ok": False, "error": error}

    pull_cmd = [*base_cmd, "pull"]
    if service:
        pull_cmd.append(service)
    await send_log(f"$ {' '.join(pull_cmd)}\n")
    rc = await _run_cmd_stream(pull_cmd, compose_dir, send_log)
    if rc != 0:
        return await stopped_early(f"\n[ERROR] docker compose pull failed (exit {rc}).\n", f"Pull exit {rc}",
                                   f"Pull failed (exit {rc})")

    # Bước 2: docker compose up -d
    try:  # một file override bị xoá trong lúc pull: chạy tiếp là mất cấu hình trong file đó
        check_compose_files(base_cmd, container_name)
    except ComposeFilesError as exc:
        return await stopped_early(f"\n[ERROR] {exc}. The app was not touched and keeps running.\n", str(exc), str(exc))
    up_cmd = [*base_cmd, "up", "-d", "--remove-orphans"]
    if service:
        up_cmd.append(service)
    await send_log(f"\n$ {' '.join(up_cmd)}\n")
    rc2 = await _run_cmd_stream(up_cmd, compose_dir, send_log)

    # Bước 3: Kiểm tra sức khoẻ container mới; hỏng (kể cả "up" lỗi) thì tự quay về bản cũ
    try:
        window = max(10, min(120, int(get_setting("health_wait_seconds", "25"))))
    except Exception:
        window = 25
    if rc2 != 0:
        healthy, reason = False, f"docker compose up failed (exit {rc2})"
        await send_log(f"\n[ERROR] {reason}\n")
    else:
        await send_log(f"\n==> Checking the new container for {window}s...\n")
        healthy, reason = await _wait_healthy(container_name, send_log, window, baseline)
        await send_log(f"==> {reason}\n")
    if not healthy:
        await _send_diagnostics(container_name, send_log)

    if not healthy and get_setting("auto_rollback", "true").lower() == "true":
        rb_ok, rb_reason = await _rollback_to_previous(
            compose_path=compose_path, compose_dir=compose_dir, service=service,
            container_name=container_name, image_ref=app_info["image"],
            old_image_id=old_image_id, rollback_compose=rollback_compose,
            send_log=send_log, window=window, data_backup=backup_name, base=base_cmd,
        )
        if rb_ok:
            await send_log("\n↩️ Rolled back: the previous version is running again.\n")
            add_update_history(
                container_name, title, from_ver, target_ver, mode, "rolled_back",
                f"Update failed ({reason}); previous version restored",
            )
            await check_one_app_by_name(container_name)
            return {"ok": False, "error": f"Update failed ({reason}); rolled back to {from_ver or 'previous version'}"}
        await send_log(f"\n[ERROR] Rollback failed: {rb_reason}\n")
        reason = f"{reason}; rollback failed: {rb_reason}"

    refreshed = await asyncio.to_thread(get_app_by_name, container_name)
    new_ver = _final_version((refreshed or {}).get("version") or "", target_ver, force_tag or target_tag)
    new_image_id = refreshed["image_id"] if refreshed else ""
    new_status = refreshed["status"] if refreshed else "unknown"

    if healthy:
        await asyncio.to_thread(save_good, container_name, compose_path)

    # Chỉ xoá image cũ khi bản mới đã chạy ổn (để còn đường quay về)
    if healthy and get_setting("prune_old_images", "true").lower() == "true":
        prune_msg = await asyncio.to_thread(_prune_old_image_sync, old_image_id, new_image_id)
        if prune_msg:
            await send_log(f"\n==> {prune_msg}\n")

    # Bước 4: Cập nhật lại cache digest
    await send_log("==> Refreshing update status...\n")
    await check_one_app_by_name(container_name)

    final_status = "success" if (healthy and new_status in ("running", "exited")) else "failed"
    add_update_history(
        container_name,
        title,
        from_ver,
        new_ver,
        mode,
        final_status,
        f"Container status: {new_status}" if final_status == "success" else f"{reason} (status: {new_status})"[:300],
    )

    if final_status == "success":
        await send_log(f"\n✅ {title} updated successfully ({from_ver} -> {new_ver})!\n")
        return {"ok": True, "from_version": from_ver, "to_version": new_ver}
    else:
        await send_log(f"\n⚠️ Container status after update: {new_status}. Check Live Logs.\n")
        return {"ok": False, "error": f"Status is {new_status}"}


async def _update_run_app(app_info: dict, send_log: LogCallback, mode: str, force_tag: str) -> dict:
    """Cập nhật container tạo bằng `docker run`: tạo lại cùng cấu hình với image mới (xem run_manager)."""
    from app.core.registry_checker import pinned_version_label
    from app.core.run_manager import image_ref_with_tag, recreate_stream

    name, title = app_info["name"], app_info["title"]
    from_ver = app_info.get("version") or ""
    tag = force_tag or app_info.get("target_tag") or ""
    # Không có tag mới: giữ nguyên image (kể cả image ghim theo digest repo@sha256:..., không tự đổi sang :latest)
    image_ref = image_ref_with_tag(app_info["image"], tag) if tag else app_info["image"]
    if force_tag:
        ch = next((c for c in (app_info.get("channels") or []) if c.get("tag") == force_tag), {})
        target_ver = ch.get("version") or pinned_version_label(force_tag) or force_tag
        await send_log(f"==> Switching image: {app_info['image']} -> {image_ref}\n")
    else:
        target_ver = app_info.get("remote_version") or tag or "latest"
        if tag:
            await send_log(f"==> Pinned tag: {app_info['image']} -> {image_ref}\n")
    await send_log(f"==> Updating {title} ({name}) — docker run container, recreated with the same settings\n\n")
    try:
        window = max(10, min(120, int(get_setting("health_wait_seconds", "25"))))
    except Exception:
        window = 25
    # Sao lưu trước khi cập nhật: image + cấu hình container (để tạo lại đúng) + file cài đặt của app
    backup_name = ""
    if get_setting("backup_before_update", "true").lower() == "true":
        from app.core.app_backup import create_backup
        from app.core.run_manager import snapshot_for_backup

        try:
            max_mb = int(get_setting("backup_max_mb", "2048") or 2048)
            keep = int(get_setting("backup_keep", "3") or 3)
            file_max_mb = int(get_setting("backup_file_max_mb", "50") or 50)
        except ValueError:
            max_mb, keep, file_max_mb = 2048, 3, 50
        await send_log(f"==> Backing up image + container settings and config files ({app_info.get('appdata_path') or 'no config folder'})...\n")
        snap = await asyncio.to_thread(snapshot_for_backup, name)
        bres = await asyncio.to_thread(
            create_backup, name, app_info.get("appdata_path") or "", from_ver, max_mb, keep,
            mounts=((snap or {}).get("attrs") or {}).get("Mounts") or [], file_max_mb=file_max_mb,
            image_id=app_info.get("image_id") or "", image_digest=(app_info.get("local_digests") or [""])[0],
            image_ref=app_info["image"], run_snapshot=snap,
        )
        if bres.get("ok"):
            backup_name = bres["file"]
            await send_log(f"==> {bres['message']} — archive {bres.get('size', '')}\n\n")
        else:
            await send_log(f"==> [WARN] {bres.get('message')} — continuing without backup\n\n")

    res = await recreate_stream(
        name, image_ref, send_log, window=window, force=bool(force_tag) or mode == "manual",
        auto_rollback=get_setting("auto_rollback", "true").lower() == "true",
    )
    # Bước 2 của rollback: container cũ vẫn không chạy (thường do bản mới đã đổi file cài đặt) -> trả file từ bản sao lưu
    if (not res.get("ok") and not res.get("rolled_back") and backup_name
            and get_setting("auto_rollback", "true").lower() == "true" and "nothing was changed" not in (res.get("reason") or "")):
        from app.core.app_backup import restore_backup

        await send_log(f"==> The previous container does not start with the current config files; restoring {backup_name}...\n")
        rr = await asyncio.to_thread(restore_backup, name, backup_name)
        for line in rr.get("log") or []:
            await send_log(f"    {line}\n")
        try:
            st = await asyncio.to_thread(_probe_container_sync, name)
            running = st.get("status") == "running" and not st.get("restarting")
        except Exception:
            running = False
        if rr.get("ok") and running:
            res = {**res, "rolled_back": True, "reason": f"{res.get('reason')}; config files restored from {backup_name}"}
    await send_log("==> Refreshing update status...\n")
    await check_one_app_by_name(name)
    if res.get("ok"):
        if res.get("changed") and get_setting("prune_old_images", "true").lower() == "true":
            msg = await asyncio.to_thread(_prune_old_image_sync, res.get("old_image_id") or "", res.get("new_image_id") or "")
            if msg:
                await send_log(f"==> {msg}\n")
        refreshed = await asyncio.to_thread(get_app_by_name, name)
        new_ver = _final_version((refreshed or {}).get("version") or "", target_ver, force_tag or tag)
        add_update_history(name, title, from_ver, new_ver, mode, "success",
                           "Recreated (docker run)" if res.get("changed") else "Already up to date")
        await send_log(f"\n✅ {title} updated successfully ({from_ver} -> {new_ver})!\n")
        return {"ok": True, "from_version": from_ver, "to_version": new_ver}
    reason = res.get("reason") or "Update failed"
    if res.get("rolled_back"):
        add_update_history(name, title, from_ver, target_ver, mode, "rolled_back",
                           f"Update failed ({reason}); previous container restored"[:300])
        await send_log("\n↩️ Rolled back: the previous container is running again.\n")
        return {"ok": False, "error": f"Update failed ({reason}); rolled back to {from_ver or 'previous version'}"}
    add_update_history(name, title, from_ver, target_ver, mode, "failed", reason[:300])
    await send_log(f"\n[ERROR] {reason}\n")
    return {"ok": False, "error": reason}


async def update_all_apps_stream(send_event: EventCallback) -> None:
    """Cập nhật tuần tự toàn bộ app có bản mới; luôn đẩy self-update xuống cuối cùng."""
    data = await asyncio.to_thread(list_all_apps, True)
    excluded = set(get_update_all_excluded())
    candidates = [a for a in data["apps"] if a["has_update"] and a["can_update"] and a["name"] not in excluded]

    regular = [a for a in candidates if not a["is_self"]]
    self_apps = [a for a in candidates if a["is_self"]]
    ordered = regular + self_apps

    await send_event(
        {
            "type": "init",
            "apps": [
                {
                    "name": a["name"],
                    "title": a["title"],
                    "icon": a["icon"],
                    "from_version": a["version"],
                    "to_version": a["remote_version"] or "latest",
                    "is_self": a["is_self"],
                    "status": "pending",
                }
                for a in ordered
            ],
        }
    )

    if not ordered:
        await send_event({"type": "complete", "succeeded": 0, "failed": 0, "self_update": False})
        return

    succeeded = 0
    failed = 0
    self_triggered = False

    async def forward_log(text: str) -> None:
        await send_event({"type": "log", "text": text})

    for idx, app_item in enumerate(ordered):
        await send_event({"type": "app_start", "index": idx, "name": app_item["name"]})
        await send_event(
            {
                "type": "log",
                "text": f"\n========== [{idx + 1}/{len(ordered)}] {app_item['title']} ==========\n",
            }
        )
        res = await update_app_stream(app_item["name"], forward_log, mode="batch")
        ok = bool(res.get("ok"))
        if ok:
            succeeded += 1
        else:
            failed += 1
        if res.get("self_update"):
            self_triggered = True

        await send_event(
            {
                "type": "app_done",
                "index": idx,
                "name": app_item["name"],
                "ok": ok,
                "to_version": res.get("to_version") or app_item["remote_version"],
                "error": res.get("error") or "",
            }
        )

    await send_event(
        {
            "type": "complete",
            "succeeded": succeeded,
            "failed": failed,
            "self_update": self_triggered,
        }
    )
