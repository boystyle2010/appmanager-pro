package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

// Ảnh chụp lược đồ nhúng đọc được và mọi API trong mục "API cho tự động hoá" có trong lược đồ.
func TestEmbeddedAPIDocs(t *testing.T) {
	loadAPIDocs()
	if len(apiDocsPaths) < 100 || len(apiGuide) == 0 {
		t.Fatalf("paths=%d guide=%d", len(apiDocsPaths), len(apiGuide))
	}
	for _, g := range apiGuide {
		ops, ok := getOrdered(apiDocsPaths, g[1])
		if _, has := ops.Get(strings.ToLower(g[0])); !ok || !has {
			t.Errorf("guide entry %s %s not in openapi.json", g[0], g[1])
		}
	}
	if !strings.Contains(openapiRaw, `"version":"__AMP_VERSION__"`) {
		t.Fatal("version placeholder missing")
	}
	e := apiDocEntry("http://h", "POST", "/api/tokens", "", "")
	if b, _ := json.Marshal(e["body"]); string(b) != `["name","scope","days","ips"]` || e["scope"] != "" {
		t.Fatalf("entry: %v", e)
	}
}

func TestLaxInt(t *testing.T) {
	for _, c := range []struct {
		in   any
		want int64
		typ  string
	}{
		{json.Number("7"), 7, ""}, {json.Number("2.0"), 2, ""}, {json.Number("1e3"), 1000, ""}, {json.Number("1.5"), 0, "int_from_float"},
		{json.Number("1e300"), 0, "int_parsing_size"}, {"12", 12, ""}, {" 1_000 ", 1000, ""}, {"x", 0, "int_parsing"},
		{true, 1, ""}, {false, 0, ""}, {nil, 0, "int_type"}, {[]any{}, 0, "int_type"},
	} {
		n, typ, _ := laxInt(c.in)
		if n != c.want || typ != c.typ {
			t.Errorf("laxInt(%#v) = %d %q, want %d %q", c.in, n, typ, c.want, c.typ)
		}
	}
}
