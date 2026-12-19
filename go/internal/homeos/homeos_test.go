package homeos

import (
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

const now0 = 1800000000

// Python thật (homeos_link.py), setting giả, chạy lần lượt (nonce dùng chung → kiểm cả dùng lại vé).
const pyHomeOS = `
from app.core import homeos_link as h
inp = json.load(sys.stdin)
out = {"verify": [], "next": [h.safe_next(x) for x in inp["next"]]}
for cfg, tickets in inp["groups"]:
    h.get_setting = lambda k, d=None, c=cfg: c
    h._seen.clear()
    res = []
    for t in tickets:
        try:
            res.append({"ok": h.verify(t, now=inp["now"])})
        except h.LinkError as e:
            res.append({"err": str(e), "bad": e.bad_signature})
        except Exception as e:
            res.append({"exc": type(e).__name__})
    out["verify"].append(res)
print(json.dumps(out))
`

type kv = jsonx.KV

func ticket(sec string, kvs ...kv) string { return Sign(sec, jsonx.Ordered(kvs)) }

func TestHomeOSMatchesPython(t *testing.T) {
	const sec = "hos_secret-abc"
	on := `{"enabled": true, "account": "admin", "secret": "hos_secret-abc", "created": "x"}`
	n16 := strings.Repeat("n", 16)
	base := func(nonce string, extra ...kv) string {
		p := []kv{{Key: "iss", Val: "homeos"}, {Key: "user", Val: "bob"}, {Key: "iat", Val: now0}, {Key: "exp", Val: now0 + 60}, {Key: "nonce", Val: nonce}}
		for _, e := range extra {
			found := false
			for i := range p {
				if p[i].Key == e.Key {
					p[i].Val, found = e.Val, true
				}
			}
			if !found {
				p = append(p, e)
			}
		}
		return ticket(sec, p...)
	}
	valid := base(n16 + "a")
	parts := strings.Split(valid, ".")
	body := func(js string) string {
		b := "v1." + B64(js)
		return b + "." + B64string(mac(sec, B64(js)))
	}
	tickets := []string{
		valid, valid, // dùng lại vé
		base(n16+"b", kv{Key: "exp", Val: now0 + 121}),
		base(n16+"c", kv{Key: "exp", Val: now0 + 120}),
		base(n16+"d", kv{Key: "iat", Val: now0 + 31}, kv{Key: "exp", Val: now0 + 100}),
		base(n16+"e", kv{Key: "iat", Val: now0 + 29}, kv{Key: "exp", Val: now0 + 100}),
		base(n16+"f", kv{Key: "iat", Val: now0 - 100}, kv{Key: "exp", Val: now0 - 31}),
		base(n16+"g", kv{Key: "iat", Val: now0 - 100}, kv{Key: "exp", Val: now0 - 30}),
		base(strings.Repeat("x", 15)), base(strings.Repeat("y", 128)), base(strings.Repeat("z", 129)),
		base(n16+"h", kv{Key: "iss", Val: "other"}),
		ticket(sec, kv{Key: "iss", Val: "homeos"}, kv{Key: "exp", Val: now0 + 60}, kv{Key: "nonce", Val: n16 + "i"}),
		base(n16+"j", kv{Key: "iat", Val: "abc"}),
		base(n16+"k", kv{Key: "iat", Val: " 1800000000 "}),
		base(n16+"l", kv{Key: "iat", Val: 1800000000.9}),
		base(n16+"m", kv{Key: "iat", Val: true}),
		base(n16+"n", kv{Key: "iat", Val: nil}),
		base(n16+"o", kv{Key: "iat", Val: "1_800_000_000"}),
		base(n16+"p", kv{Key: "user", Val: strings.Repeat("u", 100)}),
		base(n16+"q", kv{Key: "user", Val: nil}),
		base(n16+"r", kv{Key: "user", Val: 42}),
		base(n16+"s", kv{Key: "user", Val: 0}),
		base(n16+"t", kv{Key: "user", Val: "Ánh Nguyệt"}),
		base("1234567890123456789"),
		base(n16+"u", kv{Key: "nonce", Val: 12345678901234567}),
		parts[0] + "." + parts[1] + "." + parts[2] + "A", // chữ ký sai
		parts[0] + "." + parts[1] + "x." + parts[2],
		"v2." + parts[1] + "." + parts[2],
		parts[0] + "." + parts[1],
		"", "v1..", "v1.é." + parts[2],
		valid + strings.Repeat("A", 2100),
		body(`not json`), body(`[1,2]`), body(`{"iss":"homeos"}`), body(`"homeos"`),
		body(`{"iss":"homeos","iat":1800000000,"exp":1800000060,"nonce":"` + n16 + `v","user":"a"}`),
	}
	cfgs := []string{on, "", "{}", "[1]", "garbage", `{"enabled": true, "account": "", "secret": "s"}`,
		`{"enabled": 1, "account": "admin", "secret": "hos_secret-abc"}`, `{"enabled": false, "account": "admin", "secret": "hos_secret-abc"}`}
	var groups [][2]any
	for i, c := range cfgs {
		ts := tickets
		if i > 0 {
			ts = tickets[:1]
		}
		groups = append(groups, [2]any{c, ts})
	}
	nexts := []string{"", "/", " /x ", "//evil", "/\\x", "http://x", "/api/x", "/api", "/a\tb", "/a\x7fb", "/" + strings.Repeat("a", 1023), "/" + strings.Repeat("a", 1024), "x", "/?embed=homeos&app=x", "\u00a0/x"}
	var py struct {
		Verify [][]map[string]any
		Next   []string
	}
	pyref.Run(t, pyHomeOS, map[string]any{"now": now0, "groups": groups, "next": nexts}, &py)
	for i, g := range groups {
		d, err := db.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.Close() })
		if err := d.Init(false); err != nil {
			t.Fatal(err)
		}
		if c := g[0].(string); c != "" {
			_ = d.SetSetting(Setting, c)
		}
		l := New(d)
		l.Now = func() time.Time { return time.Unix(now0, 0) }
		for j, tk := range g[1].([]string) {
			want := py.Verify[i][j]
			r, err := l.Verify(tk)
			switch {
			case want["exc"] != nil:
				t.Errorf("cfg %d ticket %d: python %v", i, j, want["exc"])
			case want["err"] != nil:
				e, ok := err.(*Error)
				if !ok || e.Msg != want["err"] || e.BadSignature != want["bad"] {
					t.Errorf("cfg %d ticket %d: go %v %+v python %v", i, j, r, err, want)
				}
			default:
				ok := want["ok"].(map[string]any)
				if err != nil || r.Account != ok["account"] || r.User != ok["user"] {
					t.Errorf("cfg %d ticket %d: go %+v %v python %v", i, j, r, err, ok)
				}
			}
		}
	}
	for i, n := range nexts {
		if got := SafeNext(n); got != py.Next[i] {
			t.Errorf("safe_next(%q): go %q python %q", n, got, py.Next[i])
		}
	}
}

func B64(s string) string       { return pyx.B64URL([]byte(s)) }
func B64string(b []byte) string { return pyx.B64URL(b) }
