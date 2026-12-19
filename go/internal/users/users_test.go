package users

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// RoleAllows / DeniedDetail so với users.role_allows / denied_detail của bản Python trên nhiều route.
func TestRoleAllowsMatchesPython(t *testing.T) {
	py := os.Getenv("AMP_PY")
	if py == "" {
		t.Skip("AMP_PY not set")
	}
	paths := []string{"/api/auth/me", "/api/auth/security", "/api/auth/logout", "/api/auth/password", "/api/auth/2fa/setup",
		"/api/auth/2fa/enable", "/api/auth/2fa/disable", "/api/auth/2fa/backup-codes", "/api/auth/2fa/other", "/api/auth/me/x",
		"/api/apps", "/api/apps/x/compose", "/api/apps/x/compose/validate", "/api/apps/x/run-command", "/api/apps/x/logs",
		"/api/apps/x/update", "/api/apps/x/start", "/api/apps/x/stop", "/api/apps/x/restart", "/api/apps/x/check", "/api/apps/x/prefs",
		"/api/apps/x/uninstall", "/api/apps/x/y/update", "/api/tokens", "/api/tokens/x", "/api/users", "/api/usersx", "/api/audit",
		"/api/sso", "/api/sso/test", "/api/homeos-link", "/api/config/export", "/api/notify", "/api/notify/webpush", "/api/setup/x",
		"/api/system/api-status", "/api/system/registry-logins", "/api/system/caches", "/api/system/info", "/api/updates/check",
		"/api/update-all", "/api/update-all/excluded", "/api/backups/restore", "/api/backups", "/api/vulns/scan", "/api/vulns/accept",
		"/api/vulns/settings", "/api/servers/1/check", "/api/servers/1/update-all", "/api/servers/1/apps/x/update",
		"/api/servers/1/apps/x/logs", "/api/servers/1/backups/restore", "/api/servers", "/api/jobs/1", "/api/history",
		"/ws/logs/x", "/ws/logs/x/y", "/ws/task-manager", "/ws/update/x", "/ws/update-all", "/ws/deploy", "/", "/login"}
	type c struct{ Role, Method, Path string }
	var cases []c
	for _, role := range []string{"admin", "operator", "viewer", "", "root"} {
		for _, m := range []string{"GET", "HEAD", "POST", "PUT", "DELETE", "post"} {
			for _, p := range paths {
				cases = append(cases, c{role, m, p})
			}
		}
	}
	in, _ := json.Marshal(cases)
	_, f, _, _ := runtime.Caller(0)
	cmd := exec.Command(py, "-c", `import sys, json
from app.core.users import role_allows, denied_detail
print(json.dumps([[role_allows(x["Role"], x["Method"], x["Path"]), denied_detail(x["Role"])] for x in json.load(sys.stdin)]))`)
	cmd.Dir = filepath.Clean(filepath.Join(filepath.Dir(f), "..", "..", ".."))
	cmd.Stdin = strings.NewReader(string(in))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v", err)
	}
	var want [][2]any
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatal(err)
	}
	for i, x := range cases {
		if got := RoleAllows(x.Role, x.Method, x.Path); got != want[i][0].(bool) {
			t.Errorf("RoleAllows(%q, %s, %s) = %v, python %v", x.Role, x.Method, x.Path, got, want[i][0])
		}
		if got := DeniedDetail(x.Role); got != want[i][1].(string) {
			t.Errorf("DeniedDetail(%q) = %q, python %q", x.Role, got, want[i][1])
		}
	}
}
