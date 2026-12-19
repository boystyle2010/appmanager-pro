"""Dữ liệu mẫu trên Docker THẬT cho test nhóm K (danh sách app, bước 2.1+). Mọi container tên bắt đầu `ampt-` (và một
container `appmanager-pro` để thử is_self) — `setup()` xoá rồi tạo lại, `teardown()` xoá. Cần Docker + image mirror:
mirror.gcr.io/library/{nginx:1.27-alpine, nginx:1.26-alpine, redis:7.2-alpine, busybox:1.36, busybox:latest}.

Thư mục: <base>/AppData (APPDATA_DIR), <base>/casa/apps (CASAOS_APPS_DIR) — truyền cho máy chủ qua env()."""
import json
import os
import shutil
import subprocess
import tempfile
import time

M = "mirror.gcr.io/library"
NGINX, NGINX_OLD, REDIS, BUSY = f"{M}/nginx:1.27-alpine", f"{M}/nginx:1.26-alpine", f"{M}/redis:7.2-alpine", f"{M}/busybox:1.36"
SLEEP = ["sh", "-c", "trap 'exit 0' TERM; while true; do sleep 1; done"]


def docker_ok() -> bool:
    try:
        return subprocess.run(["docker", "info"], capture_output=True, timeout=20).returncode == 0
    except Exception:
        return False


def sh(*args, check=True, **kw):
    r = subprocess.run(list(args), capture_output=True, text=True, **kw)
    if check and r.returncode != 0:
        raise RuntimeError(f"{' '.join(args)}: {r.stderr.strip()}")
    return r.stdout.strip()


def names() -> list[str]:
    out = sh("docker", "ps", "-a", "--format", "{{.Names}}")
    return [n for n in out.splitlines() if n.startswith("ampt-") or n == "appmanager-pro"]


def teardown(base: str = "") -> None:
    for proj in ("ampt-web", "ampt-gone", "ampt-term"):
        sh("docker", "compose", "-p", proj, "down", "-t", "0", check=False)
    left = names()
    if left:
        sh("docker", "rm", "-f", *left, check=False)
    if base:
        shutil.rmtree(base, ignore_errors=True)


WEB_COMPOSE = f"""name: ampt-web
services:
  web:
    image: {NGINX}
    container_name: ampt-web
    ports:
      - "18082:80"
    volumes:
      - ./data:/data
  cache:
    image: {REDIS}
    container_name: ampt-web-cache
x-casaos:
  title:
    en_US: AMPT Web
    vi_VN: Web thử
  icon: https://raw.githubusercontent.com/example-org/example-app/main/icon.png
  port_map: "18082"
  scheme: http
  index: /admin
  category: Utilities
  main: web
"""


def setup() -> dict:
    """Tạo bộ container mẫu; trả {base, appdata, casa, env}."""
    teardown()
    base = tempfile.mkdtemp(prefix="ampt-")
    appdata, casa = f"{base}/AppData", f"{base}/casa/apps"
    os.makedirs(f"{appdata}/ampt-web/data")
    os.makedirs(f"{casa}/ampt-web")
    os.makedirs(f"{appdata}/ampt-run1/config")
    os.makedirs(f"{appdata}/ampt-gone")
    # compose CasaOS: file chạy ở AppData, bản CasaOS khác nội dung (→ dup_compose = 1)
    with open(f"{appdata}/ampt-web/docker-compose.yml", "w") as f:
        f.write(WEB_COMPOSE)
    with open(f"{casa}/ampt-web/docker-compose.yml", "w") as f:
        f.write(WEB_COMPOSE + "# casaos copy\n")
    sh("docker", "compose", "-f", f"{appdata}/ampt-web/docker-compose.yml", "up", "-d", "--quiet-pull", cwd=f"{appdata}/ampt-web")
    # compose rồi xoá file → compose_issue not_mounted
    with open(f"{appdata}/ampt-gone/compose.yaml", "w") as f:
        f.write(f"services:\n  app:\n    image: {BUSY}\n    container_name: ampt-gone\n    command: {json.dumps(SLEEP)}\n")
    sh("docker", "compose", "-f", f"{appdata}/ampt-gone/compose.yaml", "-p", "ampt-gone", "up", "-d", cwd=f"{appdata}/ampt-gone")
    os.remove(f"{appdata}/ampt-gone/compose.yaml")
    # docker run: cổng, nhãn phiên bản, mount trong AppData
    sh("docker", "run", "-d", "--name", "ampt-run1", "-p", "18081:80", "-l", "org.opencontainers.image.version=1.27.3",
       "-v", f"{appdata}/ampt-run1/config:/config", NGINX)
    sh("docker", "run", "-d", "--name", "ampt-old", NGINX_OLD)                       # tag cũ, không nhãn
    sh("docker", "run", "-d", "--name", "ampt-rm", "--rm", BUSY, *SLEEP)              # --rm → external autoremove
    sh("docker", "run", "-d", "--name", "ampt-swarm", "-l", "com.docker.swarm.service.name=x", BUSY, *SLEEP)
    sh("docker", "run", "-d", "--name", "ampt-helper", "-l", "appmanager-pro.helper=1", BUSY, *SLEEP)   # ẩn
    sh("docker", "create", "--name", "ampt-stopped", BUSY, "true")                                     # chưa chạy
    sh("docker", "run", "-d", "--name", "ampt-ubuntu-label", "-l", "org.opencontainers.image.version=24.04", BUSY, *SLEEP)
    sh("docker", "run", "-d", "--name", "appmanager-pro", f"{M}/busybox:latest", *SLEEP)              # is_self
    time.sleep(1.5)
    return {"base": base, "appdata": appdata, "casa": casa,
            "env": {"APPDATA_DIR": appdata, "CASAOS_APPS_DIR": casa}}


def add_amp_old() -> None:
    """Container cũ đang giữ tạm khi cập nhật (`<tên>-amp-old`, ẩn khỏi danh sách). Tạo SAU khi máy chủ đã chạy: lúc khởi
    động bản Python phục hồi container này về tên cũ (recover_interrupted_sync — bước 4.3 của bản Go)."""
    sh("docker", "run", "-d", "--name", "ampt-x-amp-old", BUSY, *SLEEP)


def seed_db(srv) -> None:
    """Bộ đệm kiểm tra bản mới + tuỳ chọn app (như sau một lần kiểm tra thật) — đọc thẳng vào SQLite."""
    run1_digest = sh("docker", "image", "inspect", NGINX, "--format", "{{index .RepoDigests 0}}").split("@", 1)[1]
    now = "2026-12-19T08:00:00+00:00"
    rows = [
        # ampt-run1: có bản mới (digest khác), kênh, changelog, quy tắc patch + đợi 3 ngày
        ("ampt-run1", NGINX, run1_digest, "sha256:" + "1" * 64, "1.27.3", "1.27.4", "", 1, "https://github.com/nginx/nginx",
         "## Changes", "v1.27.4", "https://example.com/r", "2026-12-01T00:00:00Z", "2026-12-19 09:00:00", "",
         json.dumps([{"tag": "1.27-alpine", "kind": "stable", "version": "1.27.4"}, {"tag": "mainline", "kind": "beta"}]), now, "k"),
        # ampt-old: có bản mới nhưng đã bấm Skip
        ("ampt-old", NGINX_OLD, "", "sha256:" + "2" * 64, "1.26", "1.27", "1.27-alpine", 1, "", "", "", "", "", "2026-12-19 10:00:00", "", "", now, "k2"),
        # ampt-web: digest remote = digest đang chạy → đã cập nhật xong (has_update giả)
        ("ampt-web", NGINX, run1_digest, run1_digest, "1.27.3", "1.27.3", "", 1, "", "", "", "", "", "2026-12-18 07:00:00", "", "", "", ""),
        # ampt-stopped: lỗi kiểm tra
        ("ampt-stopped", BUSY, "", "", "", "", "", 0, "", "", "", "", "", "2026-12-17 07:00:00", "registry timeout", "not json", "", ""),
    ]
    for r in rows:
        srv.sql("INSERT OR REPLACE INTO update_cache (container_name, image, local_digest, remote_digest, current_version, remote_version,"
                " target_tag, has_update, source_url, changelog, release_tag, release_url, published_at, checked_at, error, channels,"
                " first_seen, first_seen_key) VALUES (" + ",".join("?" * 18) + ")", r)
    prefs = [("ampt-run1", 1, "", "", json.dumps({"level": "patch", "min_age_days": 3, "days": [6, 0, 0], "time": "02:15"}), ""),
             ("ampt-old", 1, "https://github.com/example/custom", "sha256:" + "2" * 64, "{\"level\": \"bogus\"}", ""),
             ("ampt-web", 0, "", "", "", "")]
    for p in prefs:
        srv.sql("INSERT OR REPLACE INTO app_prefs (container_name, auto_update, custom_repo, skipped_digest, policy, last_auto)"
                " VALUES (?,?,?,?,?,?)", p)
    srv.sql("INSERT OR REPLACE INTO settings (key, value) VALUES ('update_all_excluded', ?)", (json.dumps(["ampt-old", 5]),))
    bdir = f"{srv.data}/app-backups/ampt-run1"
    os.makedirs(bdir, exist_ok=True)
    for name, meta in (("20261201-101010.tar.gz", {"created": 1764583810, "version": "1.27.2", "source": "manual"}),
                       ("20261202-101010.tar.gz", None), ("bad-name.tar.gz", None)):
        with open(f"{bdir}/{name}", "wb") as f:
            f.write(b"x" * 1500)
        if meta:
            with open(f"{bdir}/{name}.json", "w") as f:
                json.dump(meta, f)
    os.utime(f"{bdir}/20261202-101010.tar.gz", (1764670210, 1764670210))
