package compose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

func TestParseAndMergeUI(t *testing.T) {
	raw := "" +
		"# keep\n" +
		"services:\n" +
		"  web:\n" +
		"    image: nginx:1\n" +
		"    ports:\n" +
		"      - \"8080:80\"\n" +
		"    environment:\n" +
		"      - API_TOKEN=s3\n" +
		"      - DEBUG=true\n" +
		"    volumes:\n" +
		"      - /data:/data:ro\n"
	ui, err := ParseYAMLToUI(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	if ui.Str("selected_service") != "web" {
		t.Fatal(ui.Str("selected_service"))
	}
	svc, _ := ui.Get("service")
	if strField(svc, "image") != "nginx:1" || !strFieldBool(svc, "environment") {
		t.Fatal("service")
	}
	envs, _ := uiField(svc, "environment")
	list, _ := envs.([]any)
	if len(list) != 2 || !truthField(list[0], "is_secret") || !truthField(list[1], "is_bool") {
		t.Fatalf("env %#v", list)
	}
	ports, _ := uiField(svc, "ports")
	plist, _ := ports.([]any)
	if strField(plist[0], "host") != "8080" || strField(plist[0], "container") != "80" {
		t.Fatal(plist[0])
	}
	merged, err := MergeUIIntoYAML(raw, ui)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(merged, "nginx:1") || !strings.Contains(merged, "# keep") {
		t.Fatalf("lost comment or image:\n%s", merged)
	}
	ui2 := jsonx.Ordered{
		{Key: "selected_service", Val: "web"},
		{Key: "service", Val: jsonx.Ordered{
			{Key: "image", Val: "nginx:2"},
			{Key: "container_name", Val: "web"},
			{Key: "restart", Val: "always"},
			{Key: "ports", Val: []any{map[string]any{"host": "90", "container": "80", "protocol": "tcp"}}},
			{Key: "volumes", Val: []any{map[string]any{"source": "/data", "target": "/data", "read_only": false}}},
			{Key: "environment", Val: []any{map[string]any{"key": "DEBUG", "value": "false", "is_bool": true, "bool_val": false}}},
		}},
	}
	merged, err = MergeUIIntoYAML(raw, ui2)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseYAMLToUI(merged, "web")
	if err != nil {
		t.Fatal(err)
	}
	svc, _ = again.Get("service")
	if strField(svc, "image") != "nginx:2" || strField(svc, "container_name") != "web" || strField(svc, "restart") != "always" {
		t.Fatal(svc)
	}
	if _, err := ParseYAMLToUI("[]\n", ""); err == nil || !strings.Contains(err.Error(), "mapping") {
		t.Fatal(err)
	}
}

func TestResolveDuplicatesMerge(t *testing.T) {
	root := t.TempDir()
	casa := filepath.Join(root, "casa")
	active := filepath.Join(casa, "web", "docker-compose.yml")
	other := filepath.Join(root, "ad", "web", "docker-compose.yml")
	os.MkdirAll(filepath.Dir(active), 0o755)
	os.MkdirAll(filepath.Dir(other), 0o755)
	os.WriteFile(active, []byte("services:\n  web:\n    image: nginx:1\n"), 0o644)
	os.WriteFile(other, []byte("services:\n  web:\n    image: old\n    x-casaos:\n      icon: a.png\nx-casaos:\n  title: Web\n"), 0o644)
	past := time.Now().Add(-time.Hour)
	os.Chtimes(active, past, past)
	bad := ResolveDuplicates(DupInput{
		Name: "web", Action: "nope", Found: true, ComposePath: active,
		CasaDir: casa, AppDataDir: filepath.Join(root, "ad"),
	})
	if bad.Str("error") != "Unknown action" {
		t.Fatal(bad)
	}
	settings := map[string]string{}
	res := ResolveDuplicates(DupInput{
		Name: "web", Action: "merge", Project: "web", ComposePath: active, Found: true,
		Status: "running", Attrs: docker.Obj{"Created": time.Now().UTC().Format(time.RFC3339Nano)},
		CasaDir: casa, AppDataDir: filepath.Join(root, "ad"),
		Set:      func(k, v string) { settings[k] = v },
		Validate: func(string, string) (bool, string) { return true, "" },
		Backup:   func(string, string) {},
		SaveGood: func(string, string, string) {},
	})
	if !truthyOrdered(res) {
		t.Fatal(res)
	}
	b, _ := os.ReadFile(active)
	if !strings.Contains(string(b), "x-casaos") || !strings.Contains(string(b), "nginx:1") {
		t.Fatalf("%s", b)
	}
	if _, err := os.Stat(active + ".bak"); err != nil {
		t.Fatal(err)
	}
	ob, _ := os.ReadFile(other)
	if !strings.Contains(string(ob), "nginx:1") {
		t.Fatalf("other not merged %s", ob)
	}
}

func strField(v any, k string) string {
	switch o := v.(type) {
	case jsonx.Ordered:
		return o.Str(k)
	default:
		return ""
	}
}

func strFieldBool(v any, k string) bool {
	o, _ := v.(jsonx.Ordered)
	x, ok := o.Get(k)
	_, isList := x.([]any)
	return ok && isList
}

func truthField(v any, k string) bool {
	o, _ := v.(jsonx.Ordered)
	b, _ := o.Get(k)
	x, _ := b.(bool)
	return x
}

func truthyOrdered(o jsonx.Ordered) bool {
	v, ok := o.Get("ok")
	b, _ := v.(bool)
	return ok && b
}
