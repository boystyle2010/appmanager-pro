"""Khung test hộp đen (docs/go/TESTS.md mục 1.2): chỉ nói chuyện qua HTTP với máy chủ — KHÔNG import app.core —
nên cùng một test chạy cho bản Python và bản Go.

Biến môi trường: AMP_URL (vd http://127.0.0.1:8801), AMP_IMPL=python|go, AMP_DATA (thư mục dữ liệu của máy đang test).
Mỗi kịch bản in `ok   <mã> <mô tả>` / `FAIL <mã> …`; cuối in `SUMMARY a / b` như các bộ tests/docker.
Ô gắn `py_bug="FIX-nn"`: lỗi của bản Python đã sửa trong bản Go (docs/go/PLAN.md mục 7) — chạy bản Python thì ô đó
được phép đỏ (in `xfail`), không tính là hỏng."""
import os
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
from pathlib import Path

import httpx

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "docker"))
import go_server  # noqa: E402

URL = os.environ.get("AMP_URL", "http://127.0.0.1:8000").rstrip("/")
IMPL = os.environ.get("AMP_IMPL", "python")
DATA = os.environ.get("AMP_DATA", "")
HOST = URL.split("://", 1)[1]

_passed = 0
_total = 0


ROOT = Path(__file__).resolve().parents[2]
PY = os.environ.get("AMP_PY", sys.executable)   # python có requirements.txt (chạy bản Python)
GO = os.environ.get("AMP_GO", "")               # binary amp (chạy bản Go)


def free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


class Server:
    """Một máy chủ AppManager (bản `impl`) trên thư mục dữ liệu `data` — test tự khởi động / khởi động lại / dừng."""

    def __init__(self, impl: str = "", data: str = "", **env):
        self.impl = impl or IMPL
        self.data = data or tempfile.mkdtemp(prefix=f"amp-{self.impl}-")
        self.env = env
        self.p = None
        self.start()

    def start(self, **env):
        self.port = free_port()
        e = {**os.environ, "APP_DATA_DIR": self.data, **self.env, **env}
        if "RESET_AUTH" not in self.env and "RESET_AUTH" not in env:
            e.pop("RESET_AUTH", None)
        if self.impl == "python":
            cmd = [PY, "-m", "uvicorn", "app.main:app", "--host", "127.0.0.1", "--port", str(self.port)]
        else:
            if not GO:
                raise SystemExit("AMP_GO not set")
            cmd = [sys.executable, go_server.__file__, GO, "-listen", f"127.0.0.1:{self.port}"]
            e["AMP_WEB_DIR"] = str(ROOT / "app")
        self.log = open(f"{self.data}.log", "ab")
        self.p = subprocess.Popen(cmd, cwd=ROOT, env=e, stdout=self.log, stderr=self.log)
        self.url = f"http://127.0.0.1:{self.port}"
        self.host = f"127.0.0.1:{self.port}"
        for _ in range(150):
            try:
                httpx.get(self.url + "/manifest.json", timeout=1)
                return self
            except Exception:
                if self.p.poll() is not None:
                    break
                time.sleep(0.1)
        raise RuntimeError(f"{self.impl} server did not start (log: {self.data}.log)")

    def stop(self):
        if self.p and self.p.poll() is None:
            self.p.terminate()
            self.p.wait(15)
        self.p = None

    def restart(self, **env):
        self.stop()
        return self.start(**env)

    def client(self, **kw) -> httpx.Client:
        h = {"Origin": self.url, **kw.pop("headers", {})}
        return httpx.Client(base_url=self.url, timeout=30, follow_redirects=False, headers=h, **kw)

    def sql(self, query: str, args=()) -> list:
        """Đọc / sửa thẳng appmanager.db (chỉ dùng để dựng tình huống test, như khi người dùng sửa tay).
        Ô bí mật bản Go đã mã hoá được mở bằng file khoá của máy chủ test; muốn xem đúng thứ nằm trên đĩa → `sql_raw`."""
        rows = self.sql_raw(query, args)
        if self.impl == "python":
            return rows
        return [tuple(go_server.unseal(self.data, v) for v in row) for row in rows]

    def sql_raw(self, query: str, args=()) -> list:
        c = sqlite3.connect(f"{self.data}/appmanager.db", timeout=15)
        try:
            rows = c.execute(query, args).fetchall()
            c.commit()
            return rows
        finally:
            c.close()

    def destroy(self):
        self.stop()
        go_server.unmount_secret(self.data)
        shutil.rmtree(self.data, ignore_errors=True)


def client(**kw) -> httpx.Client:
    return httpx.Client(base_url=URL, timeout=20, follow_redirects=False, **kw)


def check(code: str, desc: str, cond: bool, detail: str = "", py_bug: str = "") -> bool:
    global _passed, _total
    _total += 1
    if cond:
        _passed += 1
        print(f"ok   {code} {desc}")
    elif py_bug and IMPL == "python":
        _passed += 1
        print(f"xfail {code} {desc} (known Python bug {py_bug}, fixed in Go)")
    else:
        print(f"FAIL {code} {desc}" + (f" — {detail}" if detail else ""))
    sys.stdout.flush()
    return cond


def summary() -> None:
    print(f"SUMMARY {_passed} / {_total}")
    sys.exit(0 if _passed == _total else 1)
