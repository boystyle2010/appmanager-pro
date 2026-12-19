package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

// Kịch bản nhiều bước chạy trên notify.py thật và trên Notifier, so chuỗi JSON kết quả từng bước:
// lời gọi notify() của các nguồn sự kiện, tin xếp hàng gửi, giờ im lặng, setting notify_* sau mỗi bước.
const pyScenario = `
import datetime as _dt, shutil, time, collections
from pathlib import Path
from app.core import notify, i18n, docker_client, database
import app.core.vulnscan as vulnscan
i18n.codes = lambda: ["en", "vi"]
steps = json.load(sys.stdin)
store = {}
notify.get_setting = lambda k, d=None: store.get(k, d)
notify.set_setting = lambda k, v: store.__setitem__(k, v)
clock = {"ts": 0.0, "local": None}
class FakeDT(_dt.datetime):
    @classmethod
    def now(cls, tz=None):
        return clock["local"]
notify.datetime = FakeDT
time.time = lambda: clock["ts"]
calls, queued, after = [], [], []
real_notify = notify.notify
def rec_notify(event, title, body="", data=None):
    calls.append([event, title, body, data])
    return 0
notify._ensure_worker = lambda: None
class Q:
    def put(self, item):
        ch, title, body, event, data = item
        queued.append([ch["id"], title, body, event, data])
notify._q = Q()
vulnscan.after_update = lambda c: after.append(c)
Usage = collections.namedtuple("Usage", "total used free")
disk = {}
def fake_usage(p):
    if p not in disk:
        raise OSError("no such dir")
    return Usage(*disk[p])
shutil.disk_usage = fake_usage
database.DATA_DIR = Path("/data")
docker_client.APPDATA_DIR = Path("/appdata")
class Cont:
    def __init__(self, d):
        self.name, self.attrs = d["name"], d["attrs"]
conts = []
class DC:
    class containers:
        @staticmethod
        def list(all=False):
            return [Cont(c) for c in conts]
docker_client.get_docker_client = lambda: DC
out = []
for s in steps:
    calls.clear(); queued.clear(); after.clear()
    op = s["op"]
    res = None
    clock["ts"] = s.get("ts", clock["ts"])
    if s.get("local"):
        clock["local"] = _dt.datetime.fromisoformat(s["local"])
    notify.notify = rec_notify
    if op == "set":
        store[s["key"]] = s["value"]
    elif op == "history":
        notify.on_history(*s["args"])
    elif op == "updates":
        try:  # check_all_updates() bắt lỗi của on_updates_found
            notify.on_updates_found(s["apps"])
        except Exception:
            pass
    elif op == "notify":
        notify.notify = real_notify
        res = notify.notify(s["event"], s["title"], s["body"], s["data"])
    elif op == "flush":
        notify.notify = real_notify
        res = notify.flush_deferred()
    elif op == "quiet":
        res = notify.in_quiet_hours()
    elif op == "health":
        conts[:] = s["containers"]
        res = notify.check_app_health()
    elif op == "disk":
        disk.clear(); disk.update({k: tuple(v) for k, v in s["usage"].items()})
        res = notify.check_disk()
    out.append({"res": res, "calls": calls[:], "queued": queued[:], "after": after[:],
                "settings": {k: v for k, v in sorted(store.items()) if k.startswith("notify_")}})
print(json.dumps(out))
`

type step = map[string]any

func runGoScenario(t *testing.T, steps []step) string {
	n := newTestNotifier(t)
	n.AppDataDir, n.DataDir = "/appdata", "/data"
	var calls, queued []any
	var after []any
	n.notifyHook = func(event, title, body string, data jsonx.Ordered) {
		calls = append(calls, []any{event, title, body, nilIfEmpty(data)})
	}
	n.enqueueHook = func(j job) {
		id, _ := j.ch.Get("id")
		queued = append(queued, []any{id, j.title, j.body, j.event, j.data})
	}
	n.AfterUpdate = func(c string) { after = append(after, c) }
	var conts []docker.Obj
	n.ListContainers = func(context.Context) ([]docker.Obj, error) { return conts, nil }
	disk := map[string][3]uint64{}
	oldUsage := DiskUsage
	DiskUsage = func(p string) (uint64, uint64, uint64, error) {
		u, ok := disk[p]
		if !ok {
			return 0, 0, 0, errors.New("no such dir")
		}
		return u[0], u[1], u[2], nil
	}
	t.Cleanup(func() { DiskUsage = oldUsage })
	var ts float64
	var local time.Time
	n.Now = func() time.Time {
		sec := int64(ts)
		return time.Unix(sec, int64((ts-float64(sec))*1e9)).In(local.Location())
	}
	_ = local
	out := []any{}
	for _, s := range steps {
		calls, queued, after = nil, nil, nil
		if v, ok := s["ts"].(float64); ok {
			ts = v
		}
		if v, ok := s["local"].(string); ok {
			local, _ = time.ParseInLocation("2006-01-02T15:04:05", v, time.Local)
		}
		var res any
		hooked := n.notifyHook
		switch s["op"] {
		case "set":
			_ = n.DB.SetSetting(s["key"].(string), s["value"].(string))
		case "history":
			a := s["args"].([]any)
			str := func(i int) string { return a[i].(string) }
			n.OnHistory(str(0), str(1), str(2), str(3), str(4), str(5), str(6))
		case "updates":
			var list []jsonx.Ordered
			for _, x := range toOrdered(s["apps"]).([]any) {
				list = append(list, x.(jsonx.Ordered))
			}
			n.OnUpdatesFound(list)
		case "notify":
			n.notifyHook = nil
			res = int64(n.Notify(s["event"].(string), s["title"].(string), s["body"].(string), toOrdered(s["data"]).(jsonx.Ordered)))
		case "flush":
			n.notifyHook = nil
			res = int64(n.FlushDeferred())
		case "quiet":
			res = n.InQuietHours()
		case "health":
			conts = nil
			for _, c := range s["containers"].([]any) {
				m := c.(map[string]any)
				attrs := m["attrs"].(map[string]any)
				attrs["Name"] = "/" + m["name"].(string)
				conts = append(conts, attrs)
			}
			sent, err := n.CheckAppHealth(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			res = strsAny(sent)
		case "disk":
			disk = map[string][3]uint64{}
			for k, v := range s["usage"].(map[string]any) {
				a := v.([]any)
				disk[k] = [3]uint64{uint64(a[0].(float64)), uint64(a[1].(float64)), uint64(a[2].(float64))}
			}
			res = strsAny(n.CheckDisk())
		}
		n.notifyHook = hooked
		settings := jsonx.Ordered{}
		rows, _ := n.DB.QueryRows("SELECT key, value FROM settings WHERE key LIKE 'notify\\_%' ESCAPE '\\' ORDER BY key")
		for _, r := range rows {
			settings = append(settings, jsonx.KV{Key: r.Str("key"), Val: r.Str("value")})
		}
		out = append(out, jsonx.Ordered{{Key: "res", Val: res}, {Key: "calls", Val: orEmpty(calls)}, {Key: "queued", Val: orEmpty(queued)},
			{Key: "after", Val: orEmpty(after)}, {Key: "settings", Val: settings}})
	}
	s, err := jsonx.Dumps(out, jsonx.PyDefault)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func nilIfEmpty(o jsonx.Ordered) any {
	if o == nil {
		return nil
	}
	return o
}

func orEmpty(a []any) []any {
	if a == nil {
		return []any{}
	}
	return a
}

// toOrdered: map / []any đọc bằng encoding/json → Ordered (khoá đã sắp như json.Marshal của map) + số float → int nếu nguyên.
func toOrdered(v any) any {
	b, _ := json.Marshal(v)
	x, _ := jsonx.Loads(b)
	return x
}

func scenarioSteps() []step {
	loc := func(s string) (float64, string) {
		tm, _ := time.ParseInLocation("2006-01-02T15:04:05", s, time.Local)
		return float64(tm.Unix()) + 0.25, s
	}
	at := func(s string, st step) step {
		ts, l := loc(s)
		st["ts"], st["local"] = ts, l
		return st
	}
	ch := func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	allEv := strsAny(Events)
	channels, _ := json.Marshal([]any{
		ch("id", "A", "type", "webhook", "name", "A", "enabled", true, "events", allEv, "config", ch("url", "https://h/a")),
		ch("id", "B", "type", "slack", "name", "B", "enabled", true, "events", []any{"update_success", "security"}, "config", ch("webhook_url", "https://h/b")),
		ch("id", "C", "type", "discord", "name", "C", "enabled", false, "events", allEv, "config", ch("webhook_url", "https://h/c")),
		ch("id", "D", "type", "telegram", "name", "D", "enabled", true, "private", true, "events", []any{"update_available", "disk_low"},
			"config", ch("bot_token", "x", "chat_id", "1")),
	})
	app := func(name string, kv ...any) map[string]any {
		m := ch(kv...)
		m["name"] = name
		return m
	}
	var many []any
	for i := 0; i < 35; i++ {
		many = append(many, app(fmt.Sprintf("m%02d", i), "has_update", 1, "remote_version", "2."+fmt.Sprint(i), "version", "1"))
	}
	running := func(rc int, extra ...any) map[string]any {
		st := ch("Status", "running", "Running", true, "Restarting", false, "ExitCode", 0)
		for i := 0; i+1 < len(extra); i += 2 {
			st[extra[i].(string)] = extra[i+1]
		}
		return ch("State", st, "RestartCount", rc, "Config", ch("Labels", ch()))
	}
	exited := func(code, rc int) map[string]any {
		return ch("State", ch("Status", "exited", "Running", false, "Restarting", false, "ExitCode", code), "RestartCount", rc,
			"Config", ch("Labels", ch()))
	}
	c := func(name string, attrs map[string]any) map[string]any { return ch("name", name, "attrs", attrs) }
	helper := running(9, "Restarting", true)
	helper["Config"] = ch("Labels", ch("appmanager-pro.helper", "1"))
	GB := int64(1 << 30)
	return []step{
		at("2026-12-19T10:00:00", step{"op": "set", "key": "notify_channels", "value": string(channels)}),
		{"op": "set", "key": "notify_known_events", "value": `["update_available", "update_success", "update_failed", "self_update", "app_unhealthy", "server_offline", "disk_low", "security", "vuln_found"]`},
		{"op": "history", "args": []any{"nginx", "Nginx", "1.26", "1.27", "manual", "success", ""}},
		{"op": "history", "args": []any{"appmanager-pro", "AppManager Pro", "0.33.0", "0.34.0", "auto", "success", ""}},
		{"op": "history", "args": []any{"nginx", "Nginx", "", "", "config", "success", ""}},
		{"op": "history", "args": []any{"nginx", "Nginx", "1.27", "1.27", "recovery", "failed", "boom\nline2"}},
		{"op": "history", "args": []any{"x", "AppManager Pro", "1", "2", "manual", "rolled_back", ""}},
		{"op": "history", "args": []any{"y", "Y", "", "2", "manual", "skipped", "z"}},
		{"op": "updates", "apps": []any{app("a", "has_update", 1, "title", "Á", "version", "1", "remote_version", "2", "remote_digest", "sha256:1"),
			app("b", "has_update", 1, "is_skipped", 1, "remote_version", "9"), app("c", "has_update", 0), app("d", "has_update", true, "title", "")}},
		{"op": "updates", "apps": []any{app("a", "has_update", 1, "title", "Á", "version", "1", "remote_version", "2", "remote_digest", "sha256:1"),
			app("d", "has_update", true)}},
		{"op": "updates", "apps": append([]any{app("a", "has_update", 1, "version", "1", "remote_version", "2", "remote_digest", "sha256:2")}, many...)},
		{"op": "set", "key": "notify_seen_updates", "value": "[1]"},
		{"op": "updates", "apps": []any{app("a", "has_update", 1)}},
		{"op": "notify", "event": "security", "title": "🔒 Security", "body": "x", "data": ch("k", 1)},
		{"op": "notify", "event": "update_available", "title": "t", "body": "b", "data": ch()},
		{"op": "notify", "event": "server_offline", "title": "t", "body": "b", "data": ch()},
		{"op": "set", "key": "notify_quiet_enabled", "value": "true"},
		at("2026-12-19T23:30:00", step{"op": "quiet"}),
		{"op": "notify", "event": "update_success", "title": "✅ Updated: N", "body": "1 → 2", "data": ch("app", "n")},
		{"op": "notify", "event": "security", "title": "🔒 Security", "body": "crit", "data": ch()},
		{"op": "notify", "event": "update_available", "title": "🆕 Updates available (1)", "body": "• a", "data": ch()},
		{"op": "notify", "event": "vuln_found", "title": "🛡️ New vulnerabilities", "body": "none subscribed?", "data": ch()},
		{"op": "flush"},
		at("2026-12-20T06:59:00", step{"op": "quiet"}),
		at("2026-12-20T07:00:00", step{"op": "quiet"}),
		{"op": "flush"},
		{"op": "flush"},
		{"op": "set", "key": "notify_quiet_start", "value": "08:00"},
		{"op": "set", "key": "notify_quiet_end", "value": "08:00"},
		at("2026-12-20T12:00:00", step{"op": "quiet"}),
		{"op": "set", "key": "notify_quiet_start", "value": "１２:００"},
		{"op": "set", "key": "notify_quiet_end", "value": "13:00"},
		{"op": "quiet"},
		{"op": "set", "key": "notify_quiet_enabled", "value": "false"},
		{"op": "health", "containers": []any{c("web", running(0)), c("crash", running(0)), c("hc", running(0)), c("exit", running(0)),
			c("ok137", running(0)), c("t143", running(0)), c("helper", helper), c("x-amp-old", running(0, "Restarting", true))}},
		{"op": "health", "containers": []any{c("web", running(0)), c("crash", running(2)), c("hc", running(0, "Health", ch("Status", "unhealthy"))),
			c("exit", exited(1, 0)), c("ok137", exited(137, 0)), c("t143", exited(143, 0)), c("helper", helper), c("new", exited(2, 0))}},
		{"op": "health", "containers": []any{c("web", running(0)), c("crash", exited(0, 2)), c("hc", running(0, "Health", ch("Status", "healthy"))),
			c("exit", exited(1, 0)), c("ok137", exited(137, 0))}},
		{"op": "health", "containers": []any{c("web", running(0)), c("crash", running(2)), c("exit", running(0)), c("ok137", running(0))}},
		{"op": "health", "containers": []any{c("web", running(0)), c("crash", running(3)), c("exit", running(1)), c("ok137", running(0))}},
		{"op": "health", "containers": []any{c("web", running(5)), c("crash", running(3, "Restarting", true)), c("exit", running(1))}},
		{"op": "health", "containers": []any{c("web", running(5)), c("crash", exited(0, 4)), c("exit", running(1))}},
		{"op": "health", "containers": []any{c("web", running(5)), c("crash", running(5)), c("exit", running(1))}},
		{"op": "health", "containers": []any{c("web", running(5)), c("crash", running(5)), c("exit", running(1))}},
		{"op": "set", "key": "notify_disk_pct", "value": "80"},
		at("2026-12-20T12:00:00", step{"op": "disk", "usage": map[string]any{"/appdata": []any{100 * GB, 913 * GB / 10, 87 * GB / 10}, "/data": []any{0, 0, 0}}}),
		{"op": "disk", "usage": map[string]any{"/appdata": []any{100 * GB, 95 * GB, 5 * GB}}},
		at("2026-12-21T12:00:01", step{"op": "disk", "usage": map[string]any{"/appdata": []any{100 * GB, 95 * GB, 5 * GB}, "/data": []any{1000, 800, 200}}}),
		{"op": "set", "key": "notify_lang", "value": "vi"},
		at("2026-12-22T13:00:00", step{"op": "disk", "usage": map[string]any{"/appdata": []any{100 * GB, 7999 * GB / 100, 20 * GB}, "/data": []any{3, 3, 0}}}),
		{"op": "history", "args": []any{"nginx", "Nginx", "1.26", "1.27", "manual", "failed", "x"}},
	}
}

func TestEventSourcesMatchPython(t *testing.T) {
	steps := scenarioSteps()
	var py json.RawMessage
	pyref.Run(t, pyScenario, steps, &py)
	b, _ := json.Marshal(steps)
	var norm []step // như dữ liệu đọc từ JSON (số = float64, giống client Docker)
	_ = json.Unmarshal(b, &norm)
	gs := runGoScenario(t, norm)
	var pa, ga []json.RawMessage
	if err := json.Unmarshal(py, &pa); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(gs), &ga); err != nil {
		t.Fatal(err, gs)
	}
	for i := range pa {
		p, g := compact(pa[i]), ""
		if i < len(ga) {
			g = compact(ga[i])
		}
		if p != g {
			t.Errorf("step %d %v:\npy %s\ngo %s", i, steps[i]["op"], p, g)
		}
	}
}

func compact(b []byte) string {
	var v any
	_ = json.Unmarshal(b, &v)
	out, _ := json.Marshal(v)
	return strings.TrimSpace(string(out))
}
