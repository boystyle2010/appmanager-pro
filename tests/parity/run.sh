#!/usr/bin/env bash
# Chạy bộ test hộp đen cho CẢ bản Python và bản Go (docs/go/TESTS.md). Chạy từ gốc repo:
#   AMP_PY=/đường/dẫn/python bash tests/parity/run.sh
# AMP_PY = python đã cài requirements.txt (+ httpx). Cần Go ≥ 1.26 (tự tải toolchain theo go/go.mod).
# Mỗi file t_*.py tự khởi động máy chủ mới (thư mục dữ liệu riêng) cho bản đang test. Thoát mã 1 nếu có FAIL.
set -uo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
export AMP_PY=${AMP_PY:-python3}
WORK=$(mktemp -d /tmp/amp-parity.XXXXXX)
trap 'rm -rf "$WORK"' EXIT
cd "$ROOT"
FAILED=0

echo "=== go vet + go test"
( cd go && go vet ./... && go test ./... ) || FAILED=1
( cd go && go build -o "$WORK/amp" ./cmd/amp ) || exit 1
export AMP_GO="$WORK/amp"

suite() {  # suite <tên> <impl> <file>
  echo "=== $1 ($2)"
  out=$(AMP_IMPL=$2 timeout 900 "$AMP_PY" -u "$3" 2>&1); echo "$out" | grep -vE "^ok "
  if echo "$out" | grep -qE "^FAIL|^Traceback" || ! echo "$out" | grep -q "^SUMMARY"; then FAILED=1; fi
}
for t in tests/parity/t_*.py; do
  suite "$(basename "$t")" python "$t"
  suite "$(basename "$t")" go "$t"
done
for t in tests/parity/cross/x_*.py; do suite "$(basename "$t")" cross "$t"; done
echo; [ $FAILED = 0 ] && echo "ALL PASSED" || echo "SOME TESTS FAILED"
exit $FAILED
