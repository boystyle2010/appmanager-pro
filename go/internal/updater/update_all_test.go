package updater

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

func dumpEv(t *testing.T, ev jsonx.Ordered) string {
	t.Helper()
	s, err := jsonx.Dumps(ev, jsonx.PyDefault)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSelectUpdateAllOrderAndFilter(t *testing.T) {
	apps := []AllApp{
		{Name: "self", Title: "Me", HasUpdate: true, CanUpdate: true, IsSelf: true},
		{Name: "skip-ex", Title: "X", HasUpdate: true, CanUpdate: true},
		{Name: "no", Title: "N", HasUpdate: false, CanUpdate: true},
		{Name: "web", Title: "Web", HasUpdate: true, CanUpdate: true},
		{Name: "ext", Title: "E", HasUpdate: true, CanUpdate: false},
		{Name: "db", Title: "DB", HasUpdate: true, CanUpdate: true},
	}
	got := SelectUpdateAll(apps, []string{"skip-ex"})
	var names []string
	for _, a := range got {
		names = append(names, a.Name)
	}
	want := "web,db,self"
	if strings.Join(names, ",") != want {
		t.Fatalf("order %s, want %s", strings.Join(names, ","), want)
	}
}

func TestUpdateAllEvents(t *testing.T) {
	ordered := []AllApp{
		{Name: "web", Title: "Web", Icon: "i", Version: "1", Remote: "2"},
		{Name: "bad", Title: "Bad", Icon: "", Version: "0.1", Remote: ""},
		{Name: "me", Title: "AppManager", Icon: "a", Version: "0.9", Remote: "1.0", IsSelf: true},
	}
	var evs []string
	RunUpdateAll(context.Background(), ordered, func(_ context.Context, name string, log func(string)) jsonx.Ordered {
		log("line " + name + "\n")
		switch name {
		case "web":
			return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "to_version", Val: "2"}}
		case "bad":
			return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: "boom"}}
		default:
			return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "self_update", Val: true}, {Key: "to_version", Val: "1.0"}}
		}
	}, func(ev jsonx.Ordered) { evs = append(evs, dumpEv(t, ev)) })

	want := []string{
		`{"type": "init", "apps": [{"name": "web", "title": "Web", "icon": "i", "from_version": "1", "to_version": "2", "is_self": false, "status": "pending"}, {"name": "bad", "title": "Bad", "icon": "", "from_version": "0.1", "to_version": "latest", "is_self": false, "status": "pending"}, {"name": "me", "title": "AppManager", "icon": "a", "from_version": "0.9", "to_version": "1.0", "is_self": true, "status": "pending"}]}`,
		`{"type": "app_start", "index": 0, "name": "web"}`,
		`{"type": "log", "text": "\n========== [1/3] Web ==========\n"}`,
		`{"type": "log", "text": "line web\n"}`,
		`{"type": "app_done", "index": 0, "name": "web", "ok": true, "to_version": "2", "error": ""}`,
		`{"type": "app_start", "index": 1, "name": "bad"}`,
		`{"type": "log", "text": "\n========== [2/3] Bad ==========\n"}`,
		`{"type": "log", "text": "line bad\n"}`,
		`{"type": "app_done", "index": 1, "name": "bad", "ok": false, "to_version": "", "error": "boom"}`,
		`{"type": "app_start", "index": 2, "name": "me"}`,
		`{"type": "log", "text": "\n========== [3/3] AppManager ==========\n"}`,
		`{"type": "log", "text": "line me\n"}`,
		`{"type": "app_done", "index": 2, "name": "me", "ok": true, "to_version": "1.0", "error": ""}`,
		`{"type": "complete", "succeeded": 2, "failed": 1, "self_update": true}`,
	}
	if len(evs) != len(want) {
		t.Fatalf("events %d, want %d\n%s", len(evs), len(want), strings.Join(evs, "\n"))
	}
	for i := range want {
		if evs[i] != want[i] {
			t.Errorf("event %d\n got %s\nwant %s", i, evs[i], want[i])
		}
	}
}

func TestUpdateAllEmpty(t *testing.T) {
	var evs []string
	RunUpdateAll(context.Background(), nil, func(context.Context, string, func(string)) jsonx.Ordered {
		t.Fatal("update called")
		return nil
	}, func(ev jsonx.Ordered) { evs = append(evs, dumpEv(t, ev)) })
	if len(evs) != 2 || evs[0] != `{"type": "init", "apps": []}` ||
		evs[1] != `{"type": "complete", "succeeded": 0, "failed": 0, "self_update": false}` {
		t.Fatalf("%v", evs)
	}
}

func TestNormalizeExcluded(t *testing.T) {
	got := NormalizeExcluded([]string{" b ", "a", "", "  ", "b", "a", strings.Repeat("x", 129), "  z"})
	s, _ := jsonx.Dumps(got, jsonx.PyDefault)
	if s != `["a", "b", "z"]` {
		t.Fatal(s)
	}
	many := make([]string, 600)
	for i := range many {
		many[i] = fmt.Sprintf("n%04d", i)
	}
	// uniqueness + cap: just check length cap and sorted
	out := NormalizeExcluded(append([]string{"  m  ", "m"}, many...))
	if len(out) != 500 {
		t.Fatalf("cap %d", len(out))
	}
	for i := 1; i < len(out); i++ {
		if out[i] < out[i-1] {
			t.Fatal("not sorted")
		}
	}
}

func TestJobEventFilter(t *testing.T) {
	// init / app_done không vào log job; app_start thành "\n==> name\n"; complete cập nhật summary.
	var log string
	summary := jsonx.Ordered{{Key: "ok", Val: true}}
	for _, ev := range []jsonx.Ordered{
		{{Key: "type", Val: "init"}, {Key: "apps", Val: []any{}}},
		{{Key: "type", Val: "app_start"}, {Key: "index", Val: 0}, {Key: "name", Val: "web"}},
		{{Key: "type", Val: "log"}, {Key: "text", Val: "hello\n"}},
		{{Key: "type", Val: "app_done"}, {Key: "ok", Val: false}},
		{{Key: "type", Val: "complete"}, {Key: "succeeded", Val: 1}, {Key: "failed", Val: 2}, {Key: "self_update", Val: false}},
	} {
		summary = ApplyJobEvent(ev, func(s string) { log += s }, summary)
	}
	if log != "\n==> web\nhello\n" {
		t.Fatalf("log %q", log)
	}
	s, _ := jsonx.Dumps(summary, jsonx.PyDefault)
	if s != `{"ok": false, "succeeded": 1, "failed": 2}` {
		t.Fatal(s)
	}
}
