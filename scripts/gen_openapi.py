"""Sinh go/internal/httpapi/apidocs/openapi.json = /openapi.json của bản Python và guide.json = _API_GUIDE
(mục "API cho tự động hoá" của /docs). Bản Go nhúng 2 file này.

Chạy lại sau khi thêm / đổi API trong app/main.py (test tests/parity/t_h_docs.py báo khi file cũ):
    python scripts/gen_openapi.py
Phiên bản trong info.version được thay bằng "__AMP_VERSION__" (bản Go điền APP_VERSION lúc chạy).
"""
import json
import os
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / "go" / "internal" / "httpapi" / "apidocs" / "openapi.json"
GUIDE = OUT.with_name("guide.json")


def main() -> int:
    os.environ["APP_DATA_DIR"] = tempfile.mkdtemp(prefix="amp-openapi-")
    sys.path.insert(0, str(ROOT))
    from app import main as m  # noqa: E402

    schema = json.loads(json.dumps(m._openapi_schema()))
    schema["info"]["version"] = "__AMP_VERSION__"
    # Giống JSONResponse của Starlette (json.dumps ensure_ascii=False, separators=(",", ":"))
    data = json.dumps(schema, ensure_ascii=False, allow_nan=False, indent=None, separators=(",", ":"))
    guide = json.dumps([list(g) for g in m._API_GUIDE], ensure_ascii=False, indent=1) + "\n"
    files = {OUT: data, GUIDE: guide}
    if "--check" in sys.argv:
        stale = [f for f, d in files.items() if not f.exists() or f.read_text(encoding="utf-8") != d]
        for f in stale:
            print(f"{f.relative_to(ROOT)} is out of date: run python scripts/gen_openapi.py")
        return 1 if stale else 0
    for f, d in files.items():
        f.write_text(d, encoding="utf-8")
    print(f"wrote {OUT.relative_to(ROOT)} ({len(data)} bytes, {len(schema.get('paths') or {})} paths)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
