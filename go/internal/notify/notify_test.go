package notify

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

func newTestNotifier(t *testing.T) *Notifier {
	t.Helper()
	d, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	n := New(d, nil, nil, nil, t.TempDir(), t.TempDir())
	n.RandHex = func(k int) string { return strings.Repeat("ab", k) }
	n.RandBytes = func(k int) []byte { return []byte(strings.Repeat("N", k)) }
	n.Now = func() time.Time { return time.Unix(1766130000, 500_000_000) }
	return n
}

func o(kv ...any) jsonx.Ordered {
	out := jsonx.Ordered{}
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, jsonx.KV{Key: kv[i].(string), Val: kv[i+1]})
	}
	return out
}

// Python: dựng đúng httpx.Request mà _send sẽ gửi (net.client giả), rồi trả method / url / header / thân.
const pyBuild = `
import asyncio, base64, secrets, time, httpx
from app.core import notify, net, webpush
from app.core import i18n as _i18n
_i18n.codes = lambda: ["en", "vi"]
inp = json.load(sys.stdin)
secrets.token_hex = lambda k=32: "ab" * k
secrets.token_bytes = lambda k=32: b"N" * k
time.time = lambda: 1766130000.5
rec = []
class R:
    status_code = 200
    text = ""
class C:
    def __init__(s, *a, **k): pass
    async def __aenter__(s): return s
    async def __aexit__(s, *a): return False
    def _r(s, m, url, kw):
        q = httpx.Request(m, url, **kw)
        rec.append({"method": m, "url": str(q.url), "headers": {k.lower(): v for k, v in q.headers.items() if k.lower() not in ("host", "content-length")},
                    "body": base64.b64encode(q.content).decode()})
        return R()
    async def post(s, url, **kw): return s._r("POST", url, kw)
    async def put(s, url, **kw): return s._r("PUT", url, kw)
net.client = C
async def fake_push(title, body, urgent=False, tag="", url="/", badge=None, only=None):
    rec.append({"special": "webpush", "title": title, "body": body, "urgent": urgent, "tag": tag, "url": url, "badge": badge})
    return True, "ok"
webpush.send_all = fake_push
def fake_mail(cfg, title, body):
    rec.append({"special": "email", "title": title, "body": body})
    return True, "SMTP OK"
notify._send_email = fake_mail
out = []
for c in inp:
    notify.get_setting = lambda k, d=None, _l=c["lang"]: _l if k == "notify_lang" else d
    rec.clear()
    asyncio.run(notify._send(c["ch"], c["title"], c["body"], c["event"], c["data"]))
    out.append(rec[0] if rec else None)
print(json.dumps(out))
`

func TestBuildMatchesPython(t *testing.T) {
	n := newTestNotifier(t)
	long := strings.Repeat("Dài ✓ ", 900)
	chans := []jsonx.Ordered{
		o("id", "t1", "type", "telegram", "config", o("bot_token", "123:ABC", "chat_id", "-100")),
		o("id", "d1", "type", "discord", "config", o("webhook_url", "https://discord.test/api/webhooks/1/x")),
		o("id", "n1", "type", "ntfy", "config", o("topic", "amp", "token", "tk")),
		o("id", "n2", "type", "ntfy", "config", o("topic", "amp", "server", "http://ntfy.local:8080/")),
		o("id", "g1", "type", "gotify", "config", o("server", "http://gotify.local/", "app_token", "A b+c/é")),
		o("id", "s1", "type", "slack", "config", o("webhook_url", "https://hooks.slack.test/x")),
		o("id", "m1", "type", "mattermost", "config", o("webhook_url", "https://mm.test/hooks/x")),
		o("id", "gc", "type", "googlechat", "config", o("webhook_url", "https://chat.googleapis.test/v1/spaces/x?key=1&token=2")),
		o("id", "tm", "type", "teams", "config", o("webhook_url", "https://teams.test/wf")),
		o("id", "mx", "type", "matrix", "config", o("server", "https://matrix.test/", "access_token", "syt", "room_id", "!abc:matrix.org")),
		o("id", "sg", "type", "signal", "config", o("server", "http://signal:8080", "number", "+84123", "recipients", "+1; +2\n+3, ")),
		o("id", "bk", "type", "bark", "config", o("device_key", "dk")),
		o("id", "bke", "type", "bark", "config", o("device_key", "dk", "server", "https://bark.local/", "encrypt", "1",
			"enc_key", "1234567890123456", "enc_iv", "abcdefghijklmnop")),
		o("id", "po", "type", "pushover", "config", o("app_token", "a t", "user_key", "u&k")),
		o("id", "pb", "type", "pushbullet", "config", o("access_token", "pbt")),
		o("id", "ap", "type", "apprise", "config", o("server", "http://apprise:8000/", "key", "k1")),
		o("id", "ap2", "type", "apprise", "config", o("server", "http://apprise:8000", "urls", "tgram://x mailto://y")),
		o("id", "wh", "type", "webhook", "config", o("url", "http://hook.local/x")),
		o("id", "whs", "type", "webhook", "config", o("url", "http://hook.local/x", "secret", "s3cr3t")),
		o("id", "whe", "type", "webhook", "config", o("url", "http://hook.local/x", "secret", "s", "encrypt", "1", "enc_key", "0123456789abcdefXYZ")),
		o("id", "wp", "type", "webpush", "config", o()),
		o("id", "em", "type", "email", "config", o("host", "smtp", "sender", "a@b", "to", "c@d")),
	}
	type ev struct {
		event, title, body string
		data               jsonx.Ordered
	}
	app1 := []any{o("name", "nginx", "title", "Nginx", "from", "v1.26.0", "to", "v1.27.0")}
	apps5, apps4 := []any{}, []any{}
	for i := 0; i < 5; i++ {
		if i < 4 {
			apps4 = append(apps4, o("name", fmt.Sprintf("a%d", i), "title", "", "from", "1", "to", "2"))
		}
		apps5 = append(apps5, o("name", fmt.Sprintf("a%d", i), "title", fmt.Sprintf("App %d", i), "from", nil, "to", "2"))
	}
	events := []ev{
		{"test", "🔔 Test notification", "AppManager Pro can reach this channel.", o()},
		{"update_available", "🆕 Updates available (1)", "• Nginx: v1.26.0 → v1.27.0", o("apps", app1, "pending", int64(3))},
		{"update_available", "🆕 Updates available (5)", "• a\n• b", o("apps", apps5, "pending", int64(5))},
		{"update_available", "🆕 Updates available (4)", "• a", o("apps", apps4, "pending", int64(4))},
		{"update_success", "✅ Updated: Nginx", "1.0 → 2.0", o("app", "nginx", "title", "Nginx", "from", "1.0", "to", "v2.0", "mode", "manual", "status", "success")},
		{"update_success", "✅ Updated: Beta", "latest", o("app", "b", "title", "", "from", "", "to", "beta", "mode", "auto", "status", "success")},
		{"update_failed", "❌ Update failed: X", "1 → 2\nboom <b>&'\"", o("app", "x", "title", "X", "from", "v1", "to", "2", "mode", "manual",
			"status", "rolled_back", "message", "boom")},
		{"update_failed", "❌ Update failed: Y", "", o("app", "y", "status", "failed", "message", "  line one\nline two "+long)},
		{"security", "🔒 Security", "IP 1.2.3.4 was locked <script>", o("ip", "1.2.3.4", "username", "", "kind", "ip_locked")},
		{"vuln_found", "🛡️ New vulnerabilities", "Nginx: 2 critical\nmore: x", o("vulns", []any{o("title", "Nginx")})},
		{"digest", "🕘 While notifications were quiet", long, o("count", int64(2))},
		{"disk_low", "💾 Disk almost full: /DATA", "91.3% used • 1.0 GB free", o("path", "/DATA", "used_pct", jsonx.PyFloat(91.3))},
	}
	type tc struct {
		Lang  string        `json:"lang"`
		Ch    jsonx.Ordered `json:"ch"`
		Title string        `json:"title"`
		Body  string        `json:"body"`
		Event string        `json:"event"`
		Data  jsonx.Ordered `json:"data"`
	}
	var cases []tc
	for i, c := range chans {
		for j, e := range events {
			lang := "en"
			if (i+j)%3 == 0 {
				lang = "vi"
			}
			ch := append(jsonx.Ordered{}, c...)
			if (i+j)%4 == 1 {
				ch = append(ch, jsonx.KV{Key: "private", Val: true})
			}
			cases = append(cases, tc{lang, ch, e.title, e.body, e.event, e.data})
		}
	}
	var py []map[string]any
	pyref.Run(t, pyBuild, cases, &py)
	if len(py) != len(cases) {
		t.Fatalf("python returned %d, want %d", len(py), len(cases))
	}
	for i, c := range cases {
		_ = n.DB.SetSetting("notify_lang", c.Lang)
		req, sp := n.Build(c.Ch, c.Title, c.Body, c.Event, c.Data, 1766130000, 1766130000500)
		want := py[i]
		where := fmt.Sprintf("#%d %s/%s/%s", i, c.Ch.Str("type"), c.Event, c.Lang)
		if sp != nil {
			if want["special"] != sp.kind || want["title"] != sp.title || want["body"] != sp.body {
				t.Errorf("%s special: go %q %q, py %v", where, sp.title, sp.body, want)
				continue
			}
			if sp.kind == "webpush" && (want["urgent"] != sp.urgent || want["tag"] != sp.tag || want["url"] != sp.url ||
				fmt.Sprint(want["badge"]) != fmt.Sprint(normBadge(sp.badge))) {
				t.Errorf("%s webpush: go %+v, py %v", where, sp, want)
			}
			continue
		}
		if want["method"] != req.Method || want["url"] != req.URL {
			t.Errorf("%s url: go %s %s, py %v %v", where, req.Method, req.URL, want["method"], want["url"])
		}
		gb := base64.StdEncoding.EncodeToString(req.Body)
		if want["body"] != gb {
			pb, _ := base64.StdEncoding.DecodeString(want["body"].(string))
			t.Errorf("%s body:\ngo %s\npy %s", where, req.Body, pb)
		}
		ph, _ := want["headers"].(map[string]any)
		gh := map[string]string{}
		for _, p := range req.Header {
			gh[strings.ToLower(p[0])] = p[1]
		}
		for k, v := range ph {
			if k == "accept" || k == "accept-encoding" || k == "connection" || k == "user-agent" {
				continue
			}
			if gh[k] != v {
				t.Errorf("%s header %s: go %q, py %q", where, k, gh[k], v)
			}
		}
		for k := range gh {
			if _, ok := ph[k]; !ok {
				t.Errorf("%s header %s only in go", where, k)
			}
		}
	}
}

func normBadge(v any) any {
	if v == nil {
		return nil
	}
	return v
}

func TestPyFormatAndNativeFallbacks(t *testing.T) {
	if s, ok := pyFormat("a {v} {{x}}", map[string]string{"v": "1"}); !ok || s != "a 1 {x}" {
		t.Fatal(s, ok)
	}
	for _, bad := range []string{"{w}", "a } b", "{"} {
		if _, ok := pyFormat(bad, map[string]string{"v": "1"}); ok {
			t.Errorf("%q should fail", bad)
		}
	}
	if plain("🆕 ✅  ") != "AppManager Pro" || plain("✅ (beta) x") != "(beta) x" || plain("💾 Ổ đĩa") != "Ổ đĩa" {
		t.Fatal(plain("✅ (beta) x"))
	}
}
