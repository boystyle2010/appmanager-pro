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

func TestLoadsKeepsOrderAndNumbers(t *testing.T) {
	src := `[{"id": "ab", "created": 1766112000.1234567, "expires": 0, "b": [1, 2.50, {"z": null, "a": true}]}]`
	v, err := Loads([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := Dumps(v, PyDefault)
	if out != src {
		t.Fatalf("round trip\n got %s\nwant %s", out, src)
	}
	o := v.([]any)[0].(Ordered)
	if o.Float("created") != 1766112000.1234567 || o.Str("id") != "ab" {
		t.Fatal("getters")
	}
	if b, _ := json.Marshal(PyFloat(0)); string(b) != "0.0" {
		t.Fatalf("PyFloat %s", b)
	}
	if _, err := Loads([]byte(`{} x`)); err == nil {
		t.Fatal("extra data accepted")
	}
}
