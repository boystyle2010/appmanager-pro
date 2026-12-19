package servers

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

const pyServers = `
import httpx
from app.core import servers as S
inp = json.load(sys.stdin)
out = {"url": [], "build": [], "err": [], "dur": [], "ver": [], "trim": []}
for u in inp["urls"]:
    try:
        out["url"].append(["ok", S.normalize_url(u)])
    except ValueError as e:
        out["url"].append(["err", str(e)])
for b in inp["builds"]:
    try:
        r = S.build(b)
        out["build"].append(["ok", r["name"], r["url"], r["token"]])
    except ValueError as e:
        out["build"].append(["err", str(e)])
s = {"name": "Máy B", "url": "http://b:1"}
for st, hdr, body in inp["errs"]:
    e = S.error_for(s, httpx.Response(st, headers=hdr, content=bytes.fromhex(body)))
    out["err"].append([e.status, e.message])
for d in inp["durs"]:
    out["dur"].append(S._fmt_duration(d))
for v in inp["vers"]:
    out["ver"].append(list(S._version_tuple(v)))
for a in inp["apps"]:
    out["trim"].append(json.dumps(S.trim_app(a, "http://b:1")))
print(json.dumps(out))
`

func TestServersMatchPython(t *testing.T) {
	urls := []string{"", "  ", "192.168.1.20:8098", "http://h", "https://H.example:443/", "HTTP://Host/x/", "ftp://h", "http://",
		"http://u@h", "http://u:p@h", "http://:p@h", "http://@h", "http://h?x=1", "http://h#f", "http://h/a/b//", "h/", "http://[::1]:8000",
		"http://[::1", "  http://h:1  ", "http:/h", "//h", "http://h:abc", "https://h/?", "a b", "http://h\t/x"}
	builds := []map[string]any{
		{"name": "", "url": "h", "token": "amp_1"}, {"name": "  a \t\n b  ", "url": "h", "token": " amp_xyz "},
		{"name": "x", "url": "h", "token": "abc"}, {"name": "x", "url": "", "token": "amp_1"},
		{"name": "nhà\u00a0\u3000máy", "url": "h", "token": "amp_1"},
		{"name": string(make([]byte, 41)), "url": "h", "token": "amp_1"},
		{"name": "ok", "url": "h", "token": "amp_" + string(make([]rune, 0)) + "0123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456"},
		{"name": "ok", "url": "h", "token": "amp_012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012345"},
	}
	errs := [][]any{
		{301, map[string]string{"location": "https://b/"}, ""}, {302, map[string]string{}, ""}, {307, map[string]string{"location": ""}, ""},
		{401, map[string]string{}, `{"detail":"x"}`}, {403, map[string]string{}, `{"detail":"Token scope"}`}, {403, map[string]string{}, ``},
		{403, map[string]string{}, `[1]`}, {404, map[string]string{}, `{"detail":"Not Found"}`}, {404, map[string]string{}, `oops`},
		{400, map[string]string{}, `{"detail":"bad"}`}, {409, map[string]string{}, `{"error":"busy"}`}, {429, map[string]string{}, `{}`},
		{422, map[string]string{}, `{"detail":[{"type":"missing","loc":["body","x"]}]}`}, {500, map[string]string{}, "Internal Server Error"},
		{500, map[string]string{}, ""}, {502, map[string]string{}, `{"detail":0,"error":"e"}`}, {503, map[string]string{}, "\xff\xfeabc"},
		{418, map[string]string{}, `{"detail":true}`}, {500, map[string]string{}, `{"detail":1.5}`}, {500, map[string]string{}, `"str"`},
	}
	durs := []float64{0, 30, 59.9, 60, 61, 3599, 3600, 3661, 90000, -5}
	vers := []string{"", "0.17.0", "v1.2.3", "1.2", "1.2.3-beta", "x1.2.3", "10.20.30.40", "0.16.9"}
	apps := []any{map[string]any{"name": "a", "icon": "/static/x.png", "extra": 1}, map[string]any{"icon": "https://i/x.png"},
		map[string]any{"icon": ""}, map[string]any{"title": "T", "status": "running", "has_update": true}}
	var py struct {
		URL   [][2]string `json:"url"`
		Build [][]string  `json:"build"`
		Err   [][2]any    `json:"err"`
		Dur   []string    `json:"dur"`
		Ver   [][3]int    `json:"ver"`
		Trim  []string    `json:"trim"`
	}
	hexErrs := make([][]any, len(errs))
	for i, c := range errs {
		hexErrs[i] = []any{c[0], c[1], hex.EncodeToString([]byte(c[2].(string)))}
	}
	pyref.Run(t, pyServers, map[string]any{"urls": urls, "builds": builds, "errs": hexErrs, "durs": durs, "vers": vers, "apps": apps}, &py)
	for i, u := range urls {
		got, e := NormalizeURL(u)
		g := [2]string{"ok", got}
		if e != nil {
			g = [2]string{"err", e.Msg}
		}
		if g != py.URL[i] {
			t.Errorf("normalize %q: go %v py %v", u, g, py.URL[i])
		}
	}
	s := &Service{}
	s.Now = time.Now
	for i, b := range builds {
		rec, e := s.Build(Input{Name: b["name"].(string), URL: b["url"].(string), Token: b["token"].(string), Verify: true}, nil)
		g := []string{"ok", rec.Name, rec.URL, rec.Token}
		if e != nil {
			g = []string{"err", e.Msg}
		}
		if js(g) != js(py.Build[i]) {
			t.Errorf("build %v: go %v py %v", b, g, py.Build[i])
		}
	}
	sv := Server{Name: "Máy B", URL: "http://b:1"}
	for i, c := range errs {
		h := http.Header{}
		for k, v := range c[1].(map[string]string) {
			h.Set(k, v)
		}
		e := ErrorFor(sv, c[0].(int), h, []byte(c[2].(string)))
		if js([2]any{e.Status, e.Msg}) != js(py.Err[i]) {
			t.Errorf("error_for %v: go %d %q py %v", c, e.Status, e.Msg, py.Err[i])
		}
	}
	for i, d := range durs {
		if g := FmtDuration(d); g != py.Dur[i] {
			t.Errorf("dur %v: go %q py %q", d, g, py.Dur[i])
		}
	}
	for i, v := range vers {
		if g := versionTuple(v); g != py.Ver[i] {
			t.Errorf("ver %q: go %v py %v", v, g, py.Ver[i])
		}
	}
	for i, a := range apps {
		raw, _ := json.Marshal(a)
		v, _ := jsonx.Loads(raw)
		g, _ := jsonx.Dumps(TrimApp(v.(jsonx.Ordered), "http://b:1"), jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
		if g != py.Trim[i] {
			t.Errorf("trim %v:\n go %s\n py %s", a, g, py.Trim[i])
		}
	}
}

func js(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
