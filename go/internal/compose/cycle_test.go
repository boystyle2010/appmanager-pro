package compose

import (
	"fmt"
	"strings"
	"testing"
)

// FIX-47: trước đây mỗi file này làm cả tiến trình tắt (stack overflow, không recover được).
func TestSelfReferencingYAMLIsAnError(t *testing.T) {
	bomb := "a0: &a0 [x, x, x, x, x, x, x, x, x]\n"
	for i := 1; i < 12; i++ {
		bomb += fmt.Sprintf("a%d: &a%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*a%d, ", i-1), 9), ", "))
	}
	for name, text := range map[string]string{
		"merge": "services: &s\n  web:\n    image: nginx\n    <<: *s\n",
		"value": "services:\n  web: &w\n    image: nginx\n    environment: *w\n",
		"list":  "services:\n  web:\n    image: nginx\n    ports: &p\n      - *p\n",
		"dup":   "a: &a\n  b: *a\na: *a\nservices: {}\n",
		"bomb":  bomb + "services:\n  web: {image: x}\n",
	} {
		t.Run(name, func(t *testing.T) {
			p := Lint(text)
			if len(p) == 0 || p[0].Str("sev") != "error" {
				t.Fatal(p)
			}
			if _, ok := SetServiceImage(text, "web", "x:2"); ok {
				t.Fatal("edited")
			}
			_ = LocateComposeError(text, "services.web.ports.0 bad")
			if _, err := MergeUIIntoYAML(text, map[string]any{}); err == nil {
				t.Fatal("merged")
			}
			if ok, _ := ValidateCompose(text, t.TempDir()); ok {
				t.Fatal("valid")
			}
			nameAfter(text, "web", "web")
		})
	}
	ok := "x-e: &e\n  A: 1\nservices:\n  a:\n    image: x\n    environment: *e\n  b:\n    image: x\n    environment:\n      <<: *e\n"
	for _, p := range Lint(ok) {
		if p.Str("sev") == "error" {
			t.Fatal(p)
		}
	}
}
