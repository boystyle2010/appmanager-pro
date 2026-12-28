"""Đợt 2: nhãn compose giả, phục hồi nhầm container, tự cập nhật bị cắt ngang, gỡ app xoá nhầm dữ liệu, ghi compose dở,
YAML tự trỏ vào mình, thông báo kênh chậm, log quá lớn. Không cần Docker (daemon giả qua HTTP + client giả trong bộ nhớ).
Chạy: S=<thư mục tạm> python tests/docker/t_compose_safety.py"""
import asyncio
import json
import os
import shutil
import subprocess
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from types import SimpleNamespace

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))
S = Path(os.environ["S"]).resolve()
CASA, DATA, STACK = S / "casa", S / "AppData", S / "stack"
for d in (CASA, DATA, STACK, S / "data"):
    d.mkdir(parents=True, exist_ok=True)
os.environ.update(APP_DATA_DIR=str(S / "data"), APPDATA_DIR=str(DATA), CASAOS_APPS_DIR=str(CASA))
RESULTS = []


def check(name, cond, detail=""):
    RESULTS.append(bool(cond))
    print("PASS" if cond else "FAIL", name, "" if cond else f":: {str(detail)[:600]}", flush=True)


def put(path, text):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8")
    return str(path)


# ---------------------------------------------------------------- daemon Docker giả
CONT, IMG, LOGS = {}, {}, {}


class Daemon(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_a):
        pass

    def do_GET(self):
        p = self.path.split("?")[0]
        p = "/" + p.split("/", 2)[2] if p.startswith("/v1.") else p
        parts = p.strip("/").split("/")
        body = None
        if p == "/version":
            body = {"ApiVersion": "1.41", "MinAPIVersion": "1.24", "Version": "20.10"}
        elif p == "/containers/json":
            body = [{"Id": k} for k in CONT]
        elif parts[0] == "containers" and parts[-1] == "json":
            body = next((c for k, c in CONT.items() if parts[1] in (k, c["Name"].strip("/"))), None)
        elif parts[0] == "images" and parts[-1] == "json":
            body = IMG.get("/".join(parts[1:-1]))
        elif parts[-1] == "logs":
            self.send_response(200)
            self.send_header("Connection", "close")
            self.end_headers()
            self.close_connection = True
            try:
                for b in LOGS["gen"]():
                    self.wfile.write(b)
            except OSError:
                pass
            return
        raw = json.dumps(body if body is not None else {"message": "no such thing"}).encode()
        self.send_response(200 if body is not None else 404)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)


srv = ThreadingHTTPServer(("127.0.0.1", 0), Daemon)
threading.Thread(target=srv.serve_forever, daemon=True).start()
os.environ["DOCKER_HOST"] = f"tcp://127.0.0.1:{srv.server_port}"

from app.core.database import get_setting, init_db, set_setting  # noqa: E402

init_db()


def cont(name, image, labels=None, img_labels=None, **extra):
    CONT["id-" + name] = {"Id": "id-" + name, "Name": "/" + name, "Image": "img-" + name, "State": {"Status": "running", "Running": True},
                          "Config": {"Image": image, "Labels": labels or {}}, "HostConfig": {}, "NetworkSettings": {}, "Mounts": [], **extra}
    IMG["img-" + name] = {"Id": "img-" + name, "RepoTags": [image], "RepoDigests": [], "Config": {"Labels": img_labels or {}}}


# ---------------------------------------------------------------- 1. nhãn compose giả
def labels(project, service, file="", digest=""):
    out = {"com.docker.compose.project": project, "com.docker.compose.service": service}
    if file:
        out |= {"com.docker.compose.project.config_files": file, "com.docker.compose.project.working_dir": str(Path(file).parent)}
    return out | ({"com.docker.compose.config-hash": digest} if digest else {})


def t_owner():
    from app.core import compose_owner
    from app.core import docker_client
    from app.core.docker_client import compose_cmd, list_all_apps

    victim = put(STACK / "victim/docker-compose.yml", "services:\n  db:\n    image: postgres:16\n  web:\n    image: ${WEB_IMAGE}\n")
    broken = put(STACK / "broken/docker-compose.yml", "services:\n  web: [\n")
    loop = put(STACK / "loop/docker-compose.yml", "services: &s\n  web:\n    <<: *s\n    image: nginx\n")
    plex = put(CASA / "plex/docker-compose.yml", "name: plex\nservices:\n  plex:\n    image: linuxserver/plex:1\nx-casaos:\n  title: {en_US: Plex}\n")
    put(CASA / "loop/docker-compose.yml", "name: loop\nservices: &s\n  web:\n    <<: *s\n")
    evil, evil_web = labels("victim", "db", victim, "abc"), labels("victim", "web", victim, "abc")
    casa_evil = labels("plex", "plex")
    cases = [
        ("real-db", "postgres:16", labels("victim", "db", victim, "h1"), None, victim, ""),
        ("real-old-compose", "docker.io/library/postgres:15", labels("victim", "db", victim), None, victim, ""),
        ("real-var", "acme/web:2", labels("victim", "web", victim, "h2"), None, victim, ""),
        ("real-repo-edited", "bitnami/postgresql:16", labels("victim", "db", victim, "h3"), None, victim, ""),
        ("real-broken-file", "nginx:1", labels("broken", "web", broken, "h4"), None, broken, ""),
        ("real-loop-file", "nginx:1", labels("loopx", "web", loop, "h4"), None, loop, ""),
        ("evil-image", "evil/app:1", evil, evil, "", "mismatch"),
        ("evil-var", "evil/app:1", evil_web, evil_web, "", "mismatch"),
        ("evil-no-hash", "evil/app:1", labels("victim", "db", victim), None, "", "mismatch"),
        ("evil-service", "postgres:16", labels("victim", "nope", victim, "h5"), None, "", "mismatch"),
        ("evil-casa", "evil/app:1", casa_evil, casa_evil, "", "mismatch"),
        ("real-casa", "linuxserver/plex:2", labels("plex", "plex", "", "h6"), None, plex, ""),
    ]
    # nhiều file: override của app thật, file lạ kèm sau file của app khác, thiếu một file
    base = put(STACK / "multi/docker-compose.yml", "services:\n  web:\n    image: nginx:1\n")
    over = put(STACK / "multi/docker-compose.override.yml", "services:\n  web:\n    environment: [A=1]\n")
    pin = put(STACK / "multi/pin.yml", "services:\n  web:\n    image: nginx:2\n")
    mine = put(STACK / "evil/x.yml", "services:\n  db:\n    image: evil/app:1\n")
    many = lambda first, *rest: {"com.docker.compose.project.config_files": ",".join((first, *rest))}  # noqa: E731
    evil_many = evil | many(victim, mine)
    cases += [
        ("multi-real", "nginx:1", labels("multi", "web", base, "m1") | many(base, over), None, base, ""),
        ("multi-pin", "nginx:2", labels("multi", "web", base, "m2") | many(base, over, pin), None, pin, ""),
        ("multi-missing", "nginx:1", labels("multi", "web", base, "m3") | many(base, str(STACK / "multi/gone.yml")), None, "", "not_mounted"),
        ("evil-multi", "evil/app:1", evil_many, evil_many, "", "mismatch"),
        ("evil-multi-no-hash", "evil/app:1", labels("victim", "db", victim) | many(victim, mine), None, "", "mismatch"),
    ]
    CONT.clear()
    for name, image, lb, il, _p, _i in cases:
        cont(name, image, lb, il)
    for turn in ("first read", "cached"):
        apps = {a["name"]: a for a in list_all_apps(False)["apps"]}
        bad = [(n, apps[n]["compose_path"], apps[n]["compose_issue"]) for n, _im, _l, _il, path, issue in cases
               if (apps[n]["compose_path"], apps[n]["compose_issue"]) != (path, issue)]
        check(f"C1 compose files are only taken by the container they describe ({turn})", not bad, bad)
    check("C2 a forged label gives no edit / update right and shows the file it points to",
          not apps["evil-image"]["can_update"] and not apps["evil-image"]["can_edit"] and apps["evil-image"]["compose_expected"] == victim)
    folder = str(STACK / "multi")
    want = ["docker", "compose", "-p", "multi", "--project-directory", folder, "-f", base, "-f", over]
    check("C5 an app started from several files is always run with all of them, in order", compose_cmd(base, "multi-real") == want
          and compose_cmd(pin, "multi-pin") == [*want, "-f", pin] and compose_cmd(victim, "real-db") == ["docker", "compose", "-f", victim],
          compose_cmd(base, "multi-real"))
    check("C6 a missing file: the app is not changed, and the missing file is named",
          not apps["multi-missing"]["can_update"] and apps["multi-missing"]["compose_expected"].endswith("gone.yml"), apps["multi-missing"])
    from app.core.compose_manager import find_other_compose_files
    twin, side = put(DATA / "twin/docker-compose.yml", "services:\n  a: {image: x}\n"), put(DATA / "twin/compose.yml", "services:\n  a: {cpus: 1}\n")
    before = find_other_compose_files(twin, ["twin"])
    docker_client.COMPOSE_SETS["twin"] = {"files": [twin, side], "project": "twin", "folder": str(DATA / "twin"), "portainer": False}
    check("C7 the app's own second file is not reported as a duplicate", before == [side] and find_other_compose_files(twin, ["twin"]) == [])
    from app.core import app_backup
    from app.core.docker_client import ComposeFilesError, check_compose_files

    def refused(fn, *a):
        try:
            fn(*a)
        except ComposeFilesError as exc:
            return str(exc)
        return ""

    # danh sách app được đọc lại giữa chừng: file override bị xoá / không đọc được image thì từ chối, không chạy một file
    captured = compose_cmd(base, "multi-real")
    os.rename(over, over + ".x")
    gone = [refused(compose_cmd, base, "multi-real")]
    list_all_apps(False)
    gone += [refused(compose_cmd, base, "multi-real"), refused(check_compose_files, captured, "multi-real")]
    os.rename(over + ".x", over)
    check("C8 a file that disappears later: refused and named, never run with one file", all(over in g for g in gone), gone)
    img = IMG.pop("img-multi-real")
    list_all_apps(False)
    check("C9 the image cannot be read for a moment: refused, and a command built earlier stays valid",
          refused(compose_cmd, base, "multi-real") and check_compose_files(captured) == captured)
    IMG["img-multi-real"] = img
    list_all_apps(False)
    check("C10 a file that is not one of the app's files is refused", "not one of them" in refused(compose_cmd, victim, "multi-real"))

    # khôi phục bản sao lưu: đúng bộ file hiện tại, hoặc từ chối
    old = put(STACK / "single/docker-compose.yml", "services:\n  web:\n    image: nginx:now\n")
    ran = []
    app_backup.subprocess = SimpleNamespace(run=lambda cmd, **_k: ran.append(cmd) or SimpleNamespace(returncode=0, stdout="", stderr=""))

    def restore(name, path, text, **meta):
        ran.clear()
        keep, log = Path(path).read_text(), []
        res = app_backup._restore_version(None, {"compose_path": path, "compose_text": text, "service": "web", **meta}, "", log, name)
        changed = Path(path).read_text() != keep
        Path(path).write_text(keep)
        return res, changed, log

    res, changed, _l = restore("multi-real", old, "services: {}\n")
    check("B1 backup of a single file elsewhere, app now runs from several: refused, nothing written", not res[0] and "now runs from" in res[1]
          and base in res[1] and not changed and not ran, (res, ran))
    res, changed, log = restore("multi-real", base, "services: {}\n")
    check("B2 backup of one of the current files: all current files are run", res[0] and changed and ran[0][:len(want)] == want
          and any("using the current ones" in x for x in log), (res, ran, log))
    res, changed, _l = restore("multi-missing", base, "services: {}\n", compose_files=[base, "/gone.yml"])
    check("B3 a file of the app is missing: refused", not res[0] and "cannot all be used" in res[1] and not changed and not ran, res)
    res, changed, _l = restore("real-old-compose", old, "services: {}\n", compose_files=[old, over])
    check("B4 backup of several files elsewhere, app now runs from one: refused", not res[0] and not changed and not ran, res)
    app_backup.subprocess = subprocess

    check("C3 a forged CasaOS project does not take the app's title", apps["evil-casa"]["title"] == "evil-casa")
    same = {"nginx": "docker.io/library/nginx", "docker.io/nginx:1": "docker.io/library/nginx", "a/b:1": "docker.io/a/b",
            "ghcr.io/a/b@sha256:0": "ghcr.io/a/b", "localhost:5000/x:1": "localhost:5000/x", "reg:5000/a/b": "reg:5000/a/b"}
    check("C4 image names are compared in full form", all(compose_owner.image_repo(k) == v for k, v in same.items()))


# ---------------------------------------------------------------- client giả trong bộ nhớ
class Box:
    def __init__(self, *conts):
        import docker
        self.nf = docker.errors.NotFound
        self.items, self.log = list(conts), []
        for c in self.items:
            c.box = self
        self.containers = SimpleNamespace(get=self.get, list=lambda all=True: list(self.items))
        self.images = SimpleNamespace(get=lambda ref: SimpleNamespace(id="sha256:new" if ref.endswith(":2") else "sha256:old", attrs={"Config": {}}))
        self.api = SimpleNamespace(start=lambda i: self.get(i).start(), remove_container=lambda i, force=False: self.get(i).remove())

    def get(self, key):
        for c in self.items:
            if key in (c.name, c.id):
                return c
        raise self.nf(f"no such container {key}")


class Cont:
    def __init__(self, name, cid, running, image="ex/app:1", img_id="sha256:old", **state):
        self.name, self.id = name, cid
        self.attrs = {"Id": cid, "Name": "/" + name, "Image": img_id, "Config": {"Image": image, "Labels": {}}, "HostConfig": {},
                      "State": {"Running": running, "Status": "running" if running else "exited", **state}}

    @property
    def status(self):
        return self.attrs["State"]["Status"]

    def _do(self, what):
        self.box.log.append(f"{what} {self.id}")

    def reload(self):
        pass

    def start(self):
        self._do("start")
        self.attrs["State"].update(Running=True, Status="running")

    def stop(self, timeout=0):
        self._do("stop")
        self.attrs["State"].update(Running=False, Status="exited")

    def rename(self, name):
        self._do("rename")
        self.name = name

    def remove(self, v=False, force=False):
        self._do("remove")
        self.box.items.remove(self)


# ---------------------------------------------------------------- 2. phục hồi theo dấu, không theo tên
async def t_recover():
    from app.core import run_manager as rm
    from app.core import run_pending, updater

    box = None
    rm._client = lambda: box
    pair = lambda: Box(Cont("foo", "foo-id", False), Cont("foo-amp-old", "mine", False))  # noqa: E731
    box = pair()
    check("R1 the user's own foo-amp-old and stopped foo are left alone", rm.recover_interrupted_sync() == [] and box.log == [], box.log)
    run_pending.save("foo", "foo-amp-old", "gone", True)
    box = pair()
    check("R2 a marker of another container does not count, and is cleaned up",
          rm.recover_interrupted_sync() == [] and box.log == [] and run_pending.load("foo") is None, box.log)
    run_pending.save("foo", "foo-amp-old", "mine", True)
    box = pair()
    lines = rm.recover_interrupted_sync()
    check("R3 a container kept by AppManager is restored and started", box.get("foo").id == "mine" and box.get("foo").status == "running"
          and len(box.items) == 1 and run_pending.load("foo") is None, (lines, box.log))
    run_pending.save("foo", "foo-amp-old", "mine", True, kept=True)
    box = pair()
    check("R4 rollback switched off: both containers stay as they were", rm.recover_interrupted_sync() == [] and box.log == [], box.log)
    run_pending.save("foo", "foo-amp-old", "foo-id", True)
    box = Box(Cont("foo", "foo-id", False))
    lines = rm.recover_interrupted_sync()
    check("R5 cut between stop and rename: the old container is started again", box.log == ["start foo-id"] and len(lines) == 1, (lines, box.log))

    # healthcheck chưa báo, vừa chạy, người dùng tắt, cố ý giữ
    from datetime import datetime, timedelta, timezone
    ago = lambda s: (datetime.now(timezone.utc) - timedelta(seconds=s)).isoformat()  # noqa: E731
    starting, healthy, sick = ({"Health": {"Status": x}} for x in ("starting", "healthy", "unhealthy"))

    def again(new, startup=False, keep_mark=False, **mark):
        nonlocal box
        box = Box(new, Cont("foo-amp-old", "mine", False))
        if not keep_mark:
            run_pending.save("foo", "foo-amp-old", "mine", True, **mark)
        return rm.recover_interrupted_sync(startup=startup)

    for start in (True, False):
        res = again(Cont("foo", "new", True, **starting), start)
        check(f"H1 healthcheck still starting: the old container is kept (startup={start})", res == [] and box.log == [] and run_pending.load("foo"), box.log)
    again(Cont("foo", "new", True, **sick), keep_mark=True)
    check("H2 it turns unhealthy later: the old container comes back", box.get("foo").id == "mine" and box.get("foo").status == "running", box.log)
    again(Cont("foo", "new", True, **healthy))
    check("H3 it turns healthy: only then the old one is removed", [c.id for c in box.items] == ["new"] and run_pending.load("foo") is None, box.log)
    again(Cont("foo", "new", True, StartedAt=ago(3)))
    quiet = box.log == []
    again(Cont("foo", "new", True, StartedAt=ago(60)))
    check("H4 no healthcheck: a container that just started is not trusted yet", quiet and [c.id for c in box.items] == ["new"], box.log)
    again(Cont("foo", "new", False, ExitCode=137, **starting))
    check("H5 the user stops the app while waiting: nothing is replaced, both are kept", box.log == [] and run_pending.load("foo")["kept"], box.log)
    for state in (starting, healthy, {}):
        again(Cont("foo", "new", True, **state), True, kept=True)
        if box.log:
            break
    check("K1 a container kept on purpose is never removed by recovery", box.log == [], box.log)
    again(Cont("foo", "new", False, ExitCode=1), True, done=True)
    check("K2 the new version already worked: a leftover does not bring the old one back", [c.id for c in box.items] == ["new"], box.log)
    again(Cont("foo", "new", False, Status="created"), True, keep_mark=run_pending.save("foo", "foo-amp-old", "mine", False) is None)
    check("K3 an app that was stopped is restored but not started", box.get("foo").id == "mine" and "start mine" not in box.log, box.log)
    box = Box(Cont("foo-amp-old", "mine12345678", False))
    run_pending.save("foo", "foo-amp-old", "mine12345678", True)
    rm.recover_interrupted_sync(startup=False)
    check("K6 the app was removed while waiting: it does not come back, the old container only gets a normal name",
          box.items[0].name == "foo-kept-mine1234" and box.log == ["rename mine12345678"] and run_pending.load("foo") is None, box.log)
    with run_pending.working("foo"):
        again(Cont("foo", "new", True, **sick), True)
    check("K4 recovery does not touch an app that is being changed", box.log == [], box.log)
    run_pending.clear("foo")

    async def fine(*_a, **_k):
        seen.append(run_pending.load("web"))
        return True, "ok"

    async def log(_t):
        pass

    def create(name, _built):
        c = Cont(name, "new-id", False, "ex/app:2", "sha256:new")
        c.box = box
        box.items.append(c)
        return c.id

    seen = []
    updater._wait_healthy, rm._create_sync = fine, create
    rm.build_create_config = lambda *_a, **_k: {"body": {"HostConfig": {}}, "extra_networks": {}}
    box = Box(Cont("web", "cid-old", True), Cont("web-amp-old", "mine", False))
    res = await rm.recreate_stream("web", "ex/app:2", log, pull=False)
    check("R6 update refuses a foreign web-amp-old before touching anything", not res["ok"] and "was not left by AppManager" in res["reason"]
          and box.log == [], (res, box.log))
    box = Box(Cont("web", "cid-old", True))
    res = await rm.recreate_stream("web", "ex/app:2", log, pull=False)
    check("R7 a normal update writes the marker first and removes it at the end", res["ok"] and seen and seen[0]["old_id"] == "cid-old"
          and run_pending.load("web") is None and [c.id for c in box.items] == ["new-id"], (res, seen, box.log))
    for label, cur, mark in (("kept on purpose", {}, {"kept": True}), ("the current one is not proven", starting, {})):
        box = Box(Cont("web", "cid-old", True, **cur), Cont("web-amp-old", "mine12345678", False))
        run_pending.save("web", "web-amp-old", "mine12345678", True, **mark)
        res = await rm.recreate_stream("web", "ex/app:2", log, pull=False)
        check(f"K5 next update, {label}: the earlier container gets a normal name instead of being deleted",
              res["ok"] and box.get("mine12345678").name == "web-kept-mine1234" and run_pending.load("web") is None, (res, box.log))
    box = Box(Cont("web", "cid-old", True))
    make = rm._create_sync
    rm._create_sync = lambda name, built: (make(name, built), box.get("new-id").attrs["State"].update(starting))[0]
    res = await rm.recreate_stream("web", "ex/app:2", log, pull=False)
    check("H6 update ends while the healthcheck is still starting: the old container stays available", res["ok"]
          and box.get("web-amp-old").id == "cid-old" and run_pending.load("web")["old_id"] == "cid-old", (res, box.log))
    box.get("new-id").attrs["State"]["Health"] = {"Status": "unhealthy"}
    updater.get_docker_client = lambda: box
    updater._RECOVERED = True  # lượt xem lại mỗi phút, không phải lúc khởi động
    updater.recover_and_record()
    from app.core.database import get_update_history
    top = get_update_history(1)[0]
    check("H7 unhealthy a minute later: rolled back and written to the history", box.get("web").id == "cid-old" and top["status"] == "rolled_back"
          and top["container_name"] == "web", (box.log, top))
    rm._create_sync = make

    # bản mới báo ổn rồi nhưng lúc sắp xoá container cũ lại không chắc: giữ container cũ + dấu
    def new_gone():
        box.items[:] = [c for c in box.items if c.id != "new-id"]

    def new_renamed():
        box.get("new-id").name = "web-renamed"

    def docker_down():
        real, box.containers.get = box.get, lambda _k: (_ for _ in ()).throw(ConnectionError("daemon is restarting"))
        restore.append(lambda: setattr(box.containers, "get", real))

    def state(**kw):
        return lambda: box.get("new-id").attrs["State"].update(kw)

    cases = {
        "removed": (True, new_gone, "web-kept-cid-old0"), "renamed": (True, new_renamed, "web-kept-cid-old0"),
        "Docker error that goes away": (True, docker_down, None), "crashed": (True, state(Running=False, Status="exited", ExitCode=1), "web"),
        "unhealthy": (True, state(**sick), "web"), "app was stopped, new one still starting": (False, state(Running=True, Status="running", **starting), "web-amp-old"),
        "app was stopped, Docker error": (False, docker_down, "web-amp-old"),
    }
    for label, (was, breaks, later) in cases.items():
        restore, said = [], []

        async def wait(*_a, breaks=breaks, **_k):
            breaks()
            return True, "ok"

        async def note(t):
            said.append(t)

        updater._wait_healthy = wait
        box = Box(Cont("web", "cid-old0", was))
        if not was:
            rm._create_sync = lambda name, built, breaks=breaks: (make(name, built), box.get("new-id").attrs["State"].update(Status="created"), breaks())[0]
        await rm.recreate_stream("web", "ex/app:2", note, pull=False)
        rm._create_sync = make
        kept = [c.name for c in box.items if c.id == "cid-old0"] == ["web-amp-old"] and run_pending.load("web")
        check(f"F1 the new container cannot be confirmed ({label}): the old one is kept with its marker", kept and "is kept for now" in "".join(said), (box.log, said))
        [f() for f in restore]
        if was and label.startswith("Docker"):
            box.get("new-id").attrs["State"]["StartedAt"] = ago(60)
        rm.recover_interrupted_sync(startup=False)
        now = next((c.name for c in box.items if c.id == "cid-old0"), None)
        check(f"F2 a minute later ({label}): {'removed' if later is None else 'now called ' + later}", now == later, (now, box.log))
        run_pending.clear("web")
    updater._wait_healthy = fine
    lim = updater._healthcheck_limit({"Interval": 30 * 10**9, "StartPeriod": 240 * 10**9, "Retries": 3})
    check("H8 a start_period over two minutes is waited for", lim == 365, lim)


async def t_update_files():
    """Cập nhật app nhiều file: override bị xoá giữa pull và up; danh sách app được đọc lại lúc đang rollback."""
    from app.core import docker_client as dc
    from app.core import updater

    base = put(STACK / "upd/docker-compose.yml", "services:\n  web:\n    image: nginx:1\n")
    over = put(STACK / "upd/over.yml", "services:\n  web:\n    environment: [A=1]\n")
    good = {"files": [base, over], "project": "upd", "folder": str(STACK / "upd"), "portainer": False, "problem": ""}
    info = {"name": "upd", "title": "upd", "compose_path": base, "service": "web", "image": "nginx:1", "image_id": "sha256:old", "manage": "compose",
            "target_tag": "2", "status": "running"}
    ran, said = [], []

    async def log(t):
        said.append(t)

    async def checked(*_a):
        pass

    async def bad(*_a, **_k):
        return False, "crashed"

    updater.get_app_by_name = lambda _n: dict(info)
    updater._container_attrs_sync = lambda _n: {}
    updater.check_one_app_by_name = checked
    updater._probe_container_sync = lambda _n: None
    updater._diagnostics_sync = lambda *_a: ""
    updater._retag_image_sync = lambda *_a: ""
    updater._wait_healthy = bad
    set_setting("backup_before_update", "false")

    def runner(on):
        async def run(cmd, _cwd, _log):
            ran.append(cmd)
            on(cmd)
            return 0
        return run

    dc.COMPOSE_SETS["upd"] = good
    updater._run_cmd_stream = runner(lambda c: os.rename(over, over + ".x") if "pull" in c else None)
    res = await updater._update_app_stream_impl("upd", log)
    check("G1 the second file disappears during the pull: `up` is not run and the tag is put back", not res["ok"] and over in res["error"]
          and [c[-2] for c in ran] == ["pull"] and "nginx:1" in Path(base).read_text(), (res, ran))
    os.rename(over + ".x", over)
    ran.clear()
    updater._run_cmd_stream = runner(lambda c: dc.COMPOSE_SETS.update(upd={**good, "problem": "image cannot be read"}) if "up" in c else None)
    await updater._update_app_stream_impl("upd", log)
    check("G2 pull, up and rollback all use the same files even when the app list changes meanwhile", len(ran) == 3
          and "--force-recreate" in ran[2] and all(c[c.index("-f"):][:4] == ["-f", base, "-f", over] for c in ran), ran)
    dc.COMPOSE_SETS["upd"] = good
    ran.clear()
    updater._run_cmd_stream = runner(lambda c: os.rename(over, over + ".x") if "up" in c else None)
    res = await updater._update_app_stream_impl("upd", log)
    check("G3 the file disappears after `up`: no rollback with one file, and the reason is given", len(ran) == 2 and over in res.get("error", "") + "".join(said), (res, ran))


# ---------------------------------------------------------------- 3. tự cập nhật bị cắt ngang
def t_self():
    from app import self_update_helper as h

    h.wait_healthy = lambda *_a: (True, "Web UI answers")
    path = put(STACK / "self/docker-compose.yml", "EDITED\n")
    for name, mode, old_id, cid, img, status, restored in (
        ("cut before anything changed", "update", "old", "old", "sha256:old", "failed", True),
        ("job of an older version (no id)", "update", "", "old", "sha256:old", "failed", True),
        ("the new version runs", "update", "old", "new", "sha256:new", "success", False),
        ("cut during the rollback", "update", "old", "new2", "sha256:old", "rolled_back", False),
        ("compose edit not applied", "recreate", "old", "old", "sha256:old", "failed", True),
        ("compose edit applied", "recreate", "old", "new", "sha256:old", "success", False),
    ):
        Path(path).write_text("EDITED\n")
        job = {"container": "app", "mode": mode, "old_container_id": old_id, "old_image_id": "sha256:old",
               "compose_path": path, "compose_original": "ORIGINAL\n"}
        h.recover_interrupted(Box(Cont("app", cid, True, img_id=img)), job)
        res = json.loads(h.RESULT_FILE.read_text())
        check(f"S1 interrupted self-update, {name}: {status}", res["status"] == status
              and (Path(path).read_text() == "ORIGINAL\n") == restored, res)
    for label, mark in (("same image, no record", None), ("record of another container", "else"), ("recorded by AppManager", "mine")):
        box = Box(Cont("app", "old", True), Cont("app-amp-old", "mine", False))
        h.LEFTOVER_FILE.unlink(missing_ok=True)
        if mark:
            h.LEFTOVER_FILE.write_text(json.dumps({"name": "app-amp-old", "id": mark}))
        msg = h.clear_stale(box, "app", "app-amp-old")
        check(f"S3 leftover of a self-update, {label}", (box.log == ["remove mine"] and not msg) if mark == "mine" else (box.log == [] and "not left by AppManager" in msg), (msg, box.log))
    for oid, gone in (("mine", True), ("", False)):
        box = Box(Cont("app", "new", True, img_id="sha256:new"), Cont("app-amp-old", "mine", False))
        h.recover_interrupted(box, {"container": "app", "mode": "update", "old_container_id": oid, "old_image_id": "sha256:old", "run_body": {}})
        check(f"S4 after an interruption only the recorded container is removed (id {'known' if oid else 'unknown'})", (len(box.items) == 1) == gone, box.log)
    check("S5 the helper runs every compose file it was given", h.base_cmd({"compose_cmd": ["docker", "compose", "-f", "a", "-f", "b"], "compose_path": "a"})[-1] == "b"
          and h.base_cmd({"compose_path": "a"}) == ["docker", "compose", "-f", "a"])
    box = Box(Cont("app", "old", True), Cont("app-amp-old", "mine", False, "nginx:1"))
    h.run_mode(box, {"container": "app", "mode": "recreate", "run_body": {}})
    res = json.loads(h.RESULT_FILE.read_text())
    check("S2 a foreign app-amp-old stops the self-update before anything is touched", res["status"] == "failed" and box.log == [], (res, box.log))


# ---------------------------------------------------------------- 4. gỡ app
async def t_uninstall():
    from app.core import appdata_remove as ar
    from app.core import compose_manager as cm
    from app.core import docker_client as dc

    async def gone(name, binds, folder, users=None):
        for b in binds:
            put(DATA / b / "f", "x")
        me = Cont(name, "me", True)
        me.stop = me.remove = lambda **_k: None
        me.attrs["Mounts"] = [{"Type": "bind", "Source": str(DATA / b)} for b in binds]
        box = Box(me)
        for other, src in (users or {}).items():
            c = Cont(other, other, True)
            c.box = box
            c.attrs["Mounts"] = [{"Type": "bind", "Source": str(src)}]
            box.items.append(c)
        dc.get_docker_client = cm.get_docker_client = lambda: box
        cm.get_app_by_name = lambda n: {"name": n, "title": n, "appdata_path": str(DATA / folder), "image": "x"}
        ck = await cm.uninstall_check(name)
        r = await cm.uninstall_app(name, remove_compose=False, remove_appdata=True, confirm_name=name)
        return ck, r["logs"]

    _ck, log = await gone("web", ["web/config"], "web", {"files": DATA, "root": "/"})
    check("U1 the app's own folder is deleted (a file manager mounting all of AppData does not count)", not (DATA / "web").exists() and "Deleted" in log, log)
    put(DATA / "media/films/a.mkv", "film")
    ck, log = await gone("web", ["media/web"], "media")
    check("U2 folder shared by its parent: only the app's sub-folder goes", not (DATA / "media/web").exists() and (DATA / "media/films/a.mkv").exists()
          and ck["appdata_delete"] == [str(DATA / "media/web")], (ck, log))
    ck, log = await gone("web", ["web"], "web", {"db": DATA / "web/sub"})
    check("U3 used by another container: kept, and the plan says so", (DATA / "web/f").exists() and ck["appdata_users"] == ["db"]
          and "also used by db" in log and "Deleted" not in log, (ck, log))
    real = ar.mounts_under
    ar.mounts_under = lambda f: [f + "/usb"]
    _ck, log = await gone("web", ["web"], "web")
    check("U4 a disk mounted inside: kept", (DATA / "web/f").exists() and "is mounted there" in log, log)
    ar.mounts_under = real
    table = put(S / "mountinfo", "1 0 8:1 / / rw - ext4 a rw\n2 1 8:2 /x /nowhere/app/my\\040disk rw - ext4 b rw\n3 1 8:2 /x /nowhere/apple rw - ext4 b rw\n")
    check("U5 the mount table is read correctly", ar.mounts_under("/nowhere/app", table) == ["/nowhere/app/my disk"])
    rmtree, ar.shutil.rmtree = ar.shutil.rmtree, lambda _p: (_ for _ in ()).throw(OSError("read-only file system"))
    _ck, log = await gone("web", ["web"], "web")
    ar.shutil.rmtree = rmtree
    check("U6 a failed delete is not reported as deleted", "read-only file system" in log and "Deleted" not in log, log)


# ---------------------------------------------------------------- 5. ghi file compose
async def t_write():
    from app.core import compose_manager as cm
    from app.core.safe_write import write_over, write_text

    p, victim = Path(put(STACK / "w/docker-compose.yml", "old")), Path(put(STACK / "other/docker-compose.yml", "victim"))
    p.chmod(0o600)
    ino = p.stat().st_ino
    write_text(p, "new")
    check("W1 written to a new file and swapped in, permissions kept", p.read_text() == "new" and p.stat().st_ino != ino and p.stat().st_mode & 0o777 == 0o600)
    p.unlink()
    p.symlink_to(victim)
    try:
        write_text(p, "x")
        refused = False
    except OSError:
        refused = True
    write_over(p, "bak")
    check("W2 never writes through a link", refused and victim.read_text() == "victim" and not p.is_symlink())
    check("W3 no temporary files left", not list(p.parent.glob(".*")))

    # thư mục trên đường dẫn là symlink
    disk = S / "disk"
    (disk / "big").mkdir(parents=True, exist_ok=True)
    (DATA / "app1/stack").mkdir(parents=True, exist_ok=True)
    put(DATA / "victim/docker-compose.yml", "victim")
    links = {"to another app": (DATA / "link1", DATA / "victim"), "inside the app's folder": (DATA / "app1/stack/in", disk / "big"),
             "outside AppData, to a neighbour": (STACK / "link2", STACK / "other"), "app moved to another disk": (DATA / "big", disk / "big")}
    for label, (link, target) in links.items():
        if not link.is_symlink():
            link.symlink_to(target)
        errs = []
        for fn in (write_text, write_over):
            try:
                fn(link / "docker-compose.yml", "written")
            except OSError as exc:
                errs.append(str(exc))
        good = label == "app moved to another disk"
        check(f"W6 the folder is a link, {label}: {'written' if good else 'refused'}", len(errs) == (0 if good else 2)
              and all(str(link) in e for e in errs) and ("written" in [f.read_text() for f in target.glob("*.yml")]) == good, errs)
        if good:
            (target / "docker-compose.yml").unlink()
    put(DATA / "same/f", "")
    for label, link, target, good in (
        ("from outside into AppData", STACK / "link3", DATA / "victim", False),
        ("from outside, deeper on the path", STACK / "own/link4", DATA, False),
        ("from the CasaOS folder to another app", CASA / "evil", DATA / "victim", False),
        ("from the CasaOS folder to the same app", CASA / "same", DATA / "same", True),
    ):
        link.parent.mkdir(parents=True, exist_ok=True)
        if not link.is_symlink():
            link.symlink_to(target)
        p2 = link / ("victim/docker-compose.yml" if target == DATA else "docker-compose.yml")
        err = ""
        try:
            write_text(p2, "through")
        except OSError as exc:
            err = str(exc)
        check(f"W9 {label}: {'written' if good else 'refused'}", (not err) == good and (DATA / "victim/docker-compose.yml").read_text() == "victim", err)
    old_root, moved = os.environ["APPDATA_DIR"], S / "moved"
    if not moved.is_symlink():
        moved.symlink_to(DATA)
    os.environ["APPDATA_DIR"] = str(moved)
    write_text(moved / "app1/docker-compose.yml", "ok")
    os.environ["APPDATA_DIR"] = old_root
    check("W7 AppData itself may be a link", (DATA / "app1/docker-compose.yml").read_text() == "ok")

    # nhiều file, lệnh docker compose thật (`config` không cần daemon)
    from app.core import docker_client
    if shutil.which("docker") and subprocess.run(["docker", "compose", "version"], capture_output=True).returncode == 0:
        base = put(STACK / "real/docker-compose.yml", "services:\n  web:\n    image: nginx:1\n")
        over = put(STACK / "real/over.yml", "services:\n  web:\n    environment: {A: kept}\n")
        docker_client.COMPOSE_SETS["real"] = {"files": [base, over], "project": "real", "folder": str(STACK / "real"), "portainer": False}
        out = subprocess.run([*docker_client.compose_cmd(base, "real"), "config"], capture_output=True, text=True).stdout
        alone = await cm.validate_compose_yaml(Path(over).read_text(), str(STACK / "real"))
        both = await cm.validate_compose_yaml(Path(over).read_text(), str(STACK / "real"), "real", over)
        check("W8 real docker compose: settings of the second file are kept, and it is checked together with the first",
              "A: kept" in out and "nginx:1" in out and not alone[0] and both[0], (out, alone, both))

    async def valid(*_a):
        return True, ""

    cm.validate_compose_yaml = valid
    cm._container_attrs_sync = lambda _n: {}
    cm.get_app_by_name = lambda n: {"name": n, "compose_path": str(p), "manage": "compose"}
    p.write_text("services: {}\n")
    real = cm.write_over
    cm.write_over = lambda *_a: (_ for _ in ()).throw(OSError("No space left on device"))
    res = await cm.save_and_apply_compose("web", "services: {a: {image: x}}\n")
    cm.write_over = real
    check("W4 no backup possible: nothing is changed", not res["ok"] and "nothing was changed" in res["error"] and p.read_text() == "services: {}\n", res)
    p.unlink()
    p.symlink_to(victim)
    ok, why = await cm._restore_previous_compose("web", str(p), "good", 1, [])
    check("W5 a compose file that cannot be written back is not reported as restored", not ok and why.startswith(cm._NOT_RESTORED) and victim.read_text() == "victim", why)


# ---------------------------------------------------------------- 6. YAML tự trỏ vào mình
def t_yaml():
    from app.core.compose_lint import lint, locate_compose_error
    from app.core.compose_manager import merge_ui_into_yaml, parse_yaml_to_ui

    bomb = "a0: &a0 [x, x, x, x, x, x, x, x, x]\n" + "".join(f"a{i}: &a{i} [{', '.join([f'*a{i - 1}'] * 9)}]\n" for i in range(1, 12))
    for name, text in {
        "merge": "services: &s\n  web:\n    image: nginx\n    <<: *s\n",
        "value": "services:\n  web: &w\n    image: nginx\n    environment: *w\n",
        "list": "services:\n  web:\n    image: nginx\n    ports: &p\n      - *p\n",
        "bomb": bomb + "services:\n  web: {image: x}\n",
    }.items():
        t0, errs = time.time(), []
        for fn in (parse_yaml_to_ui, lambda t: merge_ui_into_yaml(t, {})):
            try:
                fn(text)
            except RecursionError:
                pass
            except Exception as exc:
                errs.append(str(exc))
        problems = lint(text)
        locate_compose_error(text, "services.web.ports.0 bad")
        check(f"Y1 {name}: reported as a YAML error with its line", len(errs) == 2 and all("alias" in e for e in errs) and problems
              and problems[0]["sev"] == "error" and "alias" in problems[0]["msg"] and time.time() - t0 < 5, (errs, problems))
    again = "x: &a\n  y: &a 1\n  z: *a\nservices:\n  a:\n    image: x\n"
    check("Y3 an anchor name used twice is not a loop", not [p for p in lint(again) if p["sev"] == "error"], lint(again))
    nested = "\n".join("  " * i + "a:" for i in range(400))
    for label, text in (("brackets", "x: " + "[" * 3000 + "]" * 3000), ("maps", "x: " + "{a: " * 2000 + "1" + "}" * 2000), ("indentation", nested)):
        p = lint(f"services:\n  a:\n    image: x\n{text}\n")
        check(f"Y4 too many nested levels ({label}): an error with its line", p and "too many nested levels" in p[0]["msg"] and p[0]["line"] >= 4, p[:1])
    ok = "x-e: &e\n  A: 1\nservices:\n  a:\n    image: x\n    environment: *e\n  b:\n    image: x\n    environment:\n      <<: *e\n"
    check("Y2 normal anchors still work", not [p for p in lint(ok) if p["sev"] == "error"], lint(ok))


# ---------------------------------------------------------------- 7. thông báo
def t_notify():
    from app.core import notify, webpush

    got, release = [], threading.Event()

    def send(ch, title, *_a):
        if ch["id"] == "s":
            release.wait(10)
        got.append(title)
        return True, "HTTP 200"

    notify._run_send = send
    ev = {"id": "s", "type": "webhook", "config": {}}, {"id": "f", "type": "webhook", "config": {}}
    notify._save_channels(list(ev))
    for t in ("one", "two", "three"):
        notify._enqueue(ev[0], t, "", "update_available", {})
    time.sleep(0.2)  # "one" đang gửi
    notify._enqueue(ev[0], "urgent", "", next(iter(notify.CRITICAL)), {})
    notify._enqueue(ev[1], "quick", "", "update_available", {})
    time.sleep(0.5)
    check("N1 a stuck channel does not hold back the others", got == ["quick"], got)
    release.set()
    notify.wait_idle(10)
    check("N2 critical messages go first within a channel", got == ["quick", "one", "urgent", "two", "three"], got)
    check("N3 the last result of every channel is kept", all((c.get("last") or {}).get("ok") for c in notify.channels()), notify.channels())
    notify._sending.add("c")
    notify._enqueue({"id": "c"}, "crit", "", next(iter(notify.CRITICAL)), {})
    for _ in range(notify.MAX_QUEUED + 50):
        notify._enqueue({"id": "c"}, "x", "", "update_available", {})
    q = notify._queues["c"]
    check("N4 the queue is bounded and keeps critical messages", len(q) == notify.MAX_QUEUED and q[0][1] == "crit", len(q))
    sub = {"id": "1", "endpoint": "https://push.example/send/SECRETTOKEN123", "auth": "AUTHSECRET99",
           "last_error": "POST https://push.example/send/SECRETTOKEN123 AUTHSECRET99 failed"}
    e = webpush.public_sub(sub)["last_error"]
    check("N5 an old Web Push error is shown without its secrets", "SECRET" not in e and "failed" in e, e)
    set_setting(webpush.SUBS_SETTING, json.dumps([{**sub, "id": str(i)} for i in range(20)]))
    ts = [threading.Thread(target=webpush._mark, args=(str(i), False, f"e{i}")) for i in range(20)]
    [t.start() for t in ts]
    [t.join() for t in ts]
    subs = json.loads(get_setting(webpush.SUBS_SETTING, "[]"))
    check("N6 results of devices written at the same time are all kept", [s["last_error"] for s in subs] == [f"e{i}" for i in range(20)], subs)


# ---------------------------------------------------------------- 8. log
def t_logs():
    from app.core import docker_client as dc
    from app.core import logs

    logs.get_docker_client = REAL_CLIENT
    dc.get_docker_client = REAL_CLIENT
    CONT.clear()
    cont("x", "x")
    line = ("é" * 4000 + "\n").encode()
    frame = lambda b, n=None: b"\1\0\0\0" + (len(b) if n is None else n).to_bytes(4, "big") + b  # noqa: E731
    LOGS["gen"] = lambda: iter([frame(line)] * 3000 + [frame(b"last\n")])  # ≈ 24 MB
    r = logs.fetch("x", "all", limit=5000)
    check("L1 a huge log is cut to its newest part", r["capped"] and r["truncated"] and len(r["text"].encode()) <= logs.MAX_TEXT
          and r["text"].endswith("\nlast\n") and "\ufffd" not in r["text"] and 1000 < r["scanned"] <= logs.MAX_BYTES // len(line) + 2,
          (r["scanned"], r["capped"], len(r["text"])))
    LOGS["gen"] = lambda: iter([frame(b"tail\n", 0xFFFFFFFF)])
    check("L2 a frame that claims 4 GB does not reserve memory", logs.fetch("x", "all")["text"] == "tail\n")
    LOGS["gen"] = lambda: iter([frame(b"a" * (1 << 20))] * 8)
    _n, gen = logs.download("x", "all")
    out = b"".join(gen)
    check("L3 a line that never ends is broken up while downloading", max(map(len, out.split(b"\n"))) <= logs.MAX_LINE + 65536 and out.count(b"a") >= 8 << 20)
    LOGS["gen"] = lambda: iter([frame(b"one\nERROR two\n")[:11], frame(b"one\nERROR two\n")[11:], frame(b"three")])
    r = logs.fetch("x", "all")
    check("L4 ordinary logs are unchanged", r["text"] == "one\nERROR two\nthree\n" and not r["capped"] and not r["truncated"], r)
    check("L5 the download has every line", b"".join(logs.download("x", "all", level="error")[1]).endswith(b"ERROR two\n"))
    for label, blob in (("without a line break", b"a" * (20 << 20)), ("ending with a line break", b"a" * (20 << 20) + b"\n")):
        LOGS["gen"] = lambda blob=blob: iter([frame(b"old\n"), frame(blob)])
        r = logs.fetch("x", "all")
        check(f"L7 one line of 20 MB {label}: its end is shown, at most 4 MB", logs.MAX_TEXT - 8 < len(r["text"].encode()) <= logs.MAX_TEXT
              and r["capped"] and r["truncated"], (len(r["text"]), r["capped"], r["truncated"]))
    LOGS["gen"] = lambda: iter([frame(b"before\n"), frame("é".encode() * (3 << 20) + b"\n")])
    r = logs.fetch("x", "all")
    check("L8 the cut never splits a character", len(r["text"].encode()) <= logs.MAX_TEXT and "\ufffd" not in r["text"] and r["truncated"], len(r["text"]))
    CONT["id-x"]["Config"]["Tty"] = True
    LOGS["gen"] = lambda: iter([b"plain \xc3", b"\xa9\n"])
    check("L6 containers with a terminal", logs.fetch("x", "all")["text"] == "plain é\n")


# ---------------------------------------------------------------- 9. lịch chạy: đổi lịch khi việc đang chạy
def t_sched():
    from apscheduler.schedulers.background import BackgroundScheduler

    s, active, peak = BackgroundScheduler(), [0], [0]

    def job():
        active[0] += 1
        peak[0] = max(peak[0], active[0])
        time.sleep(0.3)
        active[0] -= 1

    s.start()
    for _ in range(8):
        s.add_job(job, "interval", seconds=0.05, id="auto", replace_existing=True, max_instances=1)
        time.sleep(0.12)
    s.shutdown()
    check("J1 saving the schedule while the job runs does not start it twice", peak[0] == 1, peak)


from app.core import docker_client as _dc  # noqa: E402

REAL_CLIENT = _dc.get_docker_client
import logging  # noqa: E402

logging.getLogger("apscheduler").setLevel(logging.ERROR)
logging.getLogger("app.core.notify").setLevel(logging.ERROR)
for test in (t_owner, t_recover, t_update_files, t_self, t_uninstall, t_write, t_yaml, t_notify, t_logs, t_sched):
    try:
        r = test()
        if asyncio.iscoroutine(r):
            asyncio.run(r)
    except Exception as exc:
        import traceback
        traceback.print_exc()
        check(f"{test.__name__} ran to the end", False, repr(exc))
print(f"\nSUMMARY {sum(RESULTS)} / {len(RESULTS)}")
sys.exit(0 if all(RESULTS) else 1)
