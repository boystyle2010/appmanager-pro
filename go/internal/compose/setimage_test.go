package compose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

// TestSetServiceImageMatchesPython: sau khi sửa, dữ liệu YAML (đọc lại) GIỐNG bản ruamel của Python; có đổi / không đổi
// giống nhau; bản Go chỉ đổi đúng 1 dòng (hoặc thêm 1 dòng) khi giá trị một dòng.
func TestSetServiceImageMatchesPython(t *testing.T) {
	cases := []struct {
		text, svc, ref string
		lines          int // số dòng bản Go được phép đổi / thêm (-1 = dựng lại cả file)
	}{
		{"# top\nservices:\n  web:\n    image: nginx:1.0   # pinned\n    ports:\n      - \"80:80\"\n  db:\n    image: postgres\n", "web", "nginx:1.1", 1},
		{"services:\n  web:\n    image: \"nginx:1.0\"\n", "web", "nginx:1.1", 1},
		{"services:\n  web:\n    image: 'nginx:1.0'\n", "web", "nginx:it's", 1},
		{"services:\n  web:\n    image: nginx:1.1\n", "web", "nginx:1.1", 0},
		{"services:\n  web:\n    image: ${IMG:-nginx}\n", "web", "nginx:1.1", 0},
		{"services:\n  web:\n    build: .\n    ports:\n    - 80:80\n\n  db:\n    image: x\n", "web", "nginx:1.1", 1},
		{"services:\n  web:\n    build: .\n    command: |\n      a\n      b\n# tail\n", "web", "nginx:1.1", 1},
		{"x-base: &base\n  image: nginx:1.0\nservices:\n  web:\n    <<: *base\n    ports: [\"80:80\"]\n", "web", "nginx:1.1", 1},
		{"x-img: &img nginx:1.0\nservices:\n  web:\n    image: *img\n  web2:\n    image: *img\n", "web", "nginx:1.1", 1},
		{"services:\n  web:\n    image: &i nginx:1.0\n  web2:\n    image: *i\n", "web", "nginx:1.1", -1},
		{"services:\n  web: {image: nginx:1.0, ports: [\"80:80\"]}\n", "web", "nginx:1.1", 1},
		{"services:\n  web: {build: .}\n", "web", "nginx:1.1", -1},
		{"services:\n  web:\n", "web", "nginx:1.1", 0},
		{"services:\n  other:\n    image: a\n", "web", "nginx:1.1", 0},
		{"services: []\n", "web", "nginx:1.1", 0},
		{"version: '3'\nservices:\n  web:\n    image: >-\n      nginx:1.0\n", "web", "nginx:1.1", -1},
		{"services:\n  web:\n    image: nginx:1.0\n", "web", "reg.example:5000/a/b:2@sha256:abc", 1},
		{"services:\n  web:\n    image: nginx:1.0\n", "web", "yes", 1},
		{"services:\n  \"web\":\n    container_name: wé\n    image: nginx:1.0\n", "web", "nginx:é", 1},
	}
	type pyOut struct {
		Changed bool
		Data    any
		GoData  any
	}
	dir := t.TempDir()
	for i, c := range cases {
		gout, gch := SetServiceImage(c.text, c.svc, c.ref)
		var py pyOut
		p := filepath.Join(dir, "c.yml")
		if err := os.WriteFile(p, []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		pyref.Run(t, `
from pathlib import Path
from ruamel.yaml import YAML
import app.core.app_backup as ab
inp = json.load(sys.stdin)
ch = ab._set_compose_image(inp["p"], inp["svc"], inp["ref"])
y = YAML(typ="safe")
print(json.dumps({"Changed": ch, "Data": y.load(Path(inp["p"]).read_text()), "GoData": y.load(inp["go"])}, default=str))
`, map[string]any{"p": p, "svc": c.svc, "ref": c.ref, "go": gout}, &py)
		if gch != py.Changed {
			t.Errorf("case %d: changed go %v py %v", i, gch, py.Changed)
			continue
		}
		if !gch {
			if gout != c.text {
				t.Errorf("case %d: unchanged but text differs", i)
			}
			continue
		}
		if !equalJSON(py.Data, py.GoData) {
			t.Errorf("case %d: data go %v py %v\n%s", i, py.GoData, py.Data, gout)
		}
		a, b := strings.Split(c.text, "\n"), strings.Split(gout, "\n")
		if c.lines >= 0 {
			changed := 0
			if len(b) == len(a) {
				for j := range a {
					if a[j] != b[j] {
						changed++
					}
				}
			} else {
				changed = len(b) - len(a)
			}
			if changed != c.lines {
				t.Errorf("case %d: %d lines changed, want %d:\n%s", i, changed, c.lines, gout)
			}
		}
	}
}

func equalJSON(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			if !equalJSON(v, y[k]) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !equalJSON(x[i], y[i]) {
				return false
			}
		}
		return true
	}
	return a == b
}
