package yamlx

import (
	"errors"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestCheck(t *testing.T) {
	deep := strings.Repeat("[", 101) + strings.Repeat("]", 101)
	for name, c := range map[string]struct {
		text, msg string
		line      int
	}{
		"self":       {"a: &a\n  b: *a\n", "contains itself", 2},
		"rebound":    {"x: &a\n  y: &a 1\n  z: *a\n", "", 0},
		"reuse":      {"x: &a {b: 1}\ny: *a\nz: *a\n", "", 0},
		"depth 101":  {"\n" + deep, "too many nested levels", 2},
		"depth 100":  {deep[1:201], "", 0},
		"depth 5000": {"\n\n" + strings.Repeat("[", 5000) + strings.Repeat("]", 5000), "too many nested levels", 3},
	} {
		var doc yaml.Node
		err := Unmarshal([]byte(c.text), &doc)
		var e *Error
		if c.msg == "" && err != nil || c.msg != "" && (!errors.As(err, &e) || !strings.Contains(e.Msg, c.msg) || e.Line != c.line) {
			t.Error(name, err)
		}
	}
	var m map[string]any
	if err := UnmarshalMap([]byte("a: &a {b: 1}\nc: *a\n"), &m); err != nil || m["c"].(map[string]any)["b"] != 1 {
		t.Fatal(err, m)
	}
}
