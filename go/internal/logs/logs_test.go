package logs

import (
	"math/rand"
	"reflect"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

// So xử lý chữ với app/core/logs.py + str của Python thật: giải mã UTF-8 "replace", splitlines, lower, mức log,
// parse_query, strip_ansi, _Filter (khối Traceback). Có cả dữ liệu ngẫu nhiên (hạt giống cố định).
func TestTextMatchesPython(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	var blobs [][]byte
	pieces := [][]byte{{0xff}, {0xfe}, {0xe2, 0x82}, {0xe2, 0x82, 0xac}, {0xed, 0xa0, 0x80}, {0xf0, 0x9f}, {0xf0, 0x9f, 0x98, 0x80},
		{0xc0, 0xaf}, {0xf4, 0x90, 0x80, 0x80}, {0xe0, 0x80, 0x80}, {0xc2}, {0x80}, []byte("a"), []byte("\r\n"), []byte("\x1c"),
		[]byte("\u2028"), []byte("\x85"), []byte("\xc2\x85"), []byte(" "), []byte("é")}
	for i := 0; i < 300; i++ {
		var b []byte
		for j := rng.Intn(8); j >= 0; j-- {
			b = append(b, pieces[rng.Intn(len(pieces))]...)
		}
		blobs = append(blobs, b)
	}
	lines := []string{"ERROR x", "error", "éerror", "xerror", "_error", "error_", "err:", "[e] y", "[E]", "level=error", "Level=FATAL",
		"failed", "failure", "fail", "FAILURE!", "ſegfault", "\u212a", "İerror", "ıerror", "ERRORı", "faİled now", "crıt x", "exceptıon", "ſegfault x", "deprecated\u212a", "\u212aerror", "warning", "WARN", "[w]", "deprecated",
		"level=warn x", "levelx=warn", "Exception: boom", "traceback", "panic:", "Critical", "crit", "alert", "emerg", "1error", "٣error",
		"error\u0301", "a\u0301error", "ok", "", "  indented", "\tTab", "2026-12-19T04:15:43.132451568Z ERROR x", "2026-12-19T04:15:43Z  File",
		"\x1b[31mERROR\x1b[0m", "\x1b]0;t\x07warn", "\x1b[?25lfoo", "\x1bMerr", "ΟΔΟΣ", "ΣΑΣ.", "Σ", "aΣ", "aΣ'b", "İstanbul", "Straße", "ǅ"}
	queries := []string{"", "  ", "foo -bar", "-", "- x", "-x y", "A\u00a0B", "a\x1cb", "  lead  ", "ΟΔΟΣ", "İ", "x\u3000y",
		string(make([]byte, 0)) + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa -zzzzzzz"}
	type in struct {
		Blobs   [][]byte `json:"blobs"`
		Lines   []string `json:"lines"`
		Queries []string `json:"queries"`
	}
	var want struct {
		Decode  []string      `json:"decode"`
		Split   [][]string    `json:"split"`
		Lower   []string      `json:"lower"`
		Level   []string      `json:"level"`
		Strip   []string      `json:"strip"`
		Query   [][2][]string `json:"query"`
		Filters [][]bool      `json:"filters"`
	}
	pyref.Run(t, `import base64
from app.core import logs as L
d = json.load(sys.stdin)
blobs = [base64.b64decode(b) for b in d["blobs"]]
dec = [b.decode("utf-8", errors="replace") for b in blobs]
filters = []
for lv in ("", "warn", "error"):
    for q in ("", "err", "-x foo", "ΟΔΟΣ"):
        f = L._Filter(q, lv)
        filters.append([f.match(x) for x in d["lines"]])
print(json.dumps({"decode": dec, "split": [s.splitlines() for s in dec + d["lines"]],
  "lower": [s.lower() for s in d["lines"] + d["queries"]], "level": [L.level_of(s) for s in d["lines"]],
  "strip": [L.strip_ansi(s) for s in d["lines"]], "query": [list(L.parse_query(q)) for q in d["queries"]], "filters": filters}))`,
		in{blobs, lines, queries}, &want)

	var dec []string
	for _, b := range blobs {
		dec = append(dec, DecodeReplace(b))
	}
	for i := range dec {
		if dec[i] != want.Decode[i] {
			t.Errorf("decode %q: go %q py %q", blobs[i], dec[i], want.Decode[i])
		}
	}
	for i, s := range append(append([]string{}, want.Decode...), lines...) {
		got := Splitlines(s)
		if !(len(got) == 0 && len(want.Split[i]) == 0) && !reflect.DeepEqual(got, want.Split[i]) {
			t.Errorf("splitlines %q: go %q py %q", s, got, want.Split[i])
		}
	}
	for i, s := range append(append([]string{}, lines...), queries...) {
		if got := Lower(s); got != want.Lower[i] {
			t.Errorf("lower %q: go %q py %q", s, got, want.Lower[i])
		}
	}
	for i, s := range lines {
		if got := LevelOf(s); got != want.Level[i] {
			t.Errorf("level_of %q: go %q py %q", s, got, want.Level[i])
		}
		if got := StripANSI(s); got != want.Strip[i] {
			t.Errorf("strip_ansi %q: go %q py %q", s, got, want.Strip[i])
		}
	}
	for i, q := range queries {
		inc, exc := ParseQuery(q)
		if inc == nil {
			inc = []string{}
		}
		if exc == nil {
			exc = []string{}
		}
		w := want.Query[i]
		if w[0] == nil {
			w[0] = []string{}
		}
		if w[1] == nil {
			w[1] = []string{}
		}
		if !reflect.DeepEqual(inc, w[0]) || !reflect.DeepEqual(exc, w[1]) {
			t.Errorf("parse_query %q: go %q %q py %q", q, inc, exc, w)
		}
	}
	k := 0
	for _, lv := range []string{"", "warn", "error"} {
		for _, q := range []string{"", "err", "-x foo", "ΟΔΟΣ"} {
			f, _ := NewFilter(q, lv)
			for j, s := range lines {
				if got := f.Match(s); got != want.Filters[k][j] {
					t.Errorf("filter(%q,%q) %q: go %v py %v", q, lv, s, got, want.Filters[k][j])
				}
			}
			k++
		}
	}
}
