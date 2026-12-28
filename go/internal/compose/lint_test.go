package compose

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

func dumpPy(v any) string {
	s, _ := jsonx.Dumps(v, jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
	return s
}

// lintKnownDiff: câu lỗi cú pháp YAML của yaml.v3 khác ruamel (mã / dòng / cột vẫn so) — xem ALLOWED_DIFF.
func syntaxOnly(ps []jsonx.Ordered) bool {
	for _, p := range ps {
		c, _ := p.Get("code")
		switch c {
		case "yaml", "yaml_mapping", "yaml_colon", "yaml_indent", "yaml_quote", "yaml_alias":
			return true
		}
	}
	return false
}

func stripDetail(ps []jsonx.Ordered) []any {
	out := []any{}
	for _, p := range ps {
		q := jsonx.Ordered{}
		for _, kv := range p {
			if kv.Key == "msg" || kv.Key == "params" || kv.Key == "len" {
				continue
			}
			q = append(q, kv)
		}
		out = append(out, q)
	}
	return out
}

func TestLintMatchesPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/lint_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []string
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	var py []string
	pyref.Run(t, `
from app.core.compose_lint import lint
print(json.dumps([json.dumps(lint(c)) for c in json.load(sys.stdin)]))
`, cases, &py)
	for i, c := range cases {
		got := Lint(c)
		g := dumpPy(anyOf(got))
		if g == py[i] {
			continue
		}
		v, _ := jsonx.Loads([]byte(py[i]))
		var want []jsonx.Ordered
		for _, x := range v.([]any) {
			want = append(want, x.(jsonx.Ordered))
		}
		if syntaxOnly(want) && dumpPy(stripDetail(got)) == dumpPy(stripDetail(want)) {
			continue // chỉ khác câu lỗi cú pháp
		}
		t.Errorf("case %d %q:\ngo %s\npy %s", i, c, g, py[i])
	}
}

func anyOf(xs []jsonx.Ordered) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

func TestLocateMatchesPython(t *testing.T) {
	text := "services:\n  web:\n    image: x\n    ports:\n      - \"80:80\"\n      - target: 81\n        pulished: 8081\n    restart: nope\n  db:\n    image: y\nnetworks:\n  front:\n    drivr: x\n"
	msgs := []string{
		"validating /tmp/x.yml: services.web.ports.1 additional properties 'pulished' not allowed",
		"services.web.ports.1 Additional property pulished is not allowed",
		"services.web.restart must be a string",
		"services.web.ports.0 invalid",
		"services.web.ports.9 out of range",
		"services.nope.image required",
		"networks.front additional properties 'drivr', 'other' not allowed",
		"some other error\nvalidating /tmp/x.yml: services.db additional properties 'zzz' not allowed\n",
		"no path here",
		"",
		"services.web: additional property 'restart' and property 'image' bad",
	}
	var py []string
	pyref.Run(t, `
from app.core.compose_lint import locate_compose_error
inp = json.load(sys.stdin)
print(json.dumps([json.dumps(locate_compose_error(t, m)) for t, m in inp]))
`, append(pairs(text, msgs), [2]string{"- not a map\n", msgs[0]}, [2]string{"a: [\n", msgs[0]}), &py)
	all := append(pairs(text, msgs), [2]string{"- not a map\n", msgs[0]}, [2]string{"a: [\n", msgs[0]})
	for i, c := range all {
		if g := dumpPy(anyOf(LocateComposeError(c[0], c[1]))); g != py[i] {
			t.Errorf("locate %q:\ngo %s\npy %s", c[1], g, py[i])
		}
	}
}

func pairs(text string, msgs []string) [][2]string {
	var out [][2]string
	for _, m := range msgs {
		out = append(out, [2]string{text, m})
	}
	return out
}

// FIX-63: dòng rất dài / lồng rất sâu — tìm vị trí lỗi phải xong trong vài giây.
func TestLintLongLinesFinishQuickly(t *testing.T) {
	rep := strings.Repeat
	for name, c := range map[string]struct {
		text      string
		line, col int // 0 = không kiểm
		code      string
	}{
		"40000 brackets": {rep("[", 40000) + rep("]", 40000), 1, 101, "yaml"},
		"40000 dashes":   {"a: 1\nb:\n" + rep("- ", 40000) + "a", 3, 201, "yaml"},
		"40000 maps":     {"x: " + rep("{a: ", 40000) + "1" + rep("}", 40000), 1, 404, "yaml"},
		"wrong closer":   {"a: [" + rep("a, ", 60000) + "}", 1, 0, "yaml"},
		"map in a list":  {"a: [" + rep("a, ", 60000) + "b: c: d]", 1, 0, ""},
		"missing comma":  {"a: [" + rep("a, ", 60000) + "'b' 'c']", 1, 0, "yaml"},
		"two values":     {"a: " + rep("b", 50000) + ": c", 1, 50004, "yaml_mapping"},
		"unknown alias":  {"a: [" + rep("a, ", 60000) + "*nope]", 1, 180005, "yaml_alias"},
		"bad character":  {"a: [" + rep("a, ", 60000) + "@x]", 1, 0, "yaml"},
		"many lines":     {"a: [\n" + rep("  a,\n", 60000) + "'b' 'c']", 0, 0, "yaml"},
		"long lines":     {"a: [\n" + rep("  "+rep("a, ", 1000)+"\n", 200) + "'b' 'c']", 0, 0, "yaml"},
	} {
		start := time.Now()
		got := Lint(c.text)
		if took := time.Since(start); took > 10*time.Second {
			t.Errorf("%s: %s", name, took)
		}
		if len(got) == 0 {
			t.Errorf("%s: no error", name)
			continue
		}
		line, _ := got[0].Get("line")
		col, _ := got[0].Get("col")
		if c.line != 0 && line != c.line || c.col != 0 && col != c.col || c.code != "" && got[0].Str("code") != c.code {
			t.Errorf("%s: %v", name, got[0])
		}
	}
}
