#!/bin/sh
# Image Go không có CPython. Helper tự cập nhật của bản Python vẫn chạy:
#   python -c "… urlopen('http://127.0.0.1:8000/login') …"
# Chỉ câu đó được trả lời (cùng việc với `amp healthcheck`). Lệnh khác thì lỗi.
if [ "$1" = "-c" ]; then
  case "$2" in
    *http://127.0.0.1:8000/login*)
      exec /usr/local/bin/amp healthcheck
      ;;
  esac
fi
echo "python is not installed in the Go image" >&2
exit 1
