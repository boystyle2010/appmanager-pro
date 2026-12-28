package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/config"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

// FIX-60: lệnh lưu / trả lại compose được dựng một lần; file override mất giữa chừng thì không `up` bằng một file.
func TestSaveNeverRunsWithOneOfSeveralFiles(t *testing.T) {
	d := t.TempDir()
	base, over := filepath.Join(d, "a.yml"), filepath.Join(d, "b.yml")
	for _, f := range []string{base, over} {
		if err := os.WriteFile(f, []byte("services:\n  web:\n    image: nginx:1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ran := filepath.Join(d, "ran")
	_ = os.WriteFile(filepath.Join(d, "docker"), []byte("#!/bin/sh\necho \"$@\" >> "+ran+"\n"), 0o755)
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"Id": "c1"}})
		case strings.HasSuffix(r.URL.Path, "/containers/c1/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "c1", "Name": "/web", "Image": "i1", "State": map[string]any{"Status": "running"},
				"Config": map[string]any{"Image": "nginx:1", "Labels": map[string]string{"com.docker.compose.project": "p", "com.docker.compose.service": "web",
					"com.docker.compose.config-hash": "h", "com.docker.compose.project.config_files": base + "," + over, "com.docker.compose.project.working_dir": d}}})
		case strings.HasSuffix(r.URL.Path, "/images/i1/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "i1", "RepoTags": []string{"nginx:1"}, "Config": map[string]any{}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(srv.URL, "http://"))
	s := &Server{cfg: &config.Config{DataDir: d}, docker: docker.New()}
	s.apps = apps.New(nil, s.docker, filepath.Join(d, "casa"), filepath.Join(d, "data"), "0")
	list := func() {
		if _, err := s.apps.ListAll(t.Context(), false); err != nil {
			t.Fatal(err)
		}
	}
	list()
	a := s.applier("web", over)
	if rc, out := a.Up("web", over, d, nil); rc != 0 {
		t.Fatal(out)
	}
	_ = os.Remove(over)
	list()
	if rc, out := a.Up("web", over, d, []string{"--force-recreate"}); rc == 0 || !strings.Contains(out, over) {
		t.Fatal(rc, out)
	}
	if ok, msg := s.applier("web", base).Validate("services: {web: {image: x}}", d); ok || !strings.Contains(msg, over) {
		t.Fatal(ok, msg)
	}
	got, _ := os.ReadFile(ran)
	if want := "compose -p p --project-directory " + d + " -f " + base + " -f " + over + " up -d --remove-orphans\n"; string(got) != want {
		t.Fatalf("%q", got)
	}
}
