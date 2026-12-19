"""V — quét lỗ hổng + bộ nhớ đệm máy chủ (bước 3.7; docs/go/TESTS.md nhóm V, L-sys caches). Docker thật + Trivy GIẢ:
một image `aquasec/trivy` giả (busybox + script `/usr/local/bin/trivy`) đẩy lên registry cục bộ (TRIVY_IMAGE) để thử
đủ đường cài (pull → chép binary → xoá image → tải DB → `--version`), cài hỏng, quét theo image ID (báo cáo do test viết),
lỗi Trivy, bỏ qua image đã quét < 24 giờ, chấp nhận / bỏ chấp nhận theo vai trò + Token, quét toàn bộ xoá kết quả app đã
mất, gỡ Trivy, cài đặt (kiểm dữ liệu), `/api/system/caches` + xoá từng loại. Cần Docker."""
import json
import os
import shutil
import subprocess
import tempfile
import time

import dockerfix
from lib import Server, check, free_port, summary

PW = "Admin-Passw0rd!1"
P = "ampv-"
BUSY_A, BUSY_B = "mirror.gcr.io/library/busybox:latest", "mirror.gcr.io/library/busybox:1.36"
D = tempfile.mkdtemp(prefix="amp-vt-")


def sh(*a, check_=True):
    r = subprocess.run(list(a), capture_output=True, text=True)
    if check_ and r.returncode:
        raise RuntimeError(f"{a}: {r.stderr}")
    return r.stdout.strip()


def cleanup():
    for n in sh("docker", "ps", "-a", "--format", "{{.Names}}").splitlines():
        if n.startswith(P):
            sh("docker", "rm", "-f", n, check_=False)


def key(image_id):
    return image_id.replace(":", "_").replace("/", "_")


SCRIPT = f"""#!/bin/sh
D={D}
case "$1" in
  --version) printf 'Version: 0.99.9\\nVulnerability DB:\\n  Version: 2\\n  UpdatedAt: 2026-12-18 06:12:33.12 +0000 UTC\\n'; exit 0;;
esac
for a in "$@"; do last=$a; done
if [ "$2" = "--download-db-only" ]; then
  if [ -f $D/dbfail ]; then echo "FATAL db download: connection refused" >&2; exit 1; fi
  mkdir -p "$4/db"; echo trivy-db > "$4/db/trivy.db"; exit 0
fi
f="$D/$(echo "$last" | tr ':/' '__')"
if [ -f "$f.fail" ]; then echo "2026-12-19T00:00:00Z INFO start" >&2; echo "FATAL image scan error: unable to inspect" >&2; exit 1; fi
if [ -f "$f.json" ]; then cat "$f.json"; else echo '{{}}'; fi
"""


def vuln(id_, pkg, sev, fixed="", title=""):
    return {"VulnerabilityID": id_, "PkgName": pkg, "InstalledVersion": "1.0", "FixedVersion": fixed, "Severity": sev,
            "Title": title, "PrimaryURL": f"https://avd.aquasec.com/nvd/{id_.lower()}"}


def poll(c, cond, secs=90):
    end = time.time() + secs
    while time.time() < end:
        j = c.get("/api/vulns").json()
        if cond(j):
            return j
        time.sleep(0.3)
    return c.get("/api/vulns").json()


def audit_last(srv, action):
    rows = srv.sql("SELECT username, target, detail, ok FROM audit_log WHERE action=? ORDER BY id DESC LIMIT 1", (action,))
    return rows[0] if rows else None


if not dockerfix.docker_ok():
    print("skip: Docker not available")
    summary()

cleanup()
port = free_port()
sh("docker", "run", "-d", "--name", P + "registry", "-p", f"127.0.0.1:{port}:5000", "mirror.gcr.io/library/registry:2")
REF = f"127.0.0.1:{port}/aquasec/trivy:fake"
bd = tempfile.mkdtemp(prefix="amp-vt-build-")
with open(f"{bd}/trivy", "w") as fh:
    fh.write(SCRIPT)
os.chmod(f"{bd}/trivy", 0o755)
with open(f"{bd}/Dockerfile", "w") as fh:
    fh.write(f"FROM {BUSY_B}\nCOPY trivy /usr/local/bin/trivy\n")
sh("docker", "build", "-q", "-t", REF, bd)
for _ in range(30):
    if subprocess.run(["docker", "push", REF], capture_output=True).returncode == 0:
        break
    time.sleep(1)
sh("docker", "rmi", REF)
sh("docker", "run", "-d", "--name", P + "web", BUSY_A, "sleep", "3600")
sh("docker", "run", "-d", "--name", P + "db", BUSY_B, "sleep", "3600")

M = Server(TRIVY_IMAGE=f"127.0.0.1:{port}/none/missing:x")
try:
    c = M.client()
    assert c.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200
    for u, role in (("oper", "operator"), ("view", "viewer")):
        c.post("/api/users", json={"new": True, "username": u, "password": PW, "role": role})
    op, vw = M.client(), M.client()
    op.post("/api/auth/login", json={"username": "oper", "password": PW})
    vw.post("/api/auth/login", json={"username": "view", "password": PW})
    tok_up = c.post("/api/tokens", json={"name": "up", "scope": "update"}).json()["token"]
    tok_ro = c.post("/api/tokens", json={"name": "ro", "scope": "read"}).json()["token"]
    tu = M.client(headers={"Authorization": f"Bearer {tok_up}"})
    tr = M.client(headers={"Authorization": f"Bearer {tok_ro}"})

    j = c.get("/api/vulns").json()
    check("V-vul-01", "GET /api/vulns: settings (defaults, order), trivy {installed false, arch}, state, apps {}",
          list(j) == ["settings", "trivy", "state", "apps"]
          and j["settings"] == {"enabled": False, "schedule": "daily", "time": "04:40", "weekday": 6, "after_update": True,
                                "severities": ["CRITICAL", "HIGH"], "fixable_only": False, "card_badge": True}
          and list(j["settings"])[-1] == "card_badge" and j["trivy"] == {"installed": False, "arch": "amd64"}
          and list(j["state"]) == ["running", "current", "done", "total", "started", "finished", "installing", "install_error",
                                   "install_step"] and j["apps"] == {}, json.dumps(j))
    check("V-vul-02", "every role + read Token may read /api/vulns", vw.get("/api/vulns").status_code == 200
          and tr.get("/api/vulns").status_code == 200, "")
    r = c.post("/api/vulns/scan", json={})
    check("V-vul-03", "scan before install → 409 with hint", r.status_code == 409
          and r.json()["detail"] == "Trivy is not installed — an administrator can install it in Settings → Vulnerability Scan", r.text)

    # ---- cài đặt
    r = c.post("/api/vulns/settings", json={"enabled": True, "schedule": "weekly", "time": "03:15", "weekday": 2,
                                            "severities": ["LOW", "HIGH", "BAD"], "card_badge": False})
    s = r.json().get("settings", {})
    check("V-vul-04", "save settings → {ok, settings}; severities filtered; audit vuln_settings 'on'",
          r.status_code == 200 and s.get("schedule") == "weekly" and s.get("time") == "03:15" and s.get("weekday") == 2
          and s.get("severities") == ["LOW", "HIGH"] and s.get("card_badge") is False
          and audit_last(M, "vuln_settings") == ("admin", "on", "", 1), r.text)
    r = c.post("/api/vulns/settings", json={"schedule": "hourly", "time": "24:00", "weekday": 40, "enabled": None})
    s = r.json().get("settings", {})
    check("V-vul-05", "bad schedule / time ignored, weekday clamped to 6, null = unchanged",
          s.get("schedule") == "weekly" and s.get("time") == "03:15" and s.get("weekday") == 6 and s.get("enabled") is True, r.text)
    r1 = c.post("/api/vulns/settings", json={"severities": ["NOPE"]})
    r2 = c.post("/api/vulns/settings", json={"weekday": "x"})
    r3 = op.post("/api/vulns/settings", json={"enabled": False})
    check("V-vul-06", "no valid severity → 400; weekday not int → 422; operator → 403",
          r1.status_code == 400 and r1.json()["detail"] == "Choose at least one severity" and r2.status_code == 422
          and r3.status_code == 403, r1.text + r2.text + r3.text)
    stored = json.loads(M.sql("SELECT value FROM settings WHERE key='vuln_settings'")[0][0])
    check("V-vul-07", "setting vuln_settings stored like json.dumps", list(stored) == ["enabled", "schedule", "time", "weekday",
                                                                                         "after_update", "severities", "fixable_only", "card_badge"], str(stored))
    r = c.post("/api/vulns/settings", json={"severities": ["CRITICAL", "HIGH"], "schedule": "manual", "enabled": False})
    check("V-vul-07b", "turn off (after_update still on) → audit vuln_settings 'off'",
          r.json()["settings"]["enabled"] is False and audit_last(M, "vuln_settings") == ("admin", "off", "", 1), r.text)

    # ---- cài hỏng (image không có)
    r = c.post("/api/vulns/install")
    j = poll(c, lambda j: not j["state"]["installing"])
    check("V-vul-08", "install with a missing image → install_error set, not installed, audit vuln_install (arch)",
          r.status_code == 200 and r.json()["ok"] is True and j["state"]["install_error"] != "" and j["trivy"]["installed"] is False
          and j["state"]["install_step"] == "" and audit_last(M, "vuln_install") == ("admin", "amd64", "", 1), json.dumps(j["state"]))
    check("V-vul-09", "operator / Token cannot install", op.post("/api/vulns/install").status_code == 403
          and tu.post("/api/vulns/install").status_code == 403, "")

    # ---- cài được, nhưng tải DB hỏng
    M.restart(TRIVY_IMAGE=REF)
    c, op, vw = M.client(), M.client(), M.client()
    for cl, u in ((c, "admin"), (op, "oper"), (vw, "view")):
        cl.post("/api/auth/login", json={"username": u, "password": PW})
    tu = M.client(headers={"Authorization": f"Bearer {tok_up}"})
    tr = M.client(headers={"Authorization": f"Bearer {tok_ro}"})
    open(f"{D}/dbfail", "w").close()
    c.post("/api/vulns/install")
    j = poll(c, lambda j: not j["state"]["installing"])
    check("V-vul-10", "database download fails → install_error = Trivy's message (tail 300)",
          j["state"]["install_error"] == "FATAL db download: connection refused", json.dumps(j["state"]))
    os.remove(f"{D}/dbfail")
    c.post("/api/vulns/install")
    j = poll(c, lambda j: not j["state"]["installing"])
    t = j["trivy"]
    check("V-vul-11", "install from TRIVY_IMAGE: version / db_updated / source / installed_at + installed, arch, size",
          j["state"]["install_error"] == "" and list(t) == ["version", "db_updated", "source", "installed_at", "installed", "arch", "size"]
          and t["version"] == "0.99.9" and t["db_updated"] == "2026-12-18 06:12" and t["source"] == REF and t["installed"] is True
          and t["size"] == len(SCRIPT.encode()) + len("trivy-db\n"), json.dumps(j))
    bin_ = f"{M.data}/trivy/trivy"
    check("V-vul-12", "binary copied (0755, same bytes), image removed after copy",
          oct(os.stat(bin_).st_mode & 0o777) == "0o755" and open(bin_).read() == SCRIPT
          and subprocess.run(["docker", "image", "inspect", REF], capture_output=True).returncode != 0, "")

    # ---- quét
    apps = {a["name"]: a for a in c.get("/api/apps").json()["apps"]}
    id_a, id_b = apps[P + "web"]["image_id"], apps[P + "db"]["image_id"]
    rep = {"Results": [
        {"Target": "busybox (alpine)", "Vulnerabilities": [vuln("CVE-2024-0002", "libc", "HIGH", "2.0", "overflow é"),
                                                          vuln("CVE-2024-0001", "zlib", "CRITICAL"),
                                                          vuln("CVE-2024-0002", "libc", "HIGH", "2.0"),
                                                          vuln("CVE-2023-0009", "ssl", "LOW", "1.1"),
                                                          vuln("GHSA-xx", "lodash", "odd")]},
        {"Target": "bin/x", "Vulnerabilities": None}]}
    with open(f"{D}/{key(id_a)}.json", "w") as fh:
        json.dump(rep, fh)
    open(f"{D}/{key(id_b)}.fail", "w").close()
    r = op.post("/api/vulns/scan", json={"name": P + "web"})
    j = poll(c, lambda j: not j["state"]["running"] and P + "web" in j["apps"])
    w = j["apps"].get(P + "web", {})
    check("V-vul-13", "operator scans 1 app → {ok, state}; result: image, image_id, counts / fixable by severity, open = counts",
          r.status_code == 200 and r.json()["ok"] is True and list(w)[:7] == ["image", "image_id", "scanned_at", "duration", "counts",
                                                                              "fixable", "error"]
          and w["image_id"] == id_a and w["counts"] == {"CRITICAL": 1, "HIGH": 1, "MEDIUM": 0, "LOW": 1, "UNKNOWN": 1}
          and w["fixable"] == {"CRITICAL": 0, "HIGH": 1, "MEDIUM": 0, "LOW": 1, "UNKNOWN": 0} and w["open"] == w["counts"]
          and w["accepted"] == 0 and w["ack_at"] is None and w["ack_by"] == "" and audit_last(M, "vuln_scan") == ("oper", P + "web", "", 1)
          and j["state"]["done"] == 1 and j["state"]["total"] == 1, json.dumps(j))
    d = c.get(f"/api/vulns/{P}web").json()
    f0 = d.get("findings", [{}])[0]
    check("V-vul-14", "detail: findings sorted (severity, fixed first, id), fields + accepted false, title kept",
          [x["id"] for x in d.get("findings", [])] == ["CVE-2024-0001", "CVE-2024-0002", "CVE-2023-0009", "GHSA-xx"]
          and list(f0) == ["id", "pkg", "installed", "fixed", "severity", "title", "url", "target", "accepted"]
          and d["findings"][1]["title"] == "overflow é" and d["findings"][3]["severity"] == "UNKNOWN" and f0["accepted"] is False, json.dumps(d))
    r = c.get(f"/api/vulns/{P}nope")
    check("V-vul-15", "detail of an app never scanned → 404 Not scanned yet", r.status_code == 404 and r.json()["detail"] == "Not scanned yet", r.text)
    tu.post("/api/vulns/scan", json={"name": P + "db"})
    j = poll(c, lambda j: not j["state"]["running"] and P + "db" in j["apps"])
    b = j["apps"].get(P + "db", {})
    check("V-vul-16", "Trivy fails → error = last line of stderr, counts {} (update Token may scan)",
          b.get("error") == "FATAL image scan error: unable to inspect" and b.get("counts") == {} and b.get("open") == {}, json.dumps(b))
    sc = c.get("/api/vulns").json()["apps"][P + "web"]["scanned_at"]
    time.sleep(1.1)
    c.post("/api/vulns/scan", json={"name": P + "web", "force": False})
    j = poll(c, lambda j: not j["state"]["running"])
    check("V-vul-17", "same image scanned < 24 h ago + force false → skipped (scanned_at unchanged)",
          j["apps"][P + "web"]["scanned_at"] == sc, "")
    r = tr.post("/api/vulns/scan", json={"name": P + "web"})
    check("V-vul-18", "read Token / viewer cannot scan", r.status_code == 403 and vw.post("/api/vulns/scan", json={}).status_code == 403, r.text)

    # ---- chấp nhận
    r = op.post("/api/vulns/accept", json={"name": P + "web"})
    res = r.json().get("result", {})
    check("V-vul-19", "accept → open / open_fixable zero, accepted 4, ack_by; audit vuln_accept",
          r.status_code == 200 and res.get("open") == {"CRITICAL": 0, "HIGH": 0, "MEDIUM": 0, "LOW": 0, "UNKNOWN": 0}
          and res.get("accepted") == 4 and res.get("ack_by") == "oper" and isinstance(res.get("ack_at"), int)
          and audit_last(M, "vuln_accept") == ("oper", P + "web", "", 1), r.text)
    d = c.get(f"/api/vulns/{P}web").json()
    ack = json.loads(M.sql("SELECT value FROM settings WHERE key='vuln_ack'")[0][0])
    check("V-vul-20", "findings accepted true; vuln_ack keys sorted 'CVE|pkg'",
          all(x["accepted"] for x in d["findings"]) and ack[P + "web"]["keys"] == sorted(ack[P + "web"]["keys"])
          and "CVE-2024-0001|zlib" in ack[P + "web"]["keys"], str(ack))
    r = tu.post("/api/vulns/accept", json={"name": P + "web", "accept": False})
    check("V-vul-21", "unaccept (update Token) → open = counts again; audit vuln_unaccept",
          r.json()["result"]["open"] == r.json()["result"]["counts"] and audit_last(M, "vuln_unaccept")[1] == P + "web", r.text)
    r = c.post("/api/vulns/accept", json={"name": P + "ghost"})
    r2 = c.post("/api/vulns/accept", json={})
    check("V-vul-22", "accept app never scanned → 404; missing name → 422; viewer → 403",
          r.status_code == 404 and r2.status_code == 422 and vw.post("/api/vulns/accept", json={"name": P + "web"}).status_code == 403, r.text)

    # ---- quét toàn bộ: app đã mất bị xoá khỏi kết quả + chấp nhận
    M.sql("INSERT INTO vuln_scans (container, image, image_id, scanned_at, duration, counts, fixable, findings, error) "
          "VALUES (?, 'x', 'y', 1, 0.5, '{}', '{}', '[]', '')", (P + "ghost",))
    M.sql("UPDATE settings SET value=? WHERE key='vuln_ack'", (json.dumps({P + "ghost": {"keys": ["a|b"], "at": 1, "by": "x"}}),))
    r = c.post("/api/vulns/scan", json={})
    j = poll(c, lambda j: not j["state"]["running"] and P + "ghost" not in j["apps"], 120)
    check("V-vul-23", "scan all → results / accepts of apps that no longer exist removed",
          P + "ghost" not in j["apps"] and P + "web" in j["apps"]
          and json.loads(M.sql("SELECT value FROM settings WHERE key='vuln_ack'")[0][0]) == {}, json.dumps(list(j["apps"])))

    # ---- gỡ
    r = op.post("/api/vulns/uninstall")
    r2 = c.post("/api/vulns/uninstall")
    j = c.get("/api/vulns").json()
    check("V-vul-24", "uninstall: operator 403; admin ok → trivy dir removed, info {} + installed false; audit",
          r.status_code == 403 and r2.json() == {"ok": True} and not os.path.exists(f"{M.data}/trivy")
          and j["trivy"] == {"installed": False, "arch": "amd64"} and audit_last(M, "vuln_uninstall") == ("admin", "", "", 1), r2.text)

    # ---- bộ nhớ đệm
    M.sql("INSERT INTO update_cache (container_name, image, remote_version, changelog, release_tag) VALUES ('a', 'x', '2.0', 'notes é', 'v2')")
    M.sql("INSERT INTO update_cache (container_name, image, remote_version, changelog, error) VALUES ('b', 'y', '1.0', '', 'boom')")
    M.sql("INSERT INTO resource_samples (ts, container, cpu_pct, mem_bytes) VALUES (1, 'a', 1.5, 10), (2, 'a', 2.5, 20)")
    exp_u = M.sql("SELECT COUNT(*), COALESCE(SUM(LENGTH(changelog)), 0) FROM update_cache WHERE changelog != ''")[0]
    exp_r = M.sql("SELECT COUNT(*) FROM resource_samples")[0][0]
    r = c.get("/api/system/caches")
    j = r.json()
    check("V-cache-01", "GET /api/system/caches: http, updates {count, bytes}, resources, sso (in order)",
          r.status_code == 200 and list(j) == ["http", "updates", "resources", "sso"] and j["updates"] == {"count": exp_u[0], "bytes": exp_u[1]}
          and exp_u[0] >= 1 and j["resources"] == {"count": exp_r} and exp_r >= 2 and j["sso"] == {"count": 0} and set(j["http"]) == {"count", "bytes"}, r.text)
    check("V-cache-02", "viewer / operator / Token cannot read or clear server caches",
          vw.get("/api/system/caches").status_code == 403 and op.get("/api/system/caches").status_code == 403
          and tu.post("/api/system/caches/clear", json={"kind": "http"}).status_code == 403, "")
    # máy kiểm tra định kỳ có thể đã ghi thêm dòng cho container khác trên máy (bộ test chạy song song) → đếm trước
    n = M.sql("SELECT COUNT(*) FROM update_cache WHERE changelog != '' OR release_tag != '' OR error != ''")[0][0]
    r = c.post("/api/system/caches/clear", json={"kind": "updates"})
    rows = M.sql("SELECT container_name, remote_version, changelog, release_tag, error FROM update_cache "
                 "WHERE container_name IN ('a', 'b') ORDER BY container_name")
    left = M.sql("SELECT COUNT(*) FROM update_cache WHERE changelog != '' OR release_tag != '' OR error != ''")[0][0]
    check("V-cache-03", "clear updates → cleared n, notes / errors emptied, versions kept; audit cache_clear (kind, n)",
          r.json() == {"ok": True, "kind": "updates", "cleared": n} and n >= 2 and left == 0
          and rows == [("a", "2.0", "", "", ""), ("b", "1.0", "", "", "")]
          and audit_last(M, "cache_clear") == ("admin", "updates", str(n), 1), r.text + str(rows))
    r = c.post("/api/system/caches/clear", json={"kind": "resources"})
    r2 = c.post("/api/system/caches/clear", json={"kind": "sso"})
    r3 = c.post("/api/system/caches/clear", json={"kind": "http"})
    r4 = c.post("/api/system/caches/clear", json={"kind": "disk"})
    check("V-cache-04", "clear resources → 2; sso → 0; http → number; unknown kind → 400 Unknown cache",
          r.json()["cleared"] >= 2 and r2.json() == {"ok": True, "kind": "sso", "cleared": 0} and isinstance(r3.json()["cleared"], int)
          and r4.status_code == 400 and r4.json()["detail"] == "Unknown cache", r.text + r4.text)
finally:
    M.destroy()
    cleanup()
    shutil.rmtree(D, ignore_errors=True)
summary()
