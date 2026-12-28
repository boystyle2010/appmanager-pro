"""
Container phụ tự cập nhật / tạo lại AppManager Pro, có kiểm tra sức khoẻ và tự rollback.

Chạy bằng IMAGE CŨ (bản đang chạy ổn) trong một container riêng, vì container AppManager sẽ bị
thay thế giữa chừng. Chỉ import module thuần
thư viện chuẩn từ app.core (safe_write) và yaml_safe để không đụng database / scheduler.

Đọc việc cần làm từ <data>/self-update-job.json (AppManager ghi trước khi gọi), ghi kết quả + nhật ký vào
<data>/self-update-result.json; AppManager (bản mới hoặc bản đã rollback) đọc và ghi vào Lịch sử.

Các bước:
  1. (mode=update) docker compose pull <service>   — lỗi: trả compose về như cũ, không đụng container.
  2. docker compose up -d --force-recreate --no-deps <service>  (luôn container mới -> đếm restart chính xác)
  3. Chờ container mới chạy ổn: đang chạy, không restart, healthcheck không "unhealthy",
     và trang /login trả lời trong chính container.
  4. Hỏng -> lưu log container hỏng -> trả compose cũ + gắn lại tag image cũ (GIỮ database) -> tạo lại -> kiểm tra;
     bản cũ vẫn không chạy (database đã bị bản mới đổi) -> trả database sao lưu -> tạo lại -> kiểm tra.
"""
from __future__ import annotations

import json
import os
import subprocess
import sys
import time
from pathlib import Path
from typing import Any

from app.core.safe_write import write_over, write_text

DATA_DIR = Path(os.getenv("APP_DATA_DIR", "/app/data"))
JOB_FILE = DATA_DIR / "self-update-job.json"
RESULT_FILE = DATA_DIR / "self-update-result.json"
LEFTOVER_FILE = DATA_DIR / "self-update-leftover.json"  # {"name", "id"} của container cũ mà AppManager đang giữ tạm
PROBE = (
    "import urllib.request,sys\n"
    "try:\n"
    "    r=urllib.request.urlopen('http://127.0.0.1:8000/login',timeout=5)\n"
    "    sys.exit(0 if r.status<500 else 1)\n"
    "except Exception:\n"
    "    sys.exit(1)\n"
)

_log: list[str] = []


def log(msg: str) -> None:
    line = f"[{time.strftime('%H:%M:%S')}] {msg}"
    _log.append(line)
    print(line, flush=True)


def run(cmd: list[str], cwd: str, timeout: int = 900) -> int:
    log("$ " + " ".join(cmd))
    try:
        proc = subprocess.run(cmd, cwd=cwd, capture_output=True, text=True, timeout=timeout)
    except Exception as exc:
        log(f"[ERROR] {exc}")
        return 1
    out = ((proc.stdout or "") + (proc.stderr or "")).strip()
    if out:
        log(out[-4000:])
    return proc.returncode


def split_ref(ref: str) -> tuple[str, str]:
    if not ref or "@" in ref:
        return "", ""
    last = ref.rsplit("/", 1)[-1]
    if ":" in last:
        repo, tag = ref.rsplit(":", 1)
        return repo, tag
    return ref, "latest"


def wait_healthy(client, name: str, window: int) -> tuple[bool, str]:
    """Ổn khi trang /login trả lời 2 lần liên tiếp (cách nhau ≥ 5 giây) mà container không restart."""
    start = time.time()
    first_ok = 0.0
    last = "unknown"
    while time.time() - start < window:
        time.sleep(3)
        try:
            c = client.containers.get(name)
            c.reload()
        except Exception as exc:
            last = f"container not found ({exc})"
            continue
        st = c.attrs.get("State", {}) or {}
        health = (st.get("Health") or {}).get("Status") or ""
        last = f"status={st.get('Status')} health={health or '-'} restarts={c.attrs.get('RestartCount', 0)}"
        if st.get("Restarting") or (c.attrs.get("RestartCount") or 0) > 0:
            return False, f"Container keeps restarting ({last})"
        if st.get("Status") in ("exited", "dead"):
            return False, f"Container stopped with exit code {st.get('ExitCode')}"
        if health == "unhealthy":
            return False, "Healthcheck reports unhealthy"
        if st.get("Status") != "running":
            continue
        try:
            code = c.exec_run(["python", "-c", PROBE]).exit_code
        except Exception:
            code = 1
        if code == 0:
            if not first_ok:
                first_ok = time.time()
            elif time.time() - first_ok >= 5:
                return True, "Web UI answers"
        else:
            first_ok = 0.0
    return False, f"Web UI did not answer within {window}s ({last})"


def diagnostics(client, name: str) -> None:
    try:
        c = client.containers.get(name)
        st = c.attrs.get("State", {}) or {}
        log(f"--- State: status={st.get('Status')} exit_code={st.get('ExitCode')} error={st.get('Error') or '-'}")
        for entry in ((st.get("Health") or {}).get("Log") or [])[-3:]:
            log(f"--- Healthcheck exit {entry.get('ExitCode')}: {str(entry.get('Output') or '').strip()[:500]}")
        logs = c.logs(tail=60).decode("utf-8", errors="replace").rstrip()
        log("--- Last 60 log lines:\n" + (logs or "(empty)"))
    except Exception as exc:
        log(f"--- Cannot collect diagnostics: {exc}")


def write_result(job: dict[str, Any], status: str, message: str) -> None:
    result = {**{k: job.get(k) for k in ("container", "title", "from_version", "to_version", "mode", "history_mode")},
              "status": status, "message": message, "finished": int(time.time()), "log": "\n".join(_log)}
    tmp = RESULT_FILE.with_suffix(".tmp")
    tmp.write_text(json.dumps(result), encoding="utf-8")
    tmp.replace(RESULT_FILE)


def restore_compose(job: dict[str, Any]) -> None:
    text = job.get("compose_original")
    if text is None:
        return
    try:
        write_text(job["compose_path"], text)
        log("==> docker-compose.yml restored to the previous content")
    except Exception as exc:
        log(f"[ERROR] Cannot restore docker-compose.yml: {exc}")


def restore_db(client, job: dict[str, Any]) -> None:
    """Dừng bản hỏng rồi trả database về bản sao lưu ngay trước khi cập nhật (kèm xoá -wal/-shm cũ)."""
    bak = DATA_DIR / (job.get("db_backup") or "")
    db = DATA_DIR / (job.get("db_name") or "")
    if not job.get("db_backup") or not bak.is_file() or not job.get("db_name"):
        return
    try:
        client.containers.get(job["container"]).stop(timeout=20)
    except Exception:
        pass
    try:
        for suffix in ("-wal", "-shm"):
            Path(str(db) + suffix).unlink(missing_ok=True)
        tmp = db.with_name(db.name + ".restore")
        tmp.write_bytes(bak.read_bytes())
        tmp.replace(db)
        log("==> AppManager database restored to the copy taken before the update")
    except Exception as exc:
        log(f"[ERROR] Cannot restore the database: {exc}")


def edit_compose(job: dict[str, Any], service: str) -> None:
    """Thêm / gỡ volume (cùng đường dẫn host:container) và đặt biến môi trường cho service của AppManager."""
    from ruamel.yaml import YAML  # có sẵn trong image

    from app.core import yaml_safe

    path = Path(job["compose_path"])
    text = path.read_text(encoding="utf-8")
    if job.get("compose_original") is None:
        job["compose_original"] = text  # để rollback trả lại đúng file trước khi sửa
    y = YAML()
    y.preserve_quotes = True
    y.indent(mapping=2, sequence=4, offset=2)
    y.width = 4096  # không tự xuống dòng chuỗi dài
    data = yaml_safe.load(y, text)
    svcs = data.get("services") or {}
    svc = svcs.get(service) if service in svcs else next(
        (v for v in svcs.values() if isinstance(v, dict) and (v.get("container_name") == job.get("container"))), None)
    if svc is None and len(svcs) == 1:
        svc = next(iter(svcs.values()))
    if not isinstance(svc, dict):
        raise RuntimeError("Cannot find the AppManager service in docker-compose.yml")
    vols = svc.get("volumes")
    if vols is None:
        svc["volumes"] = vols = []
    existing = set()
    for v in vols:
        if isinstance(v, str):
            existing.add(v.split(":")[0])
        elif isinstance(v, dict):
            existing.add(str(v.get("source") or ""))
    remove = set(job.get("remove_volumes") or [])
    if remove:
        for v in list(vols):
            src = v.split(":")[0] if isinstance(v, str) else (str(v.get("source") or "") if isinstance(v, dict) else "")
            if src in remove:
                vols.remove(v)
                existing.discard(src)
                log(f"==> Removed volume {src}")
    for p in job.get("add_volumes") or []:
        if p not in existing:
            vols.append(f"{p}:{p}")
            log(f"==> Added volume {p}:{p}")
    for key, val in (job.get("set_env") or {}).items():
        env = svc.get("environment")
        if env is None:
            svc["environment"] = env = []
        if isinstance(env, list):
            idx = next((i for i, e in enumerate(env) if isinstance(e, str) and e.split("=", 1)[0] == key), None)
            if idx is None:
                env.append(f"{key}={val}")
            else:
                env[idx] = f"{key}={val}"
        elif isinstance(env, dict):
            env[key] = val
        log(f"==> Set environment {key}={val}")
    import io

    buf = io.StringIO()
    y.dump(data, buf)
    write_text(path, buf.getvalue())


def base_cmd(job: dict[str, Any]) -> list[str]:
    """`docker compose …` do AppManager dựng sẵn (đủ -p và mọi -f khi chạy từ nhiều file); việc của bản cũ chỉ có một file."""
    return list(job.get("compose_cmd") or ["docker", "compose", "-f", job["compose_path"]])


def clear_stale(client, name: str, backup_name: str) -> str:
    """
    Xoá container "<tên>-amp-old" còn sót của lần tự cập nhật trước: chỉ khi đúng ID đã ghi trong LEFTOVER_FILE và nó đang
    dừng. Trùng tên, cùng image cũng không đủ -> trả câu lỗi, không đụng vào.
    """
    import docker

    try:
        stale = client.containers.get(backup_name)
    except docker.errors.NotFound:
        return ""
    try:
        mark = json.loads(LEFTOVER_FILE.read_text(encoding="utf-8"))
    except Exception:
        mark = {}
    if stale.status == "running" or mark.get("name") != backup_name or mark.get("id") != stale.id:
        return (f"A container named {backup_name} already exists and was not left by AppManager. "
                "Rename or remove it first; nothing was changed")
    try:
        stale.remove(force=True)
        LEFTOVER_FILE.unlink(missing_ok=True)
    except Exception as exc:
        return f"Cannot remove the leftover container {backup_name}: {exc}; nothing was changed"
    return ""


def what_runs(client, job: dict[str, Any], name: str) -> str:
    """
    Container AppManager đang chạy là bản nào, so với lúc bắt đầu việc (FIX-44): "unchanged" = đúng container cũ, chưa ai
    thay; "previous" = tạo lại từ bản cũ (đang trả lại thì bị cắt); "new" = bản mới.
    """
    try:
        c = client.containers.get(name)
        cid, img = c.id, (c.attrs or {}).get("Image") or ""
    except Exception:
        cid = img = ""
    old_id, old_img = job.get("old_container_id") or "", job.get("old_image_id") or ""
    if old_id and cid == old_id:
        return "unchanged"
    if job.get("mode") == "update":
        if not old_img or img != old_img:
            return "new"
        return "previous" if old_id and cid else "unchanged"  # việc do bản cũ tạo chưa ghi ID container
    # recreate: cùng image nên so nội dung compose — đã về bản cũ thì là đang trả lại
    if job.get("compose_original") is not None and job.get("compose_path"):
        try:
            if Path(job["compose_path"]).read_text(encoding="utf-8") == job["compose_original"]:
                return "previous"
        except Exception:
            pass
    return "new"


def run_mode(client, job: dict[str, Any]) -> int:
    """AppManager chạy bằng docker run: tạo lại container từ cấu hình AppManager đã dựng sẵn (run_body)."""
    name = job["container"]
    window = int(job.get("window") or 120)
    image_ref = job.get("run_image_ref") or ""
    if job.get("mode") == "update" and image_ref:
        if run(["docker", "pull", image_ref], "/") != 0:
            try:
                client.images.get(image_ref)
                log("[WARN] docker pull failed; using the image already on this host")
            except Exception:
                write_result(job, "failed", "docker pull failed; nothing was changed")
                return 1
    api = client.api
    backup_name = f"{name}-amp-old"
    msg = clear_stale(client, name, backup_name)
    if msg:
        write_result(job, "failed", msg)
        return 1
    old = client.containers.get(name)
    try:
        write_over(LEFTOVER_FILE, json.dumps({"name": backup_name, "id": old.id}))
    except Exception as exc:
        write_result(job, "failed", f"Cannot record the update in the data folder: {exc}; nothing was changed")
        return 1
    log(f"==> Stopping {name} and keeping it as {backup_name}")
    try:
        old.stop(timeout=20)
        old.rename(backup_name)
    except Exception as exc:
        try:
            old.start()
        except Exception:
            pass
        write_result(job, "failed", f"Cannot stop / rename AppManager: {exc}")
        return 1

    new_id = ""
    try:
        res = api._result(api._post_json(api._url("/containers/create"), data=job["run_body"], params={"name": name}), True)
        new_id = res["Id"]
        for net, ep in (job.get("run_extra_networks") or {}).items():
            api.connect_container_to_network(new_id, net, aliases=ep.get("Aliases"),
                                             ipv4_address=(ep.get("IPAMConfig") or {}).get("IPv4Address"))
        api.start(new_id)
        log(f"==> Checking the new container for up to {window}s...")
        ok, reason = wait_healthy(client, name, window)
    except Exception as exc:
        ok, reason = False, f"Cannot create/start the new container: {str(exc)[:300]}"
    log(f"==> {reason}")
    if ok:
        try:
            old.remove(v=False)
            LEFTOVER_FILE.unlink(missing_ok=True)
            log(f"==> Removed {backup_name} (volumes and data kept)")
        except Exception as exc:
            log(f"[WARN] Could not remove {backup_name}: {exc}")
        old_id = job.get("old_image_id") or ""
        if job.get("prune_old_image") and old_id:
            try:
                if client.containers.get(name).image.id != old_id:
                    client.images.remove(image=old_id, force=False)
                    log(f"==> Removed old image {old_id[:19]}")
            except Exception:
                pass
        write_result(job, "success", "Updated" if job.get("mode") == "update" else "Recreated")
        return 0

    # ---- Rollback: chạy lại container cũ (giữ database); vẫn hỏng mới trả database ----
    if new_id:
        diagnostics(client, name)
        try:
            api.remove_container(new_id, force=True)
        except Exception:
            pass
    log("==> Rolling back to the previous AppManager container (database is kept)...")
    try:
        old.rename(name)
        old.start()
        rb_ok, rb_reason = wait_healthy(client, name, window)
    except Exception as exc:
        rb_ok, rb_reason = False, f"Cannot start the previous container: {exc}"
    log(f"==> Rollback: {rb_reason}")
    if not rb_ok and job.get("db_backup"):
        log("==> Previous version does not start with the current database; restoring the database backup...")
        restore_db(client, job)
        try:
            client.containers.get(name).start()
            rb_ok, rb_reason = wait_healthy(client, name, window)
        except Exception as exc:
            rb_ok, rb_reason = False, str(exc)
        log(f"==> Rollback with restored database: {rb_reason}")
    if rb_ok:
        write_result(job, "rolled_back", f"{reason}; previous version restored")
        return 1
    diagnostics(client, name)
    write_result(job, "failed", f"{reason}; rollback failed: {rb_reason}")
    return 1


PROGRESS_FILE = DATA_DIR / "self-update-progress.json"


def recover_interrupted(client, job: dict[str, Any]) -> None:
    """
    Container phụ bị chạy lại (mất điện / Docker khởi động lại giữa lúc tự cập nhật): đưa AppManager về trạng thái chạy
    được — container mới đang chạy ổn thì giữ, không thì trả container cũ (tên <tên>-amp-old) hoặc compose cũ.
    """
    name = job["container"]
    backup_name = f"{name}-amp-old"
    log("==> The self-update was interrupted (power loss or Docker restart); recovering AppManager...")
    try:
        cur = client.containers.get(name)
    except Exception:
        cur = None
    try:
        old = client.containers.get(backup_name)
    except Exception:
        old = None
    if old is not None and job.get("old_container_id") and old.id != job["old_container_id"]:
        log(f"==> {backup_name} was not created by this update; it is left alone")
        old = None
    window = int(job.get("window") or 120)
    if cur is not None:
        try:
            if cur.status != "running":
                cur.start()
        except Exception:
            pass
        ok, reason = wait_healthy(client, name, window)
        if ok:
            state = what_runs(client, job, name)
            if state == "unchanged":  # bị cắt trước khi thay container: bản cũ vẫn chạy, không phải thành công
                restore_compose(job)
                write_result(job, "failed", "Interrupted before the change was applied; the previous version is still running")
                return
            if state == "previous":
                write_result(job, "rolled_back", "Interrupted; previous version restored")
                return
            if old is not None and job.get("old_container_id"):  # không biết ID thì chỉ trùng tên: không xoá
                try:
                    old.remove(v=False)
                    LEFTOVER_FILE.unlink(missing_ok=True)
                except Exception:
                    pass
            write_result(job, "success", "Completed after an interruption")
            return
        log(f"==> Current container: {reason}")
        if old is None and not job.get("run_body"):
            # compose: trả compose + image cũ rồi tạo lại
            restore_compose(job)
            repo, tag = split_ref(job.get("image_ref") or "")
            if repo and job.get("old_image_id"):
                try:
                    client.images.get(job["old_image_id"]).tag(repo, tag=tag)
                except Exception:
                    pass
            compose = job.get("compose_path") or ""
            if compose:
                svc = [job["service"]] if job.get("service") else []
                run([*base_cmd(job), "up", "-d", "--force-recreate", "--no-deps", *svc], str(Path(compose).parent))
            ok, why = wait_healthy(client, name, window)
            write_result(job, "rolled_back" if ok else "failed", f"Interrupted; previous version {'restored' if ok else 'did not start: ' + why}")
            return
        if old is None:
            # Không còn bản cũ để thay -> KHÔNG xoá container hiện tại; để nó chạy (Docker / người dùng xử lý tiếp)
            try:
                cur.start()
            except Exception:
                pass
            write_result(job, "failed", f"Interrupted; the current AppManager container is not healthy ({reason}) and no previous container is left")
            return
        try:
            cur.remove(force=True)
        except Exception:
            pass
    if old is not None:
        try:
            old.rename(name)
            old.start()
        except Exception as exc:
            log(f"[ERROR] {exc}")
        ok, why = wait_healthy(client, name, window)
        write_result(job, "rolled_back" if ok else "failed", f"Interrupted; previous container {'restored' if ok else 'did not start: ' + why}")
        return
    write_result(job, "failed", "Interrupted and no AppManager container could be found")


def main() -> int:
    import docker  # có sẵn trong image

    try:
        job = json.loads(JOB_FILE.read_text(encoding="utf-8"))
    except Exception as exc:
        print(f"[ERROR] Cannot read {JOB_FILE}: {exc}", flush=True)
        return 1

    client = docker.from_env()
    if PROGRESS_FILE.exists():  # lần chạy trước bị cắt ngang
        recover_interrupted(client, job)
        return 0
    PROGRESS_FILE.write_text(json.dumps({"started": int(time.time())}), encoding="utf-8")
    if job.get("run_body"):
        time.sleep(2)  # để AppManager kịp trả lời trình duyệt
        return run_mode(client, job)
    name = job["container"]
    service = job.get("service") or ""
    compose = job["compose_path"]
    cwd = str(Path(compose).parent)
    window = int(job.get("window") or 120)
    svc_args = [service] if service else []
    time.sleep(2)  # để AppManager kịp trả lời trình duyệt

    if job.get("add_volumes") or job.get("remove_volumes") or job.get("set_env"):
        try:
            edit_compose(job, service)
        except Exception as exc:
            log(f"[ERROR] Cannot edit docker-compose.yml: {exc}")
            restore_compose(job)
            write_result(job, "failed", f"Cannot edit docker-compose.yml: {exc}")
            return 1

    if job.get("mode") == "update":
        if run([*base_cmd(job), "pull", *svc_args], cwd) != 0:
            restore_compose(job)
            write_result(job, "failed", "docker compose pull failed; nothing was changed")
            return 1

    rc = run([*base_cmd(job), "up", "-d", "--force-recreate", "--no-deps", *svc_args], cwd)
    if rc == 0:
        log(f"==> Checking the new container for up to {window}s...")
        ok, reason = wait_healthy(client, name, window)
    else:
        ok, reason = False, f"docker compose up failed (exit {rc})"
    log(f"==> {reason}")

    if ok:
        old_id = job.get("old_image_id") or ""
        if job.get("prune_old_image") and old_id:
            try:
                if client.containers.get(name).image.id != old_id:
                    client.images.remove(image=old_id, force=False)
                    log(f"==> Removed old image {old_id[:19]}")
            except Exception:
                pass  # image còn được dùng (vd container phụ này) -> để lần dọn sau
        write_result(job, "success", "Updated" if job.get("mode") == "update" else "Recreated")
        return 0

    # ---- Rollback: trước hết chỉ compose + image (giữ database); bản cũ vẫn hỏng mới trả database ----
    diagnostics(client, name)
    log("==> Rolling back to the previous version (database is kept)...")
    restore_compose(job)
    repo, tag = split_ref(job.get("image_ref") or "")
    if repo and job.get("old_image_id"):
        try:
            client.images.get(job["old_image_id"]).tag(repo, tag=tag)
            log(f"==> Previous image {job['old_image_id'][:19]} re-tagged as {repo}:{tag}")
        except Exception as exc:
            log(f"[ERROR] Cannot re-tag previous image: {exc}")

    def recreate_and_check() -> tuple[bool, str]:
        rc = run([*base_cmd(job), "up", "-d", "--force-recreate", "--no-deps", *svc_args], cwd)
        if rc != 0:
            return False, f"docker compose up failed (exit {rc})"
        return wait_healthy(client, name, window)

    rb_ok, rb_reason = recreate_and_check()
    log(f"==> Rollback: {rb_reason}")
    if not rb_ok and job.get("db_backup"):
        diagnostics(client, name)
        log("==> Previous version does not start with the current database; restoring the database backup...")
        restore_db(client, job)
        rb_ok, rb_reason = recreate_and_check()
        log(f"==> Rollback with restored database: {rb_reason}")
    if rb_ok:
        write_result(job, "rolled_back", f"{reason}; previous version restored")
        return 1
    diagnostics(client, name)
    write_result(job, "failed", f"{reason}; rollback failed: {rb_reason}")
    return 1


def finish() -> int:
    """
    Chỉ kết thúc khi AppManager CHẮC CHẮN đang chạy. Không xác nhận được (vd Docker đang tắt vì mất điện / khởi động lại)
    -> thoát mã 1: Docker chạy lại container phụ (on-failure) sau khi khởi động, nó thấy việc dang dở và phục hồi.
    """
    try:
        import docker

        job = json.loads(JOB_FILE.read_text(encoding="utf-8"))
        client = docker.from_env()
        c = client.containers.get(job["container"])
        if c.status != "running":
            c.start()
            c.reload()
        if c.status != "running":
            return 1
    except FileNotFoundError:
        return 0  # không còn việc
    except Exception as exc:
        log(f"[WARN] Cannot confirm that AppManager is running yet ({exc}); will retry after Docker restarts")
        return 1
    JOB_FILE.unlink(missing_ok=True)
    PROGRESS_FILE.unlink(missing_ok=True)
    return 0


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:  # lỗi bất ngờ: vẫn để lại kết quả cho AppManager
        log(f"[ERROR] Helper crashed: {exc}")
        try:
            write_result(json.loads(JOB_FILE.read_text(encoding="utf-8")), "failed", f"Helper crashed: {exc}")
        except Exception:
            pass
    sys.exit(finish())
