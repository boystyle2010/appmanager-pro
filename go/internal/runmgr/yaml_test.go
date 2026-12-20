package runmgr

import (
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

func baseAttrs() (map[string]any, map[string]any) {
	attrs := map[string]any{
		"Id": "abc", "Name": "/web",
		"Config": map[string]any{"Image": "nginx:old", "Labels": map[string]any{}},
		"HostConfig": map[string]any{
			"NetworkMode": "bridge", "RestartPolicy": map[string]any{"Name": "no"},
		},
		"NetworkSettings": map[string]any{"Networks": map[string]any{"bridge": map[string]any{}}},
	}
	return attrs, map[string]any{}
}

func TestBodyFromYAMLRejects(t *testing.T) {
	attrs, img := baseAttrs()
	_, err := BodyFromYAML(attrs, img, "services:\n  a: {}\n  b: {}\n", "web")
	if err == nil || !strings.Contains(err.Error(), "exactly one service") {
		t.Fatal(err)
	}
	_, err = BodyFromYAML(attrs, img, "services:\n  web:\n    image: n\n    container_name: other\n", "web")
	if err == nil || !strings.Contains(err.Error(), "Renaming") {
		t.Fatal(err)
	}
	_, err = BodyFromYAML(attrs, img, "services:\n  web:\n    image: n\n    restart: sometimes\n", "web")
	if err == nil || !strings.Contains(err.Error(), "Invalid restart policy") {
		t.Fatal(err)
	}
	_, err = BodyFromYAML(attrs, img, "services:\n  web:\n    image: n\n    volumes: ['./x:/y']\n", "web")
	if err == nil || !strings.Contains(err.Error(), "Relative paths") {
		t.Fatal(err)
	}
}

func TestBodyFromYAMLHostClearsPorts(t *testing.T) {
	attrs, img := baseAttrs()
	y := "services:\n  web:\n    image: nginx:new\n    network_mode: host\n    ports: ['80:80']\n    environment: ['A=1']\n"
	b, err := BodyFromYAML(attrs, img, y, "web")
	if err != nil {
		t.Fatal(err)
	}
	host := b.Body["HostConfig"].(map[string]any)
	if host["NetworkMode"] != "host" || host["PortBindings"] != nil {
		t.Fatalf("%v", host["PortBindings"])
	}
	env := b.Body["Env"].([]any)
	if len(env) != 1 || env[0] != "A=1" {
		t.Fatal(env)
	}
	if b.Body["Image"] != "nginx:new" {
		t.Fatal(b.Body["Image"])
	}
}

func TestDockerRunCommandQuotes(t *testing.T) {
	attrs := map[string]any{
		"Name": "/my app",
		"Config": map[string]any{
			"Image": "nginx:latest", "Env": []any{"A=1"},
			"Labels": map[string]any{},
		},
		"HostConfig": map[string]any{
			"NetworkMode":   "bridge",
			"RestartPolicy": map[string]any{"Name": "unless-stopped", "MaximumRetryCount": 0},
			"Binds":         []any{"/data:/data"},
			"Privileged":    true,
		},
		"NetworkSettings": map[string]any{"Networks": map[string]any{}},
	}
	cmd := DockerRunCommand(attrs, map[string]any{"Env": []any{}})
	if !strings.Contains(cmd, "'my app'") || !strings.Contains(cmd, "--privileged") || !strings.Contains(cmd, "-v /data:/data") {
		t.Fatal(cmd)
	}
}

func TestRecreateInvalidYAMLDoesNotStop(t *testing.T) {
	eng := &mem{}
	eng.put(docker.Obj{
		"Id": "1", "Name": "/web", "Image": "sha",
		"Config":     map[string]any{"Image": "nginx", "Labels": map[string]any{}},
		"HostConfig": map[string]any{},
		"State":      map[string]any{"Running": true},
	})
	res := Recreate(t.Context(), Request{
		Name: "web", ImageRef: "nginx", Engine: eng, YamlText: "services:\n  a: {}\n  b: {}\n",
		Pull: boolPtr(false),
	}, func(string) {})
	if len(eng.stopped) != 0 || !strings.Contains(res.Reason, "Invalid configuration") || !strings.Contains(res.Reason, "nothing was changed") {
		t.Fatalf("stopped=%v %v", eng.stopped, res)
	}
}

func boolPtr(b bool) *bool { return &b }
