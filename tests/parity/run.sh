#!/usr/bin/env bash
# Chạy bộ test hộp đen cho CẢ bản Python và bản Go (docs/go/TESTS.md). Chạy từ gốc repo:
#   AMP_PY=/đường/dẫn/python bash tests/parity/run.sh
# AMP_PY = python đã cài requirements.txt (+ httpx). Cần Go ≥ 1.26 (tự tải toolchain theo go/go.mod).
# Thoát mã 1 nếu có dòng FAIL / thiếu SUMMARY.
set -uo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
PY=${AMP_PY:-python3}
WORK=$(mktemp -d /tmp/amp-parity.XXXXXX)
trap 'kill $(jobs -p) 2>/dev/null; rm -rf "$WORK"' EXIT
cd "$ROOT"
FAILED=0

echo "=== go vet + go test"
( cd go && go vet ./... && AMP_PY="$PY" go test ./... ) || FAILED=1
( cd go && go build -o "$WORK/amp" ./cmd/amp ) || exit 1

port() { "$PY" -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }
wait_up() { for _ in $(seq 100); do curl -s -o /dev/null "$1/manifest.json" && return 0; sleep 0.2; done; echo "server $1 did not start"; return 1; }

PP=$(port); GP=$(port)
APP_DATA_DIR="$WORK/py" "$PY" -m uvicorn app.main:app --host 127.0.0.1 --port "$PP" >"$WORK/py.log" 2>&1 &
APP_DATA_DIR="$WORK/go" AMP_WEB_DIR="$ROOT/app" "$WORK/amp" -listen "127.0.0.1:$GP" >"$WORK/go.log" 2>&1 &
wait_up "http://127.0.0.1:$PP" && wait_up "http://127.0.0.1:$GP" || exit 1

suite() {  # suite <tên> <impl> <url> <file>
  echo "=== $1 ($2)"
  out=$(AMP_IMPL=$2 AMP_URL=$3 "$PY" -u "$4" 2>&1); echo "$out" | grep -vE "^ok "
  if echo "$out" | grep -qE "^FAIL|^Traceback" || ! echo "$out" | grep -q "^SUMMARY"; then FAILED=1; fi
}
for t in tests/parity/t_*.py; do
  suite "$(basename "$t")" python "http://127.0.0.1:$PP" "$t"
  suite "$(basename "$t")" go "http://127.0.0.1:$GP" "$t"
done
echo "=== cross Python <-> Go (same data folder)"
out=$(AMP_PY="$PY" AMP_GO="$WORK/amp" "$PY" -u tests/parity/cross/x_db.py 2>&1); echo "$out" | grep -vE "^ok "
if echo "$out" | grep -qE "^FAIL|^Traceback" || ! echo "$out" | grep -q "^SUMMARY"; then FAILED=1; fi
echo; [ $FAILED = 0 ] && echo "ALL PASSED" || echo "SOME TESTS FAILED"
exit $FAILED
