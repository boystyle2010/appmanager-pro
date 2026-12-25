"""Khởi động AppManager cho bộ test Docker.

AMP_IMPL=go (CI của nhánh beta) chạy binary AMP_GO. Không đặt thì vẫn là uvicorn,
để máy local và nhánh main không đổi.
"""
import os
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


def argv(port, ssl_key=None, ssl_cert=None):
    port = str(port)
    if os.environ.get("AMP_IMPL", "python") == "go":
        go = os.environ.get("AMP_GO", "")
        if not go:
            raise SystemExit("AMP_IMPL=go nhưng chưa có AMP_GO (đường dẫn binary amp)")
        os.environ.setdefault("AMP_WEB_DIR", str(ROOT / "app"))
        cmd = [sys.executable, str(Path(__file__).resolve().parent / "go_server.py"), go, "-listen", f"127.0.0.1:{port}"]
        if ssl_key or ssl_cert:
            if not (ssl_key and ssl_cert):
                raise SystemExit("TLS cần cả chứng chỉ và khoá")
            cmd += ["-tls-cert", ssl_cert, "-tls-key", ssl_key]
        return cmd
    cmd = [sys.executable, "-m", "uvicorn", "app.main:app", "--port", port]
    if ssl_key:
        cmd += ["--ssl-keyfile", ssl_key, "--ssl-certfile", ssl_cert]
    return cmd
