package apps

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// FIX-42: danh sách app dựng từ daemon Docker giả.
func TestComposePathNeedsProof(t *testing.T) {
	root := t.TempDir()
	victim := filepath.Join(root, "stack", "victim", "docker-compose.yml")
	write(t, victim, "services:\n  db:\n    image: postgres:16\n  web:\n    image: ${WEB_IMAGE}\n")
	broken := filepath.Join(root, "stack", "broken", "docker-compose.yml")
	write(t, broken, "services:\n  web: [\n")
	loop := filepath.Join(root, "stack", "loop", "docker-compose.yml")
	write(t, loop, "services: &s\n  web:\n    <<: *s\n    image: nginx\n")
	casa := filepath.Join(root, "casa")
	write(t, filepath.Join(casa, "plex", "docker-compose.yml"), "name: plex\nservices:\n  plex:\n    image: linuxserver/plex:1\nx-casaos:\n  title: {en_US: Plex}\n")

	type c struct {
		name, image      string
		labels, inImage  map[string]string
		wantPath, wantIs string
	}
	lb := func(project, service, file, hash string) map[string]string {
		m := map[string]string{"com.docker.compose.project": project, "com.docker.compose.service": service}
		if file != "" {
			m["com.docker.compose.project.config_files"] = file
			m["com.docker.compose.project.working_dir"] = filepath.Dir(file)
		}
		if hash != "" {
			m["com.docker.compose.config-hash"] = hash
		}
		return m
	}
	evil := lb("victim", "db", victim, "abc")
	evilWeb := lb("victim", "web", victim, "abc")
	cases := []c{
		{"real-db", "postgres:16", lb("victim", "db", victim, "h1"), nil, victim, ""},
		{"real-old-compose", "docker.io/library/postgres:15", lb("victim", "db", victim, ""), nil, victim, ""},
		{"real-var", "acme/web:2", lb("victim", "web", victim, "h2"), nil, victim, ""},
		{"real-repo-edited", "bitnami/postgresql:16", lb("victim", "db", victim, "h3"), nil, victim, ""},
		{"real-broken-file", "nginx:1", lb("broken", "web", broken, "h4"), nil, broken, ""},
		{"real-loop-file", "nginx:1", lb("loop", "web", loop, "h4"), nil, loop, ""},
		{"evil-image", "evil/app:1", evil, evil, "", "mismatch"},
		{"evil-var", "evil/app:1", evilWeb, evilWeb, "", "mismatch"},
		{"evil-no-hash", "evil/app:1", lb("victim", "db", victim, ""), nil, "", "mismatch"},
		{"evil-service", "postgres:16", lb("victim", "nope", victim, "h5"), nil, "", "mismatch"},
		{"evil-casa", "evil/app:1", lb("plex", "plex", "", ""), lb("plex", "plex", "", ""), "", "mismatch"},
		{"real-casa", "linuxserver/plex:2", lb("plex", "plex", "", "h6"), nil, filepath.Join(casa, "plex", "docker-compose.yml"), ""},
	}
	// FIX-51: nhiều file
	multi := filepath.Join(root, "stack", "multi")
	base, over, pin, mine := filepath.Join(multi, "docker-compose.yml"), filepath.Join(multi, "over.yml"), filepath.Join(multi, "pin.yml"), filepath.Join(root, "stack", "evil", "x.yml")
	write(t, base, "services:\n  web:\n    image: nginx:1\n")
	write(t, over, "services:\n  web:\n    environment: [A=1]\n")
	write(t, pin, "services:\n  web:\n    image: nginx:2\n")
	write(t, mine, "services:\n  db:\n    image: evil/app:1\n")
	many := func(m map[string]string, files ...string) map[string]string {
		m["com.docker.compose.project.config_files"] = strings.Join(files, ",")
		return m
	}
	evilMany := many(lb("victim", "db", victim, "abc"), victim, mine)
	cases = append(cases,
		c{"multi-real", "nginx:1", many(lb("multi", "web", base, "m1"), base, over), nil, base, ""},
		c{"multi-pin", "nginx:2", many(lb("multi", "web", base, "m2"), base, over, pin), nil, pin, ""},
		c{"multi-missing", "nginx:1", many(lb("multi", "web", base, "m3"), base, filepath.Join(multi, "gone.yml")), nil, "", "not_mounted"},
		c{"evil-multi", "evil/app:1", evilMany, evilMany, "", "mismatch"},
		c{"evil-multi-no-hash", "evil/app:1", many(lb("victim", "db", victim, ""), victim, mine), nil, "", "mismatch"})
	noImage := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path[strings.Index(r.URL.Path[1:], "/")+1:]
		if p == "/containers/json" {
			var ids []any
			for _, x := range cases {
				ids = append(ids, map[string]any{"Id": "id-" + x.name})
			}
			_ = json.NewEncoder(w).Encode(ids)
			return
		}
		for _, x := range cases {
			switch p {
			case "/containers/id-" + x.name + "/json":
				_ = json.NewEncoder(w).Encode(map[string]any{"Id": "id-" + x.name, "Name": "/" + x.name, "Image": "img-" + x.name,
					"Config": map[string]any{"Image": x.image, "Labels": x.labels}, "State": map[string]any{"Status": "running"}})
				return
			case "/images/img-" + x.name + "/json":
				if x.name == noImage {
					w.WriteHeader(500)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"Id": "img-" + x.name, "RepoTags": []string{x.image}, "Config": map[string]any{"Labels": x.inImage}})
				return
			}
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(srv.URL, "http://"))
	s := New(nil, docker.New(), casa, filepath.Join(root, "data"), "0")
	for round := 0; round < 2; round++ { // lần 2 đọc từ bộ đệm
		l, err := s.ListAll(context.Background(), false)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]*App{}
		for _, a := range l.Apps {
			got[a.Name] = a
		}
		for _, x := range cases {
			a := got[x.name]
			if a == nil || a.ComposePath != x.wantPath || a.Str("compose_issue") != x.wantIs {
				t.Errorf("%s: path %q issue %q", x.name, a.ComposePath, a.Str("compose_issue"))
			}
		}
		want := "docker compose -p multi --project-directory " + multi + " -f " + base + " -f " + over
		if cmd := joined(t)(s.ComposeCmd(base, "multi-real")); cmd != want {
			t.Error(cmd)
		}
		if cmd := joined(t)(s.ComposeCmd(pin, "multi-pin")); cmd != want+" -f "+pin {
			t.Error(cmd)
		}
		if cmd := joined(t)(s.ComposeCmd(victim, "real-db")); cmd != "docker compose -f "+victim {
			t.Error(cmd)
		}
		if e := got["multi-missing"].Str("compose_expected"); !strings.HasSuffix(e, "gone.yml") {
			t.Error(e)
		}
		if n := len(s.ComposeFiles("multi-pin")) + len(s.ComposeFiles("real-db")) + len(s.ComposeFiles("evil-multi")); n != 3 {
			t.Error(n)
		}
		if got["evil-casa"].Title == "Plex" {
			t.Error("forged project took the CasaOS title")
		}
	}
	// danh sách app được đọc lại giữa chừng: file override bị xoá / không đọc được image thì từ chối, không chạy một file
	list := func() {
		if _, err := s.ListAll(context.Background(), false); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(want, path, name string) {
		t.Helper()
		cmd, err := s.ComposeCmd(path, name)
		var ce *ComposeFilesError
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), want) {
			t.Error(cmd, err)
		}
	}
	captured, _ := s.ComposeCmd(base, "multi-real")
	_ = os.Rename(over, over+".x")
	refused(over+" cannot be read", base, "multi-real")
	list()
	refused(over+" cannot be read", base, "multi-real")
	if err := CheckComposeFiles(captured, "multi-real"); err == nil || s.ComposeFiles("multi-real") != nil {
		t.Error("a missing file was not noticed", err)
	}
	_ = os.Rename(over+".x", over)
	noImage = "multi-real"
	list()
	refused("they do not match this container", base, "multi-real")
	if err := CheckComposeFiles(captured, "multi-real"); err != nil {
		t.Error(err)
	}
	noImage = ""
	list()
	refused("is not one of them", victim, "multi-real")
}

func joined(t *testing.T) func([]string, error) string {
	return func(cmd []string, err error) string {
		if err != nil {
			t.Error(err)
		}
		return strings.Join(cmd, " ")
	}
}

func TestImageRepo(t *testing.T) {
	for in, want := range map[string]string{
		"nginx": "docker.io/library/nginx", "docker.io/nginx:1": "docker.io/library/nginx", "library/nginx": "docker.io/library/nginx",
		"a/b:1": "docker.io/a/b", "index.docker.io/a/b": "docker.io/a/b", "ghcr.io/a/b@sha256:0": "ghcr.io/a/b",
		"localhost:5000/x:1": "localhost:5000/x", "reg:5000/a/b": "reg:5000/a/b"} {
		if got := imageRepo(in); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
}
