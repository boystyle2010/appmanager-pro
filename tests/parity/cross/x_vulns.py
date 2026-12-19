"""X — quét lỗ hổng (bước 3.7): hai bản trên CÙNG thư mục dữ liệu đọc kết quả quét (bảng vuln_scans), cài đặt
(vuln_settings) và chấp nhận (vuln_ack) ra giống từng byte; chấp nhận ghi ở bản này, bản kia đọc đúng; bộ nhớ đệm máy chủ
đếm giống nhau. Không cần Docker / Trivy (kết quả quét viết thẳng vào bảng như bản quét thật để lại). Cần AMP_PY + AMP_GO."""
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"


def same(code, desc, a, b):
    check(code, desc, a == b, f"\npy: {a!r}"[:900] + f"\ngo: {b!r}"[:900])


def finding(id_, pkg, sev, fixed, title):
    return {"id": id_, "pkg": pkg, "installed": "1.0", "fixed": fixed, "severity": sev, "title": title,
            "url": f"https://avd.aquasec.com/nvd/{id_.lower()}", "target": "alpine 3.20"}


servers = []
try:
    py = Server("python")
    servers.append(py)
    cp = py.client()
    cp.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    cp.get("/api/vulns")   # tạo bảng
    f1 = [finding("CVE-2024-1", "zlib", "CRITICAL", "", "heap é"), finding("CVE-2024-2", "libc", "HIGH", "2.0", "")]
    rows = [("web", "nginx:1.27", "sha256:aa", 1797600000, 3.25, {"CRITICAL": 1, "HIGH": 1, "MEDIUM": 0, "LOW": 0, "UNKNOWN": 0},
             {"CRITICAL": 0, "HIGH": 1, "MEDIUM": 0, "LOW": 0, "UNKNOWN": 0}, f1, "", ["CRITICAL|0|CVE-2024-1|zlib", "HIGH|1|CVE-2024-2|libc"]),
            ("db", "postgres:16", "sha256:bb", 1797600100, 0.5, {}, {}, [], "FATAL image scan error", []),
            ("old", "redis:7", "sha256:cc", 1797500000, 1.0, {"CRITICAL": 0, "HIGH": 0, "MEDIUM": 0, "LOW": 2, "UNKNOWN": 0},
             {"CRITICAL": 0, "HIGH": 0, "MEDIUM": 0, "LOW": 0, "UNKNOWN": 0},
             [finding("CVE-2023-7", "musl", "LOW", "", "x"), finding("CVE-2023-8", "busybox", "LOW", "", "y")], "", "")]
    for n, img, iid, at, dur, cnt, fx, fs, err, ak in rows:
        py.sql("INSERT INTO vuln_scans (container, image, image_id, scanned_at, duration, counts, fixable, findings, error, allkeys) "
               "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", (n, img, iid, at, dur, json.dumps(cnt), json.dumps(fx), json.dumps(fs), err,
                                                         json.dumps(ak) if isinstance(ak, list) else ak))
    cp.post("/api/vulns/settings", json={"enabled": True, "schedule": "weekly", "time": "02:05", "weekday": 3,
                                         "severities": ["HIGH", "LOW"], "fixable_only": True})
    cp.post("/api/vulns/accept", json={"name": "web"})
    go = Server("go", data=py.data)
    servers.append(go)
    cg = go.client()
    cg.cookies.set("amp_session", cp.cookies.get("amp_session"))
    same("X-vul-01", "same data dir → GET /api/vulns identical (settings, results, accepted counts)", cp.get("/api/vulns").text, cg.get("/api/vulns").text)
    same("X-vul-02", "GET /api/vulns/web (findings, accepted flags) identical", cp.get("/api/vulns/web").text, cg.get("/api/vulns/web").text)
    same("X-vul-03", "GET /api/vulns/db (scan error) + unknown app 404 identical",
         (cp.get("/api/vulns/db").text, cp.get("/api/vulns/nope").text), (cg.get("/api/vulns/db").text, cg.get("/api/vulns/nope").text))
    r = cg.post("/api/vulns/accept", json={"name": "old"}).json()["result"]
    rp = cp.get("/api/vulns").json()["apps"]["old"]
    check("X-vul-04", "accept written by Go (row without allkeys = keys from findings) → Python reads it as accepted",
          r["accepted"] == 2 and rp["accepted"] == 2 and rp["open"] == r["open"] and rp["ack_by"] == "boss", f"{r} {rp}")
    cp.post("/api/vulns/accept", json={"name": "web", "accept": False})
    same("X-vul-05", "unaccept written by Python → identical on both", cp.get("/api/vulns").text, cg.get("/api/vulns").text)
    py.sql("INSERT INTO update_cache (container_name, image, remote_version, changelog) VALUES ('web', 'nginx', '1.28', 'notes')")
    py.sql("INSERT INTO resource_samples (ts, container, cpu_pct, mem_bytes) VALUES (1, 'web', 1.5, 10)")
    ap, ag = cp.get("/api/system/caches").json(), cg.get("/api/system/caches").json()
    same("X-vul-06", "GET /api/system/caches identical (except http, which each side fills by itself)",
         {k: v for k, v in ap.items() if k != "http"}, {k: v for k, v in ag.items() if k != "http"})
finally:
    for s in servers:
        s.stop()
    if servers:
        servers[0].destroy()
summary()
