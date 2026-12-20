package compose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConvertRollback(t *testing.T) {
	parent := t.TempDir()
	folder := filepath.Join(parent, "app")
	renamed := []string{}
	started := 0
	c := &Converter{
		Now: func() time.Time { return time.Unix(100, 0) },
		Inspect: func(string) (map[string]any, error) {
			return map[string]any{
				"Config":     map[string]any{"Image": "nginx", "Labels": map[string]any{}},
				"HostConfig": map[string]any{},
				"State":      map[string]any{"Status": "running"},
			}, nil
		},
		Stop:   func(string) error { return nil },
		Rename: func(a, b string) error { renamed = append(renamed, a+"->"+b); return nil },
		Start:  func(string) error { started++; return nil },
		Run: func(cmd []string, _ string, _ func(string)) int {
			if strings.Contains(strings.Join(cmd, " "), " up ") {
				return 1
			}
			return 0
		},
	}
	res := c.Convert("web", folder, "services:\n  web:\n    image: nginx\n", func(string) {})
	if res["ok"] != false || !strings.Contains(fmtErr(res["error"]), "docker compose up failed") {
		t.Fatal(res)
	}
	if len(renamed) != 2 || renamed[1] != "web-pre-compose-100->web" || started != 1 {
		t.Fatalf("renamed %v started %d", renamed, started)
	}
	if _, err := os.Stat(filepath.Join(folder, "docker-compose.yml.failed")); err != nil {
		t.Fatal(err)
	}
}

func TestConvertRejects(t *testing.T) {
	c := &Converter{Inspect: func(string) (map[string]any, error) {
		return map[string]any{"Config": map[string]any{"Labels": map[string]any{"com.docker.compose.project": "p"}}, "HostConfig": map[string]any{}, "State": map[string]any{}}, nil
	}}
	parent := t.TempDir()
	if c.Convert("web", filepath.Join(parent, "a"), "x", func(string) {})["error"] != "Already managed by Docker Compose" {
		t.Fatal("compose")
	}
	c.Inspect = func(string) (map[string]any, error) {
		return map[string]any{"Config": map[string]any{}, "HostConfig": map[string]any{"AutoRemove": true}, "State": map[string]any{}}, nil
	}
	if !strings.Contains(fmtErr(c.Convert("web", filepath.Join(parent, "b"), "x", func(string) {})["error"]), "--rm") {
		t.Fatal("rm")
	}
	if c.Convert("web", "relative", "x", func(string) {})["error"] != "Enter an absolute folder path" {
		t.Fatal("folder")
	}
}

func TestGenerateComposeAlready(t *testing.T) {
	_, err := GenerateCompose("web", map[string]any{"Config": map[string]any{"Labels": map[string]any{"com.docker.compose.project": "p"}}}, nil, "/DATA")
	if err == nil || !strings.Contains(err.Error(), "already managed") {
		t.Fatal(err)
	}
}

func fmtErr(v any) string { s, _ := v.(string); return s }
