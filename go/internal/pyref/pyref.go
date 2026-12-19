// Package pyref chạy đoạn Python của bản gốc (AMP_PY = python có requirements) để test so kết quả Go ↔ Python.
// Chỉ dùng trong *_test.go. Không có AMP_PY → bỏ qua test.
package pyref

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Run chạy `code` (đã có sẵn `import sys, json`; dữ liệu vào = json.load(sys.stdin)), đọc JSON in ra.
func Run(t *testing.T, code string, in any, out any) {
	t.Helper()
	py := os.Getenv("AMP_PY")
	if py == "" {
		t.Skip("AMP_PY not set")
	}
	_, f, _, _ := runtime.Caller(0)
	cmd := exec.Command(py, "-c", "import sys, json\n"+code)
	cmd.Dir = filepath.Clean(filepath.Join(filepath.Dir(f), "..", "..", ".."))
	cmd.Env = append(os.Environ(), "APP_DATA_DIR="+t.TempDir())
	b, _ := json.Marshal(in)
	cmd.Stdin = strings.NewReader(string(b))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	res, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, stderr.String())
	}
	if err := json.Unmarshal(res, out); err != nil {
		t.Fatalf("python output: %v\n%s", err, res)
	}
}
