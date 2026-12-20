"""B — bước 4.1: khôi phục bản sao lưu cài đặt app (`/api/backups/restore`, `/delete`) trên Docker THẬT.

App Compose giả `ampb-a` (busybox, mount ./config) trong <tmp>/AppData. Bản sao lưu do `create_backup` của bản Python
tạo (định dạng chung — Go tạo được kiểm ở `go test ./internal/backup`, khôi phục chéo cả 2 chiều). Kiểm: chỉ thay file
cài đặt (file mới chuyển sang .pre-restore, log giữ nguyên), trả image cũ (gắn lại tag) + docker-compose.yml, sửa image
trong compose, image đã xoá → tải lại theo digest từ registry cục bộ / không tải được → cảnh báo, bản chỉ có phiên bản,
bản cũ (cả thư mục), file nén không an toàn, lỗi tên / thiếu metadata / ngoài AppData, xoá, quyền theo vai trò + Token,
Docker không kết nối được. Cần Docker."""
import io
import json
import os
import shutil
import subprocess
import tarfile
import tempfile
import time

import dockerfix
import httpx
import yaml
from lib import PY, ROOT, Server, check, free_port, summary

PW = "Admin-Passw0rd!1"
P = "ampb-"
BUSY_A = "mirror.gcr.io/library/busybox:1.36"
BUSY_B = "mirror.gcr.io/library/busybox:latest"
D = tempfile.mkdtemp(prefix="amp-bt-")
AD = f"{D}/AppData"
APP = f"{AD}/ampb-a"
COMPOSE = f"{APP}/docker-compose.yml"
SLEEP = "sh -c \"trap 'exit 0' TERM; while true; do sleep 1; done\""
COMPOSE_TEXT = f"""# app thử
services:
  app:
    image: ampb-img:cur
    container_name: ampb-a
    command: {SLEEP}
    volumes:
      - ./config:/config
"""


def sh(*a, check_=True, cwd=None):
    r = subprocess.run(list(a), capture_output=True, text=True, cwd=cwd)
    if check_ and r.returncode:
        raise RuntimeError(f"{a}: {r.stderr}")
    return r.stdout.strip()


def cleanup():
    sh("docker", "compose", "-p", "ampb-a", "down", "-t", "0", check_=False)
    for n in sh("docker", "ps", "-a", "--format", "{{.Names}}").splitlines():
        if n.startswith(P):
            sh("docker", "rm", "-f", n, check_=False)
    for ref in sh("docker", "images", "--format", "{{.Repository}}:{{.Tag}}").splitlines():
        if ref.startswith(("ampb-", "127.0.0.1")) and "/ampb/" in ref or ref.startswith("ampb-"):
            sh("docker", "rmi", "-f", ref, check_=False)


def up():
    sh("docker", "compose", "-f", COMPOSE, "up", "-d", "--force-recreate", cwd=APP)


def image_of(name="ampb-a"):
    return sh("docker", "inspect", "-f", "{{.Image}}", name)


def status(name="ampb-a"):
    return sh("docker", "inspect", "-f", "{{.State.Status}}", name, check_=False)


def write(rel, text):
    p = f"{APP}/{rel}"
    os.makedirs(os.path.dirname(p), exist_ok=True)
    with open(p, "w") as fh:
        fh.write(text)


def read(p):
    try:
        with open(p) as fh:
            return fh.read()
    except OSError:
        return None


def make_backup(srv, **kw):
    """create_backup của bản Python (đúng định dạng 2 bản cùng đọc) vào thư mục dữ liệu của máy chủ đang test."""
    mounts = json.loads(sh("docker", "inspect", "-f", "{{json .Mounts}}", "ampb-a"))
    args = {"source": APP, "version": "1.0", "mounts": mounts, "image_id": image_of(), "image_ref": "ampb-img:cur",
            "image_digest": "", "compose_path": COMPOSE, "service": "app", "compose_text": read(COMPOSE), **kw}
    code = ("import json, sys\nfrom app.core.app_backup import create_backup\na = json.load(sys.stdin)\n"
            "r = create_backup('ampb-a', a['source'], a['version'], 100, 20, mounts=a['mounts'], image_id=a['image_id'], "
            "image_ref=a['image_ref'], image_digest=a['image_digest'], compose_path=a['compose_path'], service=a['service'], "
            "compose_text=a['compose_text'])\nprint(json.dumps(r))")
    time.sleep(1.1)  # tên file theo giây
    r = subprocess.run([PY, "-c", code], input=json.dumps(args), capture_output=True, text=True, cwd=ROOT,
                       env={**os.environ, "APP_DATA_DIR": srv.data, "APPDATA_DIR": AD})
    if r.returncode:
        raise RuntimeError(r.stderr)
    return json.loads(r.stdout)["file"]


def meta_path(srv, f):
    return f"{srv.data}/app-backups/ampb-a/{f}.json"


def edit_meta(srv, f, fn):
    p = meta_path(srv, f)
    m = json.loads(read(p))
    fn(m)
    with open(p, "w") as fh:
        json.dump(m, fh)


def audit_last(srv, action):
    rows = srv.sql("SELECT username, target, detail, ok FROM audit_log WHERE action=? ORDER BY id DESC LIMIT 1", (action,))
    return rows[0] if rows else None


if not dockerfix.docker_ok():
    print("skip: Docker not available")
    summary()

cleanup()
os.makedirs(APP)
with open(COMPOSE, "w") as fh:
    fh.write(COMPOSE_TEXT)
write("config/settings.json", '{"theme": "dark"}')
write("config/app.db", "SQLite format 3 v1")
write("config/logs/app.log", "old log\n")
write("config/media/big.json", '{"media": 1}')
sh("docker", "tag", BUSY_A, "ampb-img:cur")
IMG_A = sh("docker", "image", "inspect", "-f", "{{.Id}}", BUSY_A)
IMG_B = sh("docker", "image", "inspect", "-f", "{{.Id}}", BUSY_B)
up()

M = Server(APPDATA_DIR=AD)
try:
    c = M.client()
    assert c.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200
    for u, role in (("oper", "operator"), ("view", "viewer")):
        c.post("/api/users", json={"new": True, "username": u, "password": PW, "role": role})
    op, vw = M.client(), M.client()
    op.post("/api/auth/login", json={"username": "oper", "password": PW})
    vw.post("/api/auth/login", json={"username": "view", "password": PW})
    tok = {s: c.post("/api/tokens", json={"name": s, "scope": s}).json()["token"] for s in ("read", "update")}
    tr, tu = (M.client(headers={"Authorization": f"Bearer {tok[s]}"}) for s in ("read", "update"))

    # ------------------------------------------------------------------ chỉ thay file cài đặt
    F1 = make_backup(M)
    items = c.get("/api/backups").json()["items"]
    check("B-bak-01", "GET /api/backups lists the backup (app, file, size, created, version, source)",
          [(i["app"], i["file"], i["version"], i["source"]) for i in items] == [("ampb-a", F1, "1.0", APP)]
          and list(items[0]) == ["app", "file", "size", "created", "version", "source"], json.dumps(items))
    write("config/settings.json", '{"theme": "light"}')
    write("config/new.json", "{}")
    write("config/logs/app.log", "old log\nnew line\n")
    write("config/media/big.json", '{"media": 2}')
    r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F1})
    j = r.json()
    check("B-bak-02", "restore: ok + message + exact log (stop → files → already match → start); container running",
          r.status_code == 200 and j == {"ok": True, "message": f"Config files restored from {F1}.", "log": [
              "Stopping container ampb-a ...", f"Restoring config files from {F1} into {APP} ...",
              "Config files restored. Replaced files kept in ampb-a.pre-restore.",
              "Image and docker-compose.yml already match the backup.", "Starting container ampb-a ..."]}
          and status() == "running", r.text)
    check("B-bak-03", "only settings files replaced: settings back, new file moved to .pre-restore, log + media kept",
          read(f"{APP}/config/settings.json") == '{"theme": "dark"}' and read(f"{APP}/config/new.json") is None
          and read(f"{AD}/ampb-a.pre-restore/config/new.json") == "{}"
          and read(f"{AD}/ampb-a.pre-restore/config/settings.json") == '{"theme": "light"}'
          and read(f"{APP}/config/logs/app.log") == "old log\nnew line\n" and read(f"{APP}/config/media/big.json") == '{"media": 2}'
          and read(f"{APP}/config/app.db") == "SQLite format 3 v1", str(os.listdir(f"{APP}/config")))
    a = audit_last(M, "backup_restore")
    check("B-bak-04", "audit backup_restore (admin, app, file, ok)", a == ("admin", "ampb-a", F1, 1), str(a))

    # ------------------------------------------------------------------ image + compose về bản cũ
    sh("docker", "tag", BUSY_B, "ampb-img:cur")
    with open(COMPOSE, "a") as fh:
        fh.write("    environment:\n      - X=1\n")
    edited = read(COMPOSE)
    up()
    before = image_of()
    r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F1})
    j = r.json()
    log = j.get("log", [])
    check("B-bak-05", "image B + edited compose → old image re-tagged, compose restored (.bak = edited), container recreated",
          before == IMG_B and r.status_code == 200
          and j.get("message") == f"Config files restored from {F1}. Image 1.0 restored; docker-compose.yml restored."
          and image_of() == IMG_A and read(COMPOSE) == COMPOSE_TEXT and read(COMPOSE + ".bak") == edited
          and log[3:6] == [f"Tagged {IMG_A[:19]} as ampb-img:cur", "docker-compose.yml restored (current file saved as .bak)",
                           f"$ docker compose -f {COMPOSE} up -d --force-recreate --no-deps app"]
          and log[-1] == "Container recreated." and status() == "running", r.text)

    # ------------------------------------------------------------------ chỉ image khác: sửa image trong compose
    F2 = make_backup(M, compose_text=None)
    sh("docker", "tag", BUSY_B, "ampb-img:other")
    with open(COMPOSE, "w") as fh:
        fh.write(COMPOSE_TEXT.replace("ampb-img:cur", "ampb-img:other"))
    up()
    r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F2})
    j = r.json()
    data = yaml.safe_load(read(COMPOSE) or "")
    check("B-bak-06", "image differs, compose unknown in backup → re-tag + image reference in compose reverted (.bak kept)",
          r.status_code == 200 and j.get("message") == f"Config files restored from {F2}. Image 1.0 restored."
          and "Image reference in docker-compose.yml reverted (previous file saved as .bak)" in j.get("log", [])
          and data["services"]["app"]["image"] == "ampb-img:cur" and image_of() == IMG_A
          and "ampb-img:other" in (read(COMPOSE + ".bak") or "") and (read(COMPOSE) or "").startswith("# app thử\n"), r.text)

    # ------------------------------------------------------------------ image đã mất, không tải được
    F3 = make_backup(M, image_id="sha256:" + "0" * 64, image_ref="ampb-gone:1", version="9.9")
    r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F3})
    j = r.json()
    log = j.get("log", [])
    check("B-bak-07", "previous image gone + not pullable → ok with warning, tried ampb-gone:9.9 / v9.9, container started",
          r.status_code == 200 and j.get("warning") == f"Config files restored from {F3}. Image 9.9 is not available "
          "(removed from host and not pullable from the registry)." and "message" not in j
          and log[3] == f"Image sha256:{'0' * 12} (9.9) is not on this host." and log[4] == "Pulling ampb-gone:9.9 ..."
          and log[5].startswith("  failed: ") and log[6] == "Pulling ampb-gone:v9.9 ..."
          and log[-2:] == ["Previous image could not be restored.", "Starting container ampb-a ..."] and status() == "running", r.text)

    # ------------------------------------------------------------------ image đã xoá → tải lại theo digest
    port = free_port()
    sh("docker", "run", "-d", "--name", P + "registry", "-p", f"127.0.0.1:{port}:5000", "mirror.gcr.io/library/registry:2")
    REF = f"127.0.0.1:{port}/ampb/app:1"
    bd = tempfile.mkdtemp(prefix="amp-bt-b-")
    with open(f"{bd}/Dockerfile", "w") as fh:
        fh.write(f"FROM {BUSY_A}\nRUN echo {time.time()} > /v\n")
    sh("docker", "build", "-q", "-t", REF, bd)
    for _ in range(30):
        if subprocess.run(["docker", "push", REF], capture_output=True).returncode == 0:
            break
        time.sleep(1)
    IMG_C = sh("docker", "image", "inspect", "-f", "{{.Id}}", REF)
    digest = sh("docker", "image", "inspect", "-f", "{{index .RepoDigests 0}}", REF).split("@")[1]
    with open(COMPOSE, "w") as fh:
        fh.write(COMPOSE_TEXT.replace("ampb-img:cur", REF))
    up()
    F4 = make_backup(M, image_ref=REF, image_digest=digest)
    with open(f"{bd}/Dockerfile", "w") as fh:
        fh.write(f"FROM {BUSY_A}\nRUN echo new{time.time()} > /v\n")
    sh("docker", "build", "-q", "-t", REF, bd)
    up()
    sh("docker", "rmi", "-f", IMG_C)
    gone = subprocess.run(["docker", "image", "inspect", IMG_C], capture_output=True).returncode != 0
    r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F4})
    j = r.json()
    log = j.get("log", [])
    repo = REF.rsplit(":", 1)[0]
    check("B-bak-08", "image removed → pulled again by the saved digest from the registry, re-tagged, container on old image",
          gone and r.status_code == 200 and j.get("message") == f"Config files restored from {F4}. Image 1.0 restored."
          and log[3] == f"Image {IMG_C[:19]} (1.0) is not on this host." and log[4] == f"Pulling {repo}@{digest} ..."
          and log[5] == f"  OK ({IMG_C[:19]})" and log[6] == f"Tagged {IMG_C[:19]} as {REF}" and image_of() == IMG_C, r.text)

    # ------------------------------------------------------------------ bản chỉ có phiên bản / compose không rõ
    F5 = make_backup(M, source="")
    r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F5})
    check("B-bak-09", "version-only backup → 'Restored from F.', no file touched",
          r.status_code == 200 and r.json() == {"ok": True, "message": f"Restored from {F5}.", "log": [
              "Stopping container ampb-a ...", "Backup contains image + docker-compose.yml only (no config files to restore).",
              "Image and docker-compose.yml already match the backup.", "Starting container ampb-a ..."]}, r.text)
    F6 = make_backup(M, source="", compose_path="", image_id="sha256:" + "1" * 64)
    r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F6})
    check("B-bak-10", "compose unknown + other image → warning 'Image was not changed …', container started",
          r.status_code == 200 and r.json().get("warning") == f"Restored from {F6}. Image was not changed: docker-compose.yml of the app is unknown."
          and r.json()["log"][-1] == "Starting container ampb-a ..." and status() == "running", r.text)

    # ------------------------------------------------------------------ bản cũ: cả thư mục
    F7 = make_backup(M)
    edit_meta(M, F7, lambda m: m.pop("roots"))
    write("config/extra.txt", "x")
    r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F7})
    check("B-bak-11", "legacy backup (no 'roots') → whole folder: old folder moved to .pre-restore, only archived files back",
          r.status_code == 200 and read(f"{APP}/config/extra.txt") is None and read(f"{AD}/ampb-a.pre-restore/config/extra.txt") == "x"
          and read(f"{APP}/config/settings.json") == '{"theme": "dark"}', r.text)
    if not os.path.exists(COMPOSE):  # bản cũ không có compose (chỉ config) → đặt lại để các bước sau dùng
        shutil.copy(f"{AD}/ampb-a.pre-restore/docker-compose.yml", COMPOSE)

    # ------------------------------------------------------------------ file nén không an toàn
    F8 = make_backup(M)
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz") as t:
        ti = tarfile.TarInfo("../evil.json")
        ti.size = 2
        t.addfile(ti, io.BytesIO(b"{}"))
    with open(f"{M.data}/app-backups/ampb-a/{F8}", "wb") as fh:
        fh.write(buf.getvalue())
    r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F8})
    j = r.json()
    check("B-bak-12", "unsafe path in archive → 400 'Restore failed: Unsafe path …' + log; nothing written outside; app restarted",
          r.status_code == 400 and j.get("detail") == "Restore failed: Unsafe path in backup: ../evil.json"
          and j.get("log", [])[-1:] == ["[ERROR] Unsafe path in backup: ../evil.json"] and not os.path.exists(f"{AD}/evil.json")
          and status() == "running", r.text)
    a = audit_last(M, "backup_restore")
    check("B-bak-13", "failed restore audited with ok=0", a == ("admin", "ampb-a", F8, 0), str(a))

    # ------------------------------------------------------------------ lỗi nhập
    res = {}
    for k, body in {"name": {"app": "ampb-a", "file": "x.tar.gz"}, "app": {"app": "../x", "file": F1},
                    "missing": {"app": "ampb-a", "file": "20000101-000000.tar.gz"}, "field": {"app": "ampb-a"}}.items():
        rr = c.post("/api/backups/restore", json=body)
        res[k] = (rr.status_code, rr.json().get("detail") if k != "field" else None)
    check("B-bak-14", "invalid backup name / app name / not found → 400 with message; missing field → 422",
          res == {"name": (400, "Invalid backup name"), "app": (400, "Invalid app name"), "missing": (400, "Backup not found"),
                  "field": (422, None)}, str(res))
    F9 = make_backup(M)
    os.remove(meta_path(M, F9))
    r1 = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F9})
    F10 = make_backup(M)
    edit_meta(M, F10, lambda m: m.update(source="/tmp"))
    r2 = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F10})
    check("B-bak-15", "metadata missing / target outside AppData → 400 {detail, log: []}",
          (r1.status_code, r1.json()) == (400, {"detail": "Backup metadata is missing", "log": []})
          and (r2.status_code, r2.json()) == (400, {"detail": "Backup target is outside the app data folder", "log": []}), r1.text + r2.text)

    # ------------------------------------------------------------------ dữ liệu sửa tay (FIX-19 / FIX-20)
    F11 = make_backup(M)
    with open(meta_path(M, F11), "w") as fh:
        fh.write("[1, 2]")
    try:   # Python: lỗi 500 không bắt được → có khi máy chủ đóng kết nối thay vì trả 500
        r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F11})
    except Exception:
        r = httpx.Response(500, text="connection closed")
    try:
        rl = c.get("/api/backups")
    except Exception:
        rl = httpx.Response(500, text="connection closed")
    listed = [i for i in rl.json()["items"] if i["file"] == F11] if rl.status_code == 200 else None
    check("B-bak-20", "metadata .json is not an object → restore 400 'Backup metadata is missing', list still works (Python: 500 both)",
          (r.status_code, r.json() if r.status_code == 400 else None) == (400, {"detail": "Backup metadata is missing", "log": []})
          and listed is not None and len(listed) == 1 and listed[0]["version"] == "" and listed[0]["source"] == "",
          f"{r.status_code} {r.text[:200]} {rl.status_code}", py_bug="FIX-19")
    os.remove(meta_path(M, F11))
    F12 = make_backup(M)
    with open(f"{AD}/outside.txt", "w") as fh:
        fh.write("secret")
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz") as t:
        ti = tarfile.TarInfo("config/h.json")
        ti.type, ti.linkname = tarfile.LNKTYPE, "../../outside.txt"
        t.addfile(ti)
    with open(f"{M.data}/app-backups/ampb-a/{F12}", "wb") as fh:
        fh.write(buf.getvalue())
    r = c.post("/api/backups/restore", json={"app": "ampb-a", "file": F12})
    check("B-bak-21", "hardlink pointing outside the app folder with '../' → 400 'Unsafe link' (Python: link created)",
          r.status_code == 400 and r.json().get("detail") == "Restore failed: Unsafe link in backup: config/h.json"
          and not os.path.exists(f"{APP}/config/h.json") and status() == "running", r.text[:300], py_bug="FIX-20")

    # ------------------------------------------------------------------ app đang khởi động lại liên tục
    sh("docker", "run", "-d", "--name", P + "loop", "--restart", "always", BUSY_A, "sh", "-c", "exit 1")
    time.sleep(8)  # thời gian chờ giữa các lần khởi động lại tăng dần → sau vài giây gần như luôn "restarting"
    st0 = ""
    for _ in range(60):
        st0 = status(P + "loop")
        if st0 == "restarting":
            break
        time.sleep(0.2)
    os.makedirs(f"{M.data}/app-backups/{P}loop", exist_ok=True)
    shutil.copy(f"{M.data}/app-backups/ampb-a/{F6}", f"{M.data}/app-backups/{P}loop/{F6}")
    edit_meta(M, F6, lambda m: m.update(image_id=""))
    shutil.copy(meta_path(M, F6), f"{M.data}/app-backups/{P}loop/{F6}.json")
    r = c.post("/api/backups/restore", json={"app": P + "loop", "file": F6}, timeout=180)
    check("B-bak-22", "container in a restart loop ('restarting') is stopped first, then started again",
          st0 == "restarting" and r.status_code == 200 and r.json().get("log", [])[:1] == [f"Stopping container {P}loop ..."]
          and r.json()["log"][-1] == f"Starting container {P}loop ...", f"{st0} {r.text[:300]}")

    # ------------------------------------------------------------------ quyền
    codes = {
        "op": op.post("/api/backups/restore", json={"app": "ampb-a", "file": F5}).status_code,
        "view": vw.post("/api/backups/restore", json={"app": "ampb-a", "file": F5}).status_code,
        "read": tr.post("/api/backups/restore", json={"app": "ampb-a", "file": F5}).status_code,
        "update": tu.post("/api/backups/restore", json={"app": "ampb-a", "file": F5}).status_code,
        "op_del": op.post("/api/backups/delete", json={"app": "ampb-a", "file": F5}).status_code,
        "update_del": tu.post("/api/backups/delete", json={"app": "ampb-a", "file": F5}).status_code,
        "origin": M.client(headers={"Origin": "http://evil.example"}).post("/api/backups/restore", json={"app": "ampb-a", "file": F5}).status_code,
    }
    check("B-bak-16", "restore: operator / update Token 200, viewer / read Token 403; delete: operator / update Token 403; bad Origin 403",
          codes == {"op": 200, "view": 403, "read": 403, "update": 200, "op_del": 403, "update_del": 403, "origin": 403}, str(codes))

    # ------------------------------------------------------------------ xoá
    r = c.post("/api/backups/delete", json={"app": "ampb-a", "file": F5})
    r2 = c.post("/api/backups/delete", json={"app": "ampb-a", "file": F5})
    a = audit_last(M, "backup_delete")
    check("B-bak-17", "delete → {ok: true}, archive + .json gone, audited; again → 400 'Backup not found'",
          r.json() == {"ok": True} and not os.path.exists(f"{M.data}/app-backups/ampb-a/{F5}") and not os.path.exists(meta_path(M, F5))
          and a == ("admin", "ampb-a", F5, 1) and (r2.status_code, r2.json()) == (400, {"detail": "Backup not found"}), r.text + r2.text)
    files = [i["file"] for i in c.get("/api/backups").json()["items"]]
    check("B-bak-18", "list after delete: newest first, deleted one gone", F5 not in files and files == sorted(files, reverse=True), str(files))

    # ------------------------------------------------------------------ Docker không kết nối được
    M2 = Server(data=M.data + "-nodocker", APPDATA_DIR=AD, DOCKER_HOST="unix:///nonexistent/docker.sock")
    try:
        os.makedirs(f"{M2.data}/app-backups/ampb-a", exist_ok=True)
        shutil.copy(f"{M.data}/app-backups/ampb-a/{F1}", f"{M2.data}/app-backups/ampb-a/{F1}")
        shutil.copy(meta_path(M, F1), f"{M2.data}/app-backups/ampb-a/{F1}.json")
        c2 = M2.client()
        c2.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW})
        before = read(f"{APP}/config/settings.json")
        write("config/settings.json", '{"theme": "x"}')
        r = c2.post("/api/backups/restore", json={"app": "ampb-a", "file": F1})
        check("B-bak-19", "Docker unreachable → 500, no file touched",
              r.status_code == 500 and read(f"{APP}/config/settings.json") == '{"theme": "x"}', f"{r.status_code} {r.text[:200]} {before}")
    finally:
        M2.destroy()
finally:
    M.destroy()
    cleanup()
    shutil.rmtree(D, ignore_errors=True)
summary()
