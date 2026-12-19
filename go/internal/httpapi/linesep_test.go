package httpapi

import "testing"

func TestUnescapeLineSep(t *testing.T) {
	for in, want := range map[string]string{
		`"a\u2028b\u2029"`: "\"a\u2028b\u2029\"",
		`"a\\u2028"`:       `"a\\u2028"`,
		`"a\\\u2028"`:      "\"a\\\\\u2028\"",
		`"\u2027\u202"`:    `"\u2027\u202"`,
		`"x"`:              `"x"`,
	} {
		if got := string(unescapeLineSep([]byte(in))); got != want {
			t.Errorf("%s → %q, muốn %q", in, got, want)
		}
	}
}
