"""Khung test hộp đen (docs/go/TESTS.md mục 1.2): chỉ nói chuyện qua HTTP với máy chủ — KHÔNG import app.core —
nên cùng một test chạy cho bản Python và bản Go.

Biến môi trường: AMP_URL (vd http://127.0.0.1:8801), AMP_IMPL=python|go, AMP_DATA (thư mục dữ liệu của máy đang test).
Mỗi kịch bản in `ok   <mã> <mô tả>` / `FAIL <mã> …`; cuối in `SUMMARY a / b` như các bộ tests/docker.
Ô gắn `py_bug="FIX-nn"`: lỗi của bản Python đã sửa trong bản Go (docs/go/PLAN.md mục 7) — chạy bản Python thì ô đó
được phép đỏ (in `xfail`), không tính là hỏng."""
import os
import sys

import httpx

URL = os.environ.get("AMP_URL", "http://127.0.0.1:8000").rstrip("/")
IMPL = os.environ.get("AMP_IMPL", "python")
DATA = os.environ.get("AMP_DATA", "")
HOST = URL.split("://", 1)[1]

_passed = 0
_total = 0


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
