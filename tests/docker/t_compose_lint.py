"""0.30 compose editor checks (`app/core/compose_lint.py` + `/api/compose/lint`): typos get a "did you mean",
YAML errors land on the right line, ${VAR} is left alone, and a docker compose error names its line.
Needs the docker compose CLI (for the last part) but no running containers."""
import asyncio, os, shutil, subprocess, sys, tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))
os.environ.setdefault("APP_DATA_DIR", tempfile.mkdtemp(prefix="amp_lint_"))
from app.core.compose_lint import lint, locate_compose_error  # noqa: E402
from app.core.compose_manager import validate_compose_yaml  # noqa: E402

R = []
def check(n, cond, d=""):
    R.append(bool(cond)); print(("PASS" if cond else "FAIL"), n, ("" if cond else f":: {str(d)[:500]}"), flush=True)

def codes(text):
    return [(p["line"], p["code"], p["params"].get("fix", "")) for p in lint(text)]

GOOD = """name: web
services:
  web:
    image: nginx:alpine
    container_name: web
    restart: unless-stopped
    ports:
      - target: 80
        published: "8080"
        protocol: tcp
      - "127.0.0.1:8443:443/tcp"
      - "${PORT:-9000}:9000"
    environment:
      - TZ=Asia/Ho_Chi_Minh
      - KEY
    volumes:
      - type: bind
        source: /DATA/AppData/web
        target: /data
    healthcheck:
      test: ["CMD", "true"]
      interval: 30s
    depends_on:
      db:
        condition: service_healthy
    x-note: anything
  db:
    image: postgres:16
    restart: ${RESTART}
x-casaos:
  main: web
  whatever: [1, 2]
"""
check("L1 a correct file has no problems", lint(GOOD) == [], lint(GOOD))

bad = GOOD.replace("        published:", "        pulished:").replace("restart: unless-stopped", "restart: unles-stopped") \
    .replace("protocol: tcp", "protocol: tpc").replace("    environment:", "    enviroment:").replace("condition: service_healthy", "condition: healthy")
c = codes(bad)
check("L2 pulished -> published (line 9)", (9, "unknown_key_fix", "published") in c, c)
check("L3 restart typo -> unless-stopped (line 6)", (6, "bad_value_fix", "unless-stopped") in c, c)
check("L4 protocol tpc -> tcp", (10, "bad_value_fix", "tcp") in c, c)
check("L5 enviroment -> environment", (13, "unknown_key_fix", "environment") in c, c)
check("L6 depends_on condition -> service_healthy", any(x[1] == "bad_value_fix" and x[2] == "service_healthy" for x in c), c)
p = next(x for x in lint(bad) if x["code"] == "unknown_key_fix" and x["params"]["key"] == "pulished")
check("L7 fix replaces exactly the word", (p["line"], p["col"], p["len"], p["fix"]["text"]) == (9, 9, 8, "published"), p)

c = codes(GOOD.replace('"8080"', '"80800"').replace("127.0.0.1:8443:443/tcp", "8443:443/tpc"))
check("L8 port out of range and bad short syntax", ("bad_port" in [x[1] for x in c]) and ("bad_port_short" in [x[1] for x in c]), c)
c = codes(GOOD.replace("    image: nginx:alpine\n", "    imgae: nginx:alpine\n"))
check("L9 imgae -> image, without a second 'needs an image' error", [x[1] for x in c] == ["unknown_key_fix"], c)
c = codes(GOOD.replace("  db:\n    image: postgres:16\n", "  db:\n    container_name: db\n"))
check("L10 service without image", any(x[1] == "no_image" for x in c), c)
c = codes(GOOD.replace("      db:\n        condition", "      cache:\n        condition"))
check("L11 depends_on an unknown service is a warning", any(x[1] == "unknown_service" for x in c) and
      all(p["sev"] == "warning" for p in lint(GOOD.replace("      db:\n        condition", "      cache:\n        condition"))), c)
c = codes(GOOD.replace("    container_name: web\n", "    containr_name: web\n    foo_bar_baz: 1\n"))
check("L12 unknown key without a close match is only a warning", ("unknown_key" in [x[1] for x in c]) and
      any(x[1] == "unknown_key_fix" and x[2] == "container_name" for x in c), c)

c = codes(GOOD.replace("    restart: unless-stopped", "   restart: unless-stopped"))
check("L13 bad indentation -> YAML error on that line", c and c[0][1].startswith("yaml") and c[0][0] in (6, 7), c)
c = codes(GOOD.replace("    container_name: web", "\tcontainer_name: web"))
check("L14 tab -> 'use spaces' with a fix", c and c[0][1] == "tab" and lint(GOOD.replace("    container_name: web", "\tcontainer_name: web"))[0]["fix"]["text"] == "  ", c)
c = codes(GOOD.replace("    restart: unless-stopped", "    restart: unless-stopped\n    image: nginx:1"))
check("L15 duplicate key", any(x[1] == "dup_key" for x in c), c)
c = codes(GOOD.replace('test: ["CMD", "true"]', 'test: "CMD'))
check("L16 unclosed quote", c and c[0][1] in ("yaml_quote", "yaml", "yaml_indent", "yaml_mapping"), c)
check("L17 empty / no services", codes("") == [(1, "empty", "")] and codes("name: x\n")[0][1] == "no_services", (codes(""), codes("name: x\n")))

# docker compose finds something we don't -> its error is put on the line it names
if shutil.which("docker") and subprocess.run(["docker", "compose", "version"], capture_output=True).returncode == 0:
    d = tempfile.mkdtemp(prefix="amp_lint_dc_")
    txt = GOOD.replace("    container_name: web\n", "    container_name: web\n    pids_limit: lots\n")
    ok, msg = asyncio.run(validate_compose_yaml(txt, d))
    loc = locate_compose_error(txt, msg)
    check("L18 docker compose rejects pids_limit: lots", not ok, msg)
    check("L19 ...and the error is marked on line 6", loc and loc[0]["line"] == 6 and loc[0]["code"] == "compose", (msg, loc))
    txt = bad
    ok, msg = asyncio.run(validate_compose_yaml(txt, d))
    loc = locate_compose_error(txt, msg)
    check("L20 docker compose's error on a file with several mistakes -> one of their lines, no temp path",
          not ok and loc and any(x["line"] in (6, 9, 10, 13, 25) for x in loc) and "validating" not in loc[0]["params"]["detail"], (msg, loc))
    ok, msg = asyncio.run(validate_compose_yaml(GOOD, d))
    check("L21 docker compose agrees the good file is valid", ok, msg)
else:
    print("SKIP L18-L21 docker compose CLI not found")

# API: /api/compose/lint (admin) + problems in /compose/validate answers
from fastapi.testclient import TestClient  # noqa: E402
from app.main import app  # noqa: E402
from app.core.database import init_db  # noqa: E402
init_db()
cl = TestClient(app)
H = {"Origin": "http://testserver"}
r = cl.post("/api/compose/lint", json={"raw_yaml": bad}, headers=H)
check("L22 /api/compose/lint needs sign-in", r.status_code == 401, r.status_code)
cl.post("/api/auth/setup", json={"username": "admin", "password": "Test-Passw0rd!x", "confirm_password": "Test-Passw0rd!x"}, headers=H)
cl.post("/api/auth/login", json={"username": "admin", "password": "Test-Passw0rd!x"}, headers=H)
r = cl.post("/api/compose/lint", json={"raw_yaml": bad}, headers=H)
check("L23 /api/compose/lint returns the problems", r.status_code == 200 and len(r.json()["problems"]) >= 5, r.text[:300])
r = cl.post("/api/compose/lint", json={"raw_yaml": bad}, headers={"Origin": "http://evil.example"})
check("L24 other Origin refused", r.status_code == 403, r.status_code)
r = cl.post("/api/deploy/validate", json={"raw_yaml": bad}, headers=H)
check("L25 /api/deploy/validate adds problems with lines", r.status_code == 200 and not r.json()["ok"] and r.json()["problems"], r.text[:300])

print(f"SUMMARY {sum(R)} / {len(R)}")
