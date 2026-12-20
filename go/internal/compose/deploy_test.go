package compose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestSanitizeAppID(t *testing.T) {
	if SanitizeAppID("  My App!! ") != "my-app" || SanitizeAppID("---") != "" || SanitizeAppID("a_b") != "a_b" {
		t.Fatal(SanitizeAppID("  My App!! "), SanitizeAppID("---"))
	}
}

func TestGenerateDeployYAML(t *testing.T) {
	y, id, err := GenerateDeployYAML(map[string]any{
		"title": "Nginx", "image": "nginx:latest",
		"ports": []any{map[string]any{"container": "80", "host": "8080", "protocol": "tcp"}},
	})
	if err != nil || id != "nginx" {
		t.Fatal(err, id)
	}
	var doc map[string]any
	if yaml.Unmarshal([]byte(y), &doc) != nil {
		t.Fatal(y)
	}
	svc := doc["services"].(map[string]any)["nginx"].(map[string]any)
	if svc["image"] != "nginx:latest" || svc["container_name"] != "nginx" {
		t.Fatalf("%v", svc)
	}
	casa := doc["x-casaos"].(map[string]any)
	if casa["port_map"] != "8080" || casa["main"] != "nginx" {
		t.Fatalf("%v", casa)
	}
	if _, _, err := GenerateDeployYAML(map[string]any{"title": "x"}); err == nil || !strings.Contains(err.Error(), "Docker image is required") {
		t.Fatal(err)
	}
}

func TestDeployPullFailCleansUp(t *testing.T) {
	root := t.TempDir()
	var logs []string
	d := &Deployer{
		CasaDir: root, AppDataDir: filepath.Join(root, "missing"), DataDir: root,
		CasaExists: func() bool { return true },
		Validate:   func(string, string) (bool, string) { return true, "ok" },
		Run: func(cmd []string, _ string, log func(string)) int {
			if strings.Contains(strings.Join(cmd, " "), "pull") {
				log("pull-err\n")
				return 3
			}
			return 0
		},
	}
	res := d.Deploy("Hello", "services:\n  web:\n    image: nginx\n", func(s string) { logs = append(logs, s) })
	if res["ok"] != false || res["error"] != "Pull failed (exit 3)" {
		t.Fatal(res)
	}
	if _, err := os.Stat(filepath.Join(root, "hello")); !os.IsNotExist(err) {
		t.Fatal("dir left behind")
	}
	all := strings.Join(logs, "")
	if !strings.Contains(all, "[ERROR] Pull failed (exit 3)") || !strings.Contains(all, "$ docker compose") {
		t.Fatal(all)
	}
}

func TestDeployRejectsExistingAndBadID(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "web"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "web", "docker-compose.yml"), []byte("x"), 0o644)
	d := &Deployer{CasaDir: root, AppDataDir: root, CasaExists: func() bool { return true }, Validate: func(string, string) (bool, string) { return true, "" }}
	res := d.Deploy("web", "services:\n  web:\n    image: n\n", func(string) {})
	if !strings.Contains(fmtStr(res["error"]), "already exists") {
		t.Fatal(res)
	}
	res = d.Deploy("!", "services:\n  web:\n    image: n\n", func(string) {})
	if res["error"] != "Invalid App ID" {
		t.Fatal(res)
	}
	d.CasaExists = func() bool { return false }
	d.DataExists = func() bool { return false }
	res = d.Deploy("webapp", "services:\n  web:\n    image: n\n", func(string) {})
	if !strings.Contains(fmtStr(res["error"]), "No host app folder") {
		t.Fatal(res)
	}
}

func fmtStr(v any) string { s, _ := v.(string); return s }
