# tests/parity — test hộp đen cho bản Python và bản Go

Kế hoạch: `docs/go/PLAN.md`, kịch bản: `docs/go/TESTS.md`. Test chỉ nói chuyện qua HTTP (không import `app.core`), nên
cùng một file chạy cho cả hai bản.

```bash
python -m venv .venv && .venv/bin/pip install -r requirements.txt httpx cryptography
AMP_PY=.venv/bin/python bash tests/parity/run.sh     # go vet + go test + mọi t_*.py trên 2 bản + test chéo
```

- `lib.py` — `check(mã, mô tả, điều kiện, py_bug="FIX-nn")`, `summary()`; env `AMP_URL`, `AMP_IMPL`, `AMP_DATA`.
- `t_*.py` — mỗi nhóm kịch bản một file (`t_h_pages.py` = nhóm H). Chạy riêng:
  `AMP_IMPL=go AMP_URL=http://127.0.0.1:8000 .venv/bin/python tests/parity/t_h_pages.py`.
- `cross/` — chéo phiên bản (lớp X): khởi động Python và Go lần lượt trên CÙNG thư mục dữ liệu.
  Từ khi bản Go mã hoá bí mật trong database (0.35.14-beta.5, `docs/go/SECRETS.md`), Python không đọc được database Go
  đã mở → phần Go → Python của các bộ này hỏng theo thiết kế; chưa viết lại cho chiều Python → Go duy nhất. Không chạy trong CI.
- Khoá bí mật của bản Go: `tests/docker/go_server.py` tạo mount tmpfs riêng `<data>.secret` rồi exec binary — cần root hoặc
  `sudo` không hỏi mật khẩu. `Server.sql()` tự mở ô đã mã hoá, `Server.sql_raw()` trả đúng thứ trên đĩa.
- `tools/render_jinja.py` — dựng template bằng Jinja2 thật để `go test ./internal/jinja` so từng byte.
- `ALLOWED_DIFF.md` — chỗ bản Go cố ý khác bản Python (mỗi dòng có mã FIX).
