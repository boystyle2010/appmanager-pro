"""D — bước 3.8: kiểm tra compose khi gõ (`/api/compose/lint`), dọn Docker (`/api/system/prune`), thiết lập thư mục Data
(`/api/setup/data-*`). Docker thật: container "appmanager-pro" GIẢ (image python:3.13-alpine + binary amp tĩnh, để container
phụ quét ổ đĩa chạy được ở cả 2 bản) có bind mount cùng đường dẫn + nhãn Compose, app Compose giả đọc được / chưa đọc được
compose. KHÔNG thử thêm / gỡ thư mục thật (cần container phụ tự cập nhật — bước 4.6). Cần Docker + Go."""
import json
import os
import shutil
import subprocess
import tempfile
import time

import dockerfix
from lib import ROOT, Server, check, summary

PW = "Admin-Passw0rd!1"
P = "ampd-"
OWN = "appmanager-pro"
BUSY = "mirror.gcr.io/library/busybox:1.36"
D = tempfile.mkdtemp(prefix="amp-dt-")
APPS, OTHER, AMP = f"{D}/apps", f"{D}/other", f"{D}/amp"
IMG = "ampd-own:test"


def sh(*a, check_=True):
    r = subprocess.run(list(a), capture_output=True, text=True)
    if check_ and r.returncode:
        raise RuntimeError(f"{a}: {r.stderr}")
    return r.stdout.strip()


def cleanup():
    for n in sh("docker", "ps", "-a", "--format", "{{.Names}}").splitlines():
        if n.startswith(P) or n in (OWN, "appmanager-pro-data-scan"):
            sh("docker", "rm", "-f", n, check_=False)


def audit_last(srv, action):
    rows = srv.sql("SELECT username, target, detail, ok FROM audit_log WHERE action=? ORDER BY id DESC LIMIT 1", (action,))
    return rows[0] if rows else None


LINT_SAMPLE = """services:
  web:
    imag: nginx
    restart: alwys
    ports:
      - "70000:80"
      - target: 80
        published: abc
    depends_on: [db, cache]
    environment:
      A:
        - x
  db:
    image: postgres
    foo: 1
"""

M = Server()
try:
    c = M.client()
    assert c.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200
    for u, role in (("oper", "operator"), ("view", "viewer")):
        c.post("/api/users", json={"new": True, "username": u, "password": PW, "role": role})
    op, vw = M.client(), M.client()
    op.post("/api/auth/login", json={"username": "oper", "password": PW})
    vw.post("/api/auth/login", json={"username": "view", "password": PW})
    tok_up = c.post("/api/tokens", json={"name": "up", "scope": "update"}).json()["token"]
    tu = M.client(headers={"Authorization": f"Bearer {tok_up}"})

    # ---------------------------------------------------------------- compose lint (không cần Docker)
    r = c.post("/api/compose/lint", json={"raw_yaml": LINT_SAMPLE})
    ps = r.json().get("problems", [])
    want = [
        (3, 5, 4, "error", "unknown_key_fix", {"key": "imag", "where": "service 'web'", "fix": "image"}, {"line": 3, "col": 5, "len": 4, "text": "image"}),
        (4, 14, 5, "error", "bad_value_fix", {"key": "restart", "value": "alwys", "options": "no, always, on-failure, unless-stopped", "fix": "always"},
         {"line": 4, "col": 14, "len": 5, "text": "always"}),
        (6, 9, 10, "error", "bad_port_short", {"value": "70000:80"}, None),
        (8, 20, 3, "error", "bad_port", {"value": "abc"}, None),
        (9, 17, 2, "warning", "unknown_service", {"name": "db"}, None) if False else None,
    ]
    got = [(p["line"], p["col"], p["len"], p["sev"], p["code"], p["params"], p.get("fix")) for p in ps]
    check("D-lint-01", "lint: unknown key → fix, bad restart → fix (keeps quotes), bad short / long port, unknown depends_on, nested env, order",
          r.status_code == 200 and list(r.json()) == ["problems"] and got[:4] == [w for w in want if w][:4]
          and [p["code"] for p in ps] == ["unknown_key_fix", "bad_value_fix", "bad_port_short", "bad_port", "unknown_service", "env_nested",
                                         "unknown_key"]
          and ps[4]["params"] == {"name": "cache"} and ps[4]["sev"] == "warning" and ps[6]["params"] == {"key": "foo", "where": "service 'db'"}
          and list(ps[0]) == ["line", "col", "len", "sev", "code", "params", "msg", "fix"]
          and ps[0]["msg"] == "Unknown key 'imag' in service 'web'. Did you mean 'image'?", json.dumps(ps))
    r = c.post("/api/compose/lint", json={"raw_yaml": "services:\n  web:\n    image: a\n    ports: x: y\n"})
    p0 = (r.json()["problems"] or [{}])[0]
    check("D-lint-02", "YAML syntax error → code yaml_mapping at the right line / col (detail text may differ)",
          (p0.get("line"), p0.get("col"), p0.get("code"), p0.get("sev")) == (4, 13, "yaml_mapping", "error"), r.text)
    r = c.post("/api/compose/lint", json={"raw_yaml": "services:\n\tweb:\n    image: a\n"})
    check("D-lint-03", "tab indent → one 'tab' problem with fix (YAML error at the same place merged)",
          r.json()["problems"] == [{"line": 2, "col": 1, "len": 1, "sev": "error", "code": "tab", "params": {},
                                    "msg": "Use spaces, not tabs, to indent YAML.", "fix": {"line": 2, "col": 1, "len": 1, "text": "  "}}], r.text)
    r = c.post("/api/compose/lint", json={"raw_yaml": "services:\n  web:\n    image: a\n    image: b\n"})
    check("D-lint-04", "duplicate key → dup_key on the second key with ruamel's message",
          r.json()["problems"] == [{"line": 4, "col": 5, "len": 5, "sev": "error", "code": "dup_key",
                                    "params": {"detail": 'found duplicate key "image" with value "b" (original value: "a")'},
                                    "msg": 'YAML: found duplicate key "image" with value "b" (original value: "a")'}], r.text)
    big = "services:\n  web:\n    imag: x\n" + "#" * (512 * 1024)
    r1 = c.post("/api/compose/lint", json={"raw_yaml": big})
    r2 = c.post("/api/compose/lint", json={})
    r3 = c.post("/api/compose/lint", json={"raw_yaml": ""})
    head = "services:\n  web:\n    imag: x\n# "
    edge = head + "é" * (512 * 1024 - len(head))      # đúng 512K KÝ TỰ (nhiều byte hơn) → vẫn kiểm tra
    r4 = c.post("/api/compose/lint", json={"raw_yaml": edge})
    check("D-lint-05", "> 512K characters → no check; exactly 512K characters → checked; missing raw_yaml → 422; empty → 'empty'",
          r1.json() == {"problems": []} and r2.status_code == 422
          and [p["code"] for p in r4.json()["problems"]] == ["unknown_key_fix"]
          and [p["code"] for p in r3.json()["problems"]] == ["empty"], r1.text[:200] + r2.text + r3.text)
    codes = (op.post("/api/compose/lint", json={"raw_yaml": "a: 1"}).status_code, vw.post("/api/compose/lint", json={"raw_yaml": "a: 1"}).status_code,
             tu.post("/api/compose/lint", json={"raw_yaml": "a: 1"}).status_code)
    check("D-lint-06", "lint: operator / viewer / update Token → 403 (compose editing is for administrators)", codes == (403, 403, 403), str(codes))

    if not dockerfix.docker_ok():
        print("skip: Docker not available")
        summary()

    # ---------------------------------------------------------------- prune
    cleanup()
    bd = tempfile.mkdtemp(prefix="amp-dt-b-")
    with open(f"{bd}/Dockerfile", "w") as fh:   # build không gắn tag → image "lơ lửng" (<none>)
        fh.write(f"FROM {BUSY}\nRUN echo {time.time()} > /v\n")
    sh("docker", "build", "-q", bd)
    sh("docker", "create", "--name", P + "stopped", BUSY, "true")
    sh("docker", "tag", BUSY, "ampd-keep:test")             # có tag, không container nào dùng → dọn mặc định phải giữ
    r = c.post("/api/system/prune", json={"prune_images": True, "prune_build_cache": True, "prune_containers": True})
    j = r.json()
    kept = subprocess.run(["docker", "image", "inspect", "ampd-keep:test"], capture_output=True).returncode == 0
    sh("docker", "rmi", "ampd-keep:test", check_=False)
    check("D-prune-01", "prune: {ok, freed_bytes, freed_display, details {containers, images, build_cache}, storage}; dangling image + stopped container removed",
          r.status_code == 200 and list(j) == ["ok", "freed_bytes", "freed_display", "details", "storage"]
          and list(j["details"]) == ["containers", "images", "build_cache"] and j["details"]["containers"]["removed"] >= 1
          and j["details"]["images"]["removed"] >= 1 and list(j["details"]["build_cache"]) == ["freed"]
          and isinstance(j["freed_bytes"], int) and j["freed_display"].endswith("B")
          and list(j["storage"])[:2] == ["total_reclaimable_bytes", "total_reclaimable"]
          and subprocess.run(["docker", "inspect", P + "stopped"], capture_output=True).returncode != 0
          and kept, f"kept tagged unused image={kept} " + r.text[:600])
    a = audit_last(M, "prune")
    check("D-prune-02", "audit prune 'Freed …' ok", a is not None and a[0] == "admin" and a[2] == "Freed " + j.get("freed_display", "?") and a[3] == 1, str(a))
    r = c.post("/api/system/prune", json={"prune_images": False, "prune_build_cache": False})
    check("D-prune-03", "nothing selected → details {} and 0 B", r.json()["details"] == {} and r.json()["freed_bytes"] == 0
          and r.json()["freed_display"] == "0 B", r.text[:300])
    sh("docker", "create", "--name", P + "vol", "-v", "/amp-anon", BUSY, "true")   # volume ẩn danh
    vol = sh("docker", "inspect", "-f", "{{range .Mounts}}{{.Name}}{{end}}", P + "vol").strip()
    sh("docker", "rm", P + "vol")                                                  # bỏ container, giữ volume
    r = c.post("/api/system/prune", json={"prune_images": False, "prune_build_cache": False, "prune_volumes": True})
    jv = r.json()
    check("D-prune-06", "prune_volumes → details.volumes {removed ≥ 1, freed}; anonymous volume gone",
          list(jv["details"]) == ["volumes"] and list(jv["details"]["volumes"]) == ["removed", "freed"]
          and jv["details"]["volumes"]["removed"] >= 1
          and subprocess.run(["docker", "volume", "inspect", vol], capture_output=True).returncode != 0, r.text[:300])
    r1, r2 = c.post("/api/system/prune"), vw.post("/api/system/prune", json={})
    check("D-prune-04", "no body → 422; viewer → 403", r1.status_code == 422 and r2.status_code == 403, r1.text + r2.text)
    M2 = Server(DOCKER_HOST="unix:///nonexistent/docker.sock")
    try:
        c2 = M2.client()
        c2.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW})
        r = c2.post("/api/system/prune", json={})
        a = audit_last(M2, "prune")
        check("D-prune-05", "Docker unreachable → 500 'Prune failed: …' + audit ok=0",
              r.status_code == 500 and r.json()["detail"].startswith("Prune failed: ") and a is not None and a[3] == 0, r.text)
    finally:
        M2.destroy()

    # ---------------------------------------------------------------- data setup
    r = c.get("/api/setup/data-status")
    j = r.json()
    check("D-data-01", "not in Docker (no own container) → available false + reason, dismissed / prompt",
          list(j) == ["available", "needs_setup", "reason", "dismissed", "prompt"] and j["available"] is False
          and j["reason"].startswith("Not running in Docker (") and j["prompt"] is False, r.text)
    codes = (vw.get("/api/setup/data-status").status_code, op.get("/api/setup/data-status").status_code,
             tu.get("/api/setup/data-status").status_code)
    check("D-data-02", "data setup: viewer / operator → 403; update Token (owner = admin, GET) → 200", codes == (403, 403, 200), str(codes))

    # image cho container "appmanager-pro" giả: python (container phụ của bản Python) + amp tĩnh (bản Go)
    ib = tempfile.mkdtemp(prefix="amp-dt-i-")
    subprocess.run(["go", "build", "-o", f"{ib}/amp", "./cmd/amp"], cwd=ROOT / "go", check=True, env={**os.environ, "CGO_ENABLED": "0"})
    with open(f"{ib}/Dockerfile", "w") as fh:
        fh.write("FROM mirror.gcr.io/library/python:3.13-alpine\nCOPY amp /usr/local/bin/amp\n")
    sh("docker", "build", "-q", "-t", IMG, ib)
    for d in (f"{APPS}/a", f"{APPS}/c", f"{OTHER}/b", AMP):
        os.makedirs(d, exist_ok=True)
    for f in (f"{APPS}/a/docker-compose.yml", f"{APPS}/c/compose.yaml", f"{OTHER}/b/compose.yml", f"{AMP}/docker-compose.yml"):
        open(f, "w").write("services: {}\n")
    open(f"{D}/file.txt", "w").write("x")
    sh("docker", "run", "-d", "--name", OWN, "-v", f"{APPS}:{APPS}", "-v", f"{AMP}:{AMP}", "-v", f"{D}/file.txt:{D}/file.txt",
       "-v", f"{OTHER}:/mnt/elsewhere", "-l", f"com.docker.compose.project.config_files={AMP}/docker-compose.yml",
       "-l", f"com.docker.compose.project.working_dir={AMP}", IMG, "sleep", "3600")
    sh("docker", "run", "-d", "--name", P + "a", "-l", f"com.docker.compose.project.working_dir={APPS}/a",
       "-l", f"com.docker.compose.project.config_files={APPS}/a/docker-compose.yml", BUSY, "sleep", "3600")
    sh("docker", "run", "-d", "--name", P + "b", "-l", f"com.docker.compose.project.working_dir={OTHER}/b",
       "-l", f"com.docker.compose.project.config_files={OTHER}/b/compose.yml", BUSY, "sleep", "3600")
    sh("docker", "run", "-d", "--name", P + "x", "-l", f"com.docker.compose.project.working_dir={D}/gone/x",
       "-l", f"com.docker.compose.project.config_files={D}/gone/x/docker-compose.yml", BUSY, "sleep", "3600")
    sh("docker", "create", "--name", P + "c", "-l", f"com.docker.compose.project.config_files={APPS}/c/compose.yaml", BUSY, "true")
    sh("docker", "run", "-d", "--name", P + "plain", BUSY, "sleep", "3600")

    r = c.get("/api/setup/data-status")
    j = r.json()
    folders = {f["path"]: f for f in j.get("folders", [])}
    check("D-data-03", "status: mounted same-path folders (file / other-path mounts skipped), app per folder, has_self, missing app",
          list(j) == ["available", "needs_setup", "mounted", "folders", "missing_apps", "missing_count", "total_apps", "own_compose",
                      "can_apply", "dismissed", "prompt"]
          and sorted(j["mounted"]) == sorted([APPS, AMP]) and j["needs_setup"] is True and P + "x" in j["missing_apps"]
          and P + "a" not in j["missing_apps"] and P + "b" not in j["missing_apps"] and P + "c" not in j["missing_apps"] and j["own_compose"] == f"{AMP}/docker-compose.yml"
          and j["can_apply"] is True and j["prompt"] is True
          and folders.get(APPS) == {"path": APPS, "apps": [P + "a", P + "c"], "app_count": 2, "casaos": False, "backup_root": False,
                                    "has_self": False}
          and folders.get(AMP, {}).get("has_self") is True and folders[AMP]["apps"] == [], json.dumps(j))
    c.post("/api/setup/data-dismiss", json={})
    j1 = c.get("/api/setup/data-status").json()
    c.post("/api/setup/data-dismiss", json={"dismissed": False})
    j2 = c.get("/api/setup/data-status").json()
    check("D-data-04", "dismiss → dismissed true / prompt false; undo", (j1["dismissed"], j1["prompt"], j2["dismissed"], j2["prompt"]) == (True, False, False, True)
          and M.sql("SELECT value FROM settings WHERE key='data_setup_dismissed'") == [("",)], f"{j1} {j2}")

    r = c.post("/api/setup/data-scan?mode=quick")
    cands = {x["path"]: x for x in r.json().get("candidates", [])}
    check("D-data-05", "quick scan: roots from compose labels (parent folder), mounted flag, count, running, order (not mounted first)",
          r.json().get("running") is False and r.json().get("error") == ""
          and cands.get(OTHER) == {"path": OTHER, "apps": ["b"], "mounted": False, "count": 1, "running": 1}
          and cands.get(f"{D}/gone") == {"path": f"{D}/gone", "apps": ["x"], "mounted": False, "count": 1, "running": 1}
          and cands.get(APPS) == {"path": APPS, "apps": ["a", "c"], "mounted": True, "count": 2, "running": 2}
          and list(cands).index(OTHER) < list(cands).index(APPS), r.text)
    r = c.post("/api/setup/data-scan")
    st = r.json()
    check("D-data-06", "deep scan starts in background → state {running, started, finished, candidates, error, elapsed}; audit data_scan deep",
          list(st) == ["running", "started", "finished", "candidates", "error", "elapsed"] and st["running"] is True
          and audit_last(M, "data_scan") == ("admin", "", "deep", 1), r.text)
    end = time.time() + 600
    while time.time() < end:
        st = c.get("/api/setup/data-scan").json()
        if not st["running"]:
            break
        time.sleep(1)
    dc = {x["path"]: x for x in st["candidates"]}
    check("D-data-07", "deep scan (helper container reads the host disk) finds the folders, merged with quick results, no error",
          st["error"] == "" and st["finished"] > 0 and APPS in dc and dc[APPS]["count"] >= 2 and dc[APPS]["mounted"] is True
          and OTHER in dc and len(st["candidates"]) <= 30
          and subprocess.run(["docker", "inspect", "appmanager-pro-data-scan"], capture_output=True).returncode != 0,
          json.dumps({"error": st["error"], "paths": list(dc)})[:800])

    r1 = c.post("/api/setup/data-check", json={"path": "/etc"})
    r2 = c.post("/api/setup/data-check", json={"path": "relative/x"})
    r3 = c.post("/api/setup/data-check", json={"path": f"{D}/nope"})
    check("D-data-08", "check: system folder / relative / missing → 400 with the reason",
          r1.status_code == 400 and r1.json()["detail"] == "/etc is a system folder or too broad; choose the folder that holds your apps' data"
          and r2.json()["detail"] == "Enter an absolute host path, e.g. /DATA/AppData"
          and r3.status_code == 400 and r3.json()["detail"] == f"{D}/nope does not exist on the host", r1.text + r2.text + r3.text)
    r = c.post("/api/setup/data-check", json={"path": f" {APPS}/ "})
    check("D-data-09", "check existing folder → {ok, path (normalized), count, apps, mounted, covers_apps}",
          r.json() == {"ok": True, "path": APPS, "count": 2, "apps": ["a", "c"], "mounted": True, "covers_apps": [P + "a", P + "c"]}, r.text)
    r = c.post("/api/setup/data-check", json={"path": OTHER})
    check("D-data-10", "check folder not mounted yet", r.json() == {"ok": True, "path": OTHER, "count": 1, "apps": ["b"], "mounted": False,
                                                                     "covers_apps": [P + "b"]}, r.text)

    for code, body, msg in (("11", {"paths": []}, "Choose 1 to 10 folders"), ("12", {"paths": ["/usr/x"]}, "/usr/x is a system folder or too broad; choose the folder that holds your apps' data"),
                            ("13", {"paths": [APPS + "/a"]}, "These folders are already mounted"),
                            ("14", {"paths": [f"{D}/n{i}" for i in range(11)]}, "Choose 1 to 10 folders")):
        r = c.post("/api/setup/data-apply", json=body)
        a = audit_last(M, "data_mount_add")
        check(f"D-data-{code}", f"apply {str(body)[:40]} → 400 '{msg[:40]}' + audit ok=0",
              r.status_code == 400 and r.json()["detail"] == msg and a[2:] == (msg, 0) and ",".join(body["paths"]).startswith(a[1]),
              r.text + str(a))
    for code, body, msg in (("15", {}, "Nothing to change"), ("16", {"remove": [OTHER]}, f"{OTHER} is not a data folder of AppManager"),
                            ("17", {"remove": [AMP]}, f"AppManager's own docker-compose.yml ({AMP}/docker-compose.yml) is in this folder; the new folder must still contain it"),
                            ("18", {"add": ["relative"]}, "Enter an absolute host path, e.g. /DATA/AppData"),
                            ("19", {"add": [APPS + "/a"]}, "Nothing to change")):
        r = c.post("/api/setup/data-update", json=body)
        a = audit_last(M, "data_mount_change")
        det = f"remove={','.join(body.get('remove', []))} add={','.join(body.get('add', []))}"
        check(f"D-data-{code}", f"update {body} → 400 '{msg[:40]}' + audit", r.status_code == 400 and r.json()["detail"] == msg
              and a[1:] == (det, msg, 0), r.text + str(a))  # noqa: E127
    r = c.post("/api/setup/data-apply", json={})
    check("D-data-20", "apply without paths → 422", r.status_code == 422, r.text)
finally:
    M.destroy()
    cleanup()
    shutil.rmtree(D, ignore_errors=True)
    subprocess.run(["docker", "rmi", "-f", IMG], capture_output=True)
summary()
