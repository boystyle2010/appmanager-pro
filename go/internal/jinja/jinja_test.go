package jinja

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/i18n"
)

func repoRoot(t *testing.T) string {
	_, f, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(f), "..", "..", ".."))
}

func TestSmall(t *testing.T) {
	cases := []struct{ src, want string }{
		{"a {{ x }} b", "a &lt;i&gt; b"},
		{"{{ y or 'black' }}", "black"},
		{"{{ 'true' if s else 'false' }}", "false"},
		{"x  {%- if 1 %} y {% endif -%}  z", "x y z"},
		{"{# c #}k{#- c -#} m", "km"},
		{"{% set vi = l == 'vi' %}{{ 'A' if vi else 'B' }}", "A"},
		{"{% macro m(a, b='d') -%}[{{ a }}{{ b }}]{%- endmacro %}{{ m('<') }}{{ m(1, b=2) }}", "[&lt;d][12]"},
		{"{% for e in [1,2,3] %}{{ e }}{% if not loop.last %},{% endif %}{% endfor %}", "1,2,3"},
		{"{{ ['a','<b'] | join(', ') }}|{{ [1,2] | length }}", "a, &lt;b|2"},
		{"{{ {'b': 1, 'a': '<é>'} | tojson }}", `{"a": "\u003c\u00e9\u003e", "b": 1}`},
		{"{{ none }}{{ true }}{{ undefined_var }}", "NoneTrue"},
		{"{% if a %}1{% elif l == 'vi' %}2{% else %}3{% endif %}", "2"},
	}
	for _, c := range cases {
		tpl, err := Parse("t", c.src)
		if err != nil {
			t.Fatalf("%q: %v", c.src, err)
		}
		env := NewEnv(t.TempDir())
		env.cache["t"] = tpl
		got, err := env.Render("t", map[string]any{"x": "<i>", "y": "", "s": false, "l": "vi"})
		if err != nil {
			t.Fatalf("%q: %v", c.src, err)
		}
		if got != c.want {
			t.Errorf("%q\n got %q\nwant %q", c.src, got, c.want)
		}
	}
}

// TestMatchesJinja2 so kết quả với Jinja2 thật (cần python có jinja2: AMP_PY=/đường/dẫn/python).
func TestMatchesJinja2(t *testing.T) {
	py := os.Getenv("AMP_PY")
	if py == "" {
		t.Skip("AMP_PY not set (python with jinja2) — skipping comparison with real Jinja2")
	}
	root := repoRoot(t)
	store := i18n.New(filepath.Join(root, "app", "static", "i18n"))
	env := NewEnv(filepath.Join(root, "app", "templates"))
	env.Globals["build"] = "abc123def456"
	env.Globals["languages"] = Func(func([]any, map[string]any) (any, error) { return store.LanguagesValue(), nil })
	cases := []struct {
		name string
		ctx  map[string]any
	}{
		{"index.html", map[string]any{"version": "0.35.13", "status_bar": "black"}},
		{"index.html", map[string]any{"version": "1.0.0", "status_bar": "default"}},
		{"auth.html", map[string]any{"version": "0.35.13", "is_setup": true}},
		{"auth.html", map[string]any{"version": "0.35.13", "is_setup": false}},
	}
	for _, c := range cases {
		got, err := env.Render(c.name, c.ctx)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		ctx := map[string]any{"build": "abc123def456"}
		for k, v := range c.ctx {
			ctx[k] = v
		}
		js, _ := json.Marshal(ctx)
		out, err := exec.Command(py, filepath.Join(root, "tests", "parity", "tools", "render_jinja.py"), c.name, string(js)).Output()
		if err != nil {
			t.Fatalf("python render %s: %v", c.name, err)
		}
		if got != string(out) {
			t.Errorf("%s %v: differs from Jinja2 (go %d bytes, jinja %d bytes) first diff at %d: go %q / jinja %q",
				c.name, c.ctx, len(got), len(out), firstDiff(got, string(out)), around(got, firstDiff(got, string(out))), around(string(out), firstDiff(got, string(out))))
		}
	}
}

func firstDiff(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return i
		}
	}
	if len(a) < len(b) {
		return len(a)
	}
	return len(b)
}

func around(s string, i int) string {
	lo, hi := i-60, i+60
	if lo < 0 {
		lo = 0
	}
	if hi > len(s) {
		hi = len(s)
	}
	return strings.ReplaceAll(s[lo:hi], "\n", "⏎")
}
