"""X — chéo phiên bản Python ↔ Go trên CÙNG thư mục dữ liệu (docs/go/TESTS.md lớp X; bước 1.2).
Cần: AMP_PY (python có thư viện của requirements.txt), AMP_GO (đường dẫn binary amp). Chạy từ gốc repo:
    AMP_PY=.venv/bin/python AMP_GO=/tmp/amp python tests/parity/cross/x_db.py
Kiểm tra: bảng / cột (PRAGMA table_info) giống hệt, cài đặt mặc định giống, khoá phiên giữ nguyên khi đổi bản,
dữ liệu do bản kia ghi đọc được, RESET_AUTH."""
import os
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import httpx  # noqa: E402

import lib  # noqa: E402
from lib import check, summary  # noqa: E402

ROOT = Path(__file__).resolve().parents[3]
PY, GO = os.environ["AMP_PY"], os.environ["AMP_GO"]


def free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


class Server:
    def __init__(self, impl: str, data: str, **env):
        self.port = free_port()
        e = {**os.environ, "APP_DATA_DIR": data, **env}
        if impl == "python":
            cmd = [PY, "-m", "uvicorn", "app.main:app", "--host", "127.0.0.1", "--port", str(self.port)]
        else:
            cmd = [sys.executable, lib.go_server.__file__, GO, "-listen", f"127.0.0.1:{self.port}"]
            e["AMP_WEB_DIR"] = str(ROOT / "app")
        self.p = subprocess.Popen(cmd, cwd=ROOT, env=e, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.url = f"http://127.0.0.1:{self.port}"
        for _ in range(100):
            try:
                httpx.get(self.url + "/manifest.json", timeout=1)
                return
            except Exception:
                time.sleep(0.2)
        raise RuntimeError(f"{impl} did not start")

    def get(self, path):
        return httpx.get(self.url + path, timeout=10)

    def stop(self):
        self.p.terminate()
        self.p.wait(15)


def schema(db: str) -> dict:
    c = sqlite3.connect(db)
    out = {}
    for (t,) in c.execute("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name"):
        out[t] = [tuple(r[1:]) for r in c.execute(f"PRAGMA table_info({t})")]
    idx = sorted(r[0] for r in c.execute("SELECT name FROM sqlite_master WHERE type='index' AND name NOT LIKE 'sqlite_%'"))
    c.close()
    return {"tables": out, "indexes": idx}


def settings(db: str) -> dict:
    c = sqlite3.connect(db)
    d = dict(c.execute("SELECT key, value FROM settings"))
    c.close()
    return d


tmp = tempfile.mkdtemp(prefix="amp-x-")
try:
    a, b = f"{tmp}/py", f"{tmp}/go"
    s = Server("python", a); s.stop()
    s = Server("go", b); s.stop()
    sa, sb = schema(f"{a}/appmanager.db"), schema(f"{b}/appmanager.db")
    # bảng của module chưa chuyển (vd http_cache / vuln_scans tạo khi dùng) không có ở cả hai lúc mới cài
    check("X-db-01", "fresh DB: same tables / columns / defaults (Python vs Go)", sa == sb,
          f"python-only {set(sa['tables']) - set(sb['tables'])}, go-only {set(sb['tables']) - set(sa['tables'])}, "
          + "; ".join(f"{t}: {sa['tables'].get(t)} != {sb['tables'].get(t)}" for t in sa["tables"] if sa["tables"].get(t) != sb["tables"].get(t)))
    ka, kb = settings(f"{a}/appmanager.db"), settings(f"{b}/appmanager.db")
    check("X-db-02", "same default settings", {k: v for k, v in ka.items() if k != "session_secret"} == {k: v for k, v in kb.items() if k != "session_secret"}, f"{ka} vs {kb}")
    check("X-db-03", "session_secret 64 hex in both", len(ka["session_secret"]) == 64 and len(kb["session_secret"]) == 64)

    # Python → Go: dữ liệu Python đọc được, khoá phiên giữ nguyên
    c = sqlite3.connect(f"{a}/appmanager.db")
    c.execute("INSERT INTO users (username, password_hash) VALUES ('Admin', 'x')")
    c.execute("UPDATE settings SET value='12' WHERE key='check_interval_hours'")
    c.commit(); c.close()
    s = Server("go", a)
    r = s.get("/login")
    check("X-db-04", "Go on Python data: account seen (login, not setup)", 'authApp(false)' in r.text)
    s.stop()
    kg = settings(f"{a}/appmanager.db")
    check("X-db-05", "Go keeps session_secret + user settings of Python DB", kg["session_secret"] == ka["session_secret"] and kg["check_interval_hours"] == "12")
    check("X-db-06", "schema unchanged after Go opened Python DB", schema(f"{a}/appmanager.db") == sa)

    # Go → Python
    s = Server("python", b)
    r = s.get("/login")
    check("X-db-07", "Python on Go data: starts, fresh-install page", r.status_code == 200 and 'authApp(true)' in r.text)
    s.stop()
    check("X-db-08", "Python keeps Go session_secret", settings(f"{b}/appmanager.db")["session_secret"] == kb["session_secret"])

    # Cơ sở dữ liệu kiểu cũ (0.16: users chỉ có 4 cột) → Go thêm cột y như Python
    for impl in ("python", "go"):
        d = f"{tmp}/legacy-{impl}"
        os.makedirs(d)
        c = sqlite3.connect(f"{d}/appmanager.db")
        c.executescript("CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE NOT NULL, password_hash TEXT NOT NULL, created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);"
                        "INSERT INTO users (username, password_hash) VALUES ('old', 'h');")
        c.close()
        s = Server(impl, d); s.stop()
    sp, sg = schema(f"{tmp}/legacy-python/appmanager.db"), schema(f"{tmp}/legacy-go/appmanager.db")
    check("X-db-09", "legacy 0.16 DB migrates to the same schema", sp == sg)
    c = sqlite3.connect(f"{tmp}/legacy-go/appmanager.db")
    try:
        row = c.execute("SELECT role, session_ver, auth_source, backup_codes FROM users").fetchone()
    except sqlite3.Error as exc:
        row = repr(exc)
    c.close()
    check("X-db-10", "legacy account becomes admin with default columns", row == ("admin", 1, "local", "[]"), str(row))

    # RESET_AUTH
    for impl in ("python", "go"):
        d = f"{tmp}/reset-{impl}"
        s = Server(impl, d); s.stop()
        c = sqlite3.connect(f"{d}/appmanager.db"); c.execute("INSERT INTO users (username, password_hash) VALUES ('u', 'h')"); c.commit()
        before = dict(c.execute("SELECT key, value FROM settings"))["session_secret"]; c.close()
        s = Server(impl, d, RESET_AUTH="true"); s.stop()
        c = sqlite3.connect(f"{d}/appmanager.db")
        n = c.execute("SELECT COUNT(*) FROM users").fetchone()[0]
        after = dict(c.execute("SELECT key, value FROM settings"))["session_secret"]; c.close()
        check("X-db-11", f"RESET_AUTH ({impl}): users cleared + new session secret", n == 0 and after != before)
finally:
    shutil.rmtree(tmp, ignore_errors=True)
lib.IMPL = "go"
summary()
