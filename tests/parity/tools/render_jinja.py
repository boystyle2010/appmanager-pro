"""Dựng một template bằng Jinja2 THẬT, đúng cấu hình của bản Python (Jinja2Templates của Starlette: autoescape),
để test Go (go/internal/jinja) so từng byte. Dùng: python render_jinja.py <tên template> '<JSON biến>'.
Biến toàn cục giống app/main.py: build (đưa trong JSON), languages() (đọc app/static/i18n như bản Python)."""
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT))

import jinja2  # noqa: E402

from app.core import i18n  # noqa: E402

name, ctx = sys.argv[1], json.loads(sys.argv[2])
env = jinja2.Environment(loader=jinja2.FileSystemLoader(str(ROOT / "app" / "templates")), autoescape=jinja2.select_autoescape())
env.globals["build"] = ctx.pop("build", "")
env.globals["languages"] = i18n.languages
sys.stdout.write(env.get_template(name).render(**ctx))
