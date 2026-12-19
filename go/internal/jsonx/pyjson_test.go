package jsonx

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDumps(t *testing.T) {
	cases := []struct {
		v    any
		opt  Options
		want string
	}{
		{map[string]any{"b": 1, "a": []any{true, nil, 1.5, "x"}}, PyDefault, `{"a": [true, null, 1.5, "x"], "b": 1}`},
		{"Tiếng Việt 😀 \"q\" \\ \n\x01", PyDefault, `"Ti\u1ebfng Vi\u1ec7t \ud83d\ude00 \"q\" \\ \n\u0001"`},
		{"Tiếng", Options{ItemSep: ",", KeySep: ":"}, `"Tiếng"`},
		{Ordered{{"z", 1}, {"a", 2}}, Options{ItemSep: ",", KeySep: ":"}, `{"z":1,"a":2}`},
		{Ordered{{"z", 1}, {"a", 2}}, Options{SortKeys: true, ItemSep: ", ", KeySep: ": "}, `{"a": 2, "z": 1}`},
		{[]any{1e16, 1e-5, 0.1, 100.0, -2.5e20, 123456789.125}, PyDefault, `[1e+16, 1e-05, 0.1, 100.0, -2.5e+20, 123456789.125]`},
	}
	for _, c := range cases {
		got, err := Dumps(c.v, c.opt)
		if err != nil || got != c.want {
			t.Errorf("Dumps(%v) = %s (%v), want %s", c.v, got, err, c.want)
		}
	}
	if HTMLSafe(`"<a href='x'>&"`) != `"\u003ca href=\u0027x\u0027\u003e\u0026"` {
		t.Error("HTMLSafe")
	}
}

func TestOrderedMarshalJSON(t *testing.T) {
	var buf strings.Builder
	enc := json.NewEncoder(&buf) // như writeJSON của httpapi
	enc.SetEscapeHTML(false)
	err := enc.Encode(Ordered{{Key: "z", Val: "z"}, {Key: "a<", Val: []any{1, "é&"}}, {Key: "n", Val: Ordered{{Key: "y", Val: nil}}}})
	b := strings.TrimSpace(buf.String())
	if err != nil || b != `{"z":"z","a<":[1,"é&"],"n":{"y":null}}` {
		t.Fatalf("%s %v", b, err)
	}
}
