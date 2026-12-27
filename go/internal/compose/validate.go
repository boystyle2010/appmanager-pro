package compose

import (
	"context"
	"github.com/boystyle2010/appmanager-pro/go/internal/yamlx"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// ValidateCompose = validate_compose_yaml(): cú pháp rồi `docker compose config -q`.
// Câu lỗi của thư viện YAML có thể khác ruamel (ALLOWED_DIFF); tiền tố "YAML syntax error: " giữ nguyên.
func ValidateCompose(text, dir string) (bool, string) { return ValidateComposeSet(text, dir, "", nil) }

// ValidateComposeSet: app chạy từ nhiều file — base = lệnh gốc đủ mọi -f, file `path` trong đó được thay bằng nội dung mới.
func ValidateComposeSet(text, dir, path string, base []string) (bool, string) {
	var parsed map[string]any
	if err := yamlx.UnmarshalMap([]byte(text), &parsed); err != nil {
		return false, "YAML syntax error: " + err.Error()
	}
	if _, ok := parsed["services"].(map[string]any); !ok {
		return false, "YAML must define a 'services' section."
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err.Error()
	}
	tmp := filepath.Join(dir, ".appmanager-validate.tmp.yml")
	if err := pyx.WriteOver(tmp, text); err != nil {
		return false, err.Error()
	}
	defer os.Remove(tmp)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := []string{"docker", "compose", "-f", tmp}
	if path != "" && slices.Contains(base, path) {
		args = slices.Clone(base)
		for i := range args {
			if args[i] == path {
				args[i] = tmp
			}
		}
	}
	args = append(args, "config", "-q")
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return false, "Compose validation timed out"
	}
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = "Compose validation failed"
		}
		return false, msg
	}
	return true, "Valid Docker Compose configuration ✓"
}
