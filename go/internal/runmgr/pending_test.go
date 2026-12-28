package runmgr

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

func recovered(t *testing.T, e *mem, dir string, startup bool) []string {
	t.Helper()
	lines, err := Recover(context.Background(), e, dir, nil, startup)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// FIX-43: container của người dùng chỉ trùng tên "-amp-old" không được đụng tới.
func TestRecoverLeavesForeignLeftover(t *testing.T) {
	dir := t.TempDir()
	setup := func() *mem {
		e := &mem{}
		e.put(runCtr("foo", "foo-id", false)) // người dùng đang dừng
		e.put(runCtr("foo-amp-old", "mine-id", false))
		return e
	}
	untouched := func(e *mem, lines []string) {
		t.Helper()
		if len(lines)+len(e.removed)+len(e.renamed)+len(e.started) != 0 {
			t.Fatal(lines, e.removed, e.renamed, e.started)
		}
	}
	e := setup()
	untouched(e, recovered(t, e, dir, true))
	// có dấu nhưng của container khác
	if err := SavePending(dir, Pending{Name: "foo", Leftover: "foo-amp-old", OldID: "gone-id", WasRunning: true}); err != nil {
		t.Fatal(err)
	}
	e = setup()
	untouched(e, recovered(t, e, dir, true))
	if LoadPending(dir, "foo") != nil {
		t.Fatal("stale marker not cleared")
	}
	// tắt tự trả lại: giữ nguyên cả hai
	_ = SavePending(dir, Pending{Name: "foo", Leftover: "foo-amp-old", OldID: "mine-id", WasRunning: true, Kept: true})
	e = setup()
	untouched(e, recovered(t, e, dir, true))
}

func TestRecoverStartsStoppedBeforeRename(t *testing.T) {
	dir := t.TempDir()
	_ = SavePending(dir, Pending{Name: "foo", Leftover: "foo-amp-old", OldID: "foo-id", WasRunning: true})
	e := &mem{}
	e.put(runCtr("foo", "foo-id", false))
	lines := recovered(t, e, dir, true)
	if len(lines) != 1 || len(e.started) != 1 || len(e.removed) != 0 || LoadPending(dir, "foo") != nil {
		t.Fatal(lines, e.started, e.removed)
	}
}

func TestRecreateRefusesForeignLeftover(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	off := false
	mk := func() *mem {
		e := &mem{images: map[string]docker.Obj{
			"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}},
			"ex/app:2":   {"Id": "sha256:new", "Config": map[string]any{}}}}
		e.put(runCtr("web", "cid-old", true))
		return e
	}
	req := func(e *mem) Request {
		return Request{Name: "web", ImageRef: "ex/app:2", Pull: &off, Engine: e, DataDir: dir,
			Wait: func(context.Context, string, int) (bool, string) {
				if p := LoadPending(dir, "web"); p == nil || p.OldID != "cid-old" {
					t.Error("no marker while the old container is renamed")
				}
				return true, "ok"
			}}
	}
	e := mk()
	e.put(runCtr("web-amp-old", "mine", false))
	res := Recreate(ctx, req(e), nil)
	if res.OK || !strings.Contains(res.Reason, "was not left by AppManager") || len(e.removed)+len(e.stopped) != 0 {
		t.Fatal(res, e.removed, e.stopped)
	}
	e = mk()
	if res = Recreate(ctx, req(e), nil); !res.OK || LoadPending(dir, "web") != nil {
		t.Fatal(res, LoadPending(dir, "web"))
	}
}

func withState(o docker.Obj, restarts float64, st map[string]any) docker.Obj {
	cur := o["State"].(map[string]any)
	for k, v := range st {
		cur[k] = v
	}
	o["RestartCount"] = restarts
	return o
}

func health(s string) map[string]any { return map[string]any{"Health": map[string]any{"Status": s}} }

// FIX-52, FIX-53: container cũ chỉ bị xoá khi bản mới chắc chắn chạy được, và không bao giờ khi nó được cố ý giữ.
func TestRecoverDecidesOnlyWhenCertain(t *testing.T) {
	ago := func(s int) map[string]any {
		return map[string]any{"StartedAt": time.Now().Add(-time.Duration(s) * time.Second).UTC().Format(time.RFC3339Nano)}
	}
	const both, newOnly, oldBack = "both", "new", "old"
	stopped := func(code float64) map[string]any { return map[string]any{"ExitCode": code} }
	for _, c := range []struct {
		name     string
		running  bool
		restarts float64
		st       map[string]any
		mark     Pending
		startup  bool
		want     string
		kept     bool
	}{
		{"starting at startup", true, 0, health("starting"), Pending{}, true, both, false},
		{"starting later", true, 0, health("starting"), Pending{}, false, both, false},
		{"healthy", true, 0, health("healthy"), Pending{}, false, newOnly, false},
		{"unhealthy", true, 0, health("unhealthy"), Pending{}, false, oldBack, false},
		{"just started", true, 0, ago(3), Pending{}, true, both, false},
		{"runs for a minute", true, 0, ago(60), Pending{}, true, newOnly, false},
		{"restarted twice", true, 2, map[string]any{"Restarting": true}, Pending{}, true, both, false},
		{"restart loop", true, 9, map[string]any{"Restarting": true}, Pending{}, true, oldBack, false},
		{"crashed", false, 0, stopped(1), Pending{}, false, oldBack, false},
		{"stopped by the user", false, 0, stopped(137), Pending{}, false, both, true},
		{"kept, new one healthy", true, 0, health("healthy"), Pending{Kept: true}, true, both, true},
		{"kept, new one broken", false, 0, stopped(1), Pending{Kept: true}, true, both, true},
		{"already confirmed", false, 0, stopped(1), Pending{Done: true}, true, newOnly, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, e := t.TempDir(), &mem{}
			e.put(withState(runCtr("foo", "new-id", c.running), c.restarts, c.st))
			e.put(runCtr("foo-amp-old", "old-id", false))
			c.mark.Name, c.mark.Leftover, c.mark.OldID, c.mark.WasRunning = "foo", "foo-amp-old", "old-id", true
			_ = SavePending(dir, c.mark)
			recovered(t, e, dir, c.startup)
			got := both
			if e.byName["old-id"] == nil {
				got = newOnly
			} else if e.byName["new-id"] == nil {
				got = oldBack
			}
			p := LoadPending(dir, "foo")
			if got != c.want || (p != nil) != (c.want == both) || p != nil && p.Kept != c.kept {
				t.Fatal(got, p)
			}
		})
	}
}

func TestRecoverOtherCases(t *testing.T) {
	dir := t.TempDir()
	put := func(e *mem, running bool) {
		e.put(runCtr("foo-amp-old", "mine12345678", false))
		_ = SavePending(dir, Pending{Name: "foo", Leftover: "foo-amp-old", OldID: "mine12345678", WasRunning: running})
	}
	e := &mem{} // đang dừng từ trước: phục hồi nhưng không chạy
	put(e, false)
	if recovered(t, e, dir, true); e.byName["foo"] == nil || len(e.started) != 0 {
		t.Fatal(e.byName, e.started)
	}
	e = &mem{} // app bị gỡ trong lúc chờ: không dựng lại
	put(e, true)
	if recovered(t, e, dir, false); e.byName["foo-kept-mine1234"] == nil || len(e.started)+len(e.removed) != 0 || LoadPending(dir, "foo") != nil {
		t.Fatal(e.byName, e.started)
	}
	e = &mem{} // app đang được đổi ở nơi khác
	put(e, true)
	release, ok := Work("foo")
	if _, twice := Work("foo"); !ok || twice {
		t.Fatal(ok, twice)
	}
	if recovered(t, e, dir, true); len(e.renamed) != 0 {
		t.Fatal(e.renamed)
	}
	release()
}

func TestNextUpdateNeverDeletesAKeptContainer(t *testing.T) {
	ctx, off := context.Background(), false
	for _, c := range []struct {
		name string
		st   map[string]any
		mark Pending
		gone bool
	}{
		{"kept on purpose", nil, Pending{Kept: true}, false},
		{"current one not proven", health("starting"), Pending{}, false},
		{"current one works", nil, Pending{}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			e := &mem{images: map[string]docker.Obj{"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}}, "ex/app:2": {"Id": "sha256:new", "Config": map[string]any{}}}}
			e.put(withState(runCtr("web", "cid-old", true), 0, c.st))
			e.put(runCtr("web-amp-old", "mine12345678", false))
			c.mark.Name, c.mark.Leftover, c.mark.OldID = "web", "web-amp-old", "mine12345678"
			_ = SavePending(dir, c.mark)
			res := Recreate(ctx, Request{Name: "web", ImageRef: "ex/app:2", Pull: &off, Engine: e, DataDir: dir}, nil)
			old := e.byName["mine12345678"]
			if !res.OK || (old == nil) != c.gone || old != nil && docker.Name(old) != "web-kept-mine1234" || LoadPending(dir, "web") != nil {
				t.Fatal(res, old)
			}
		})
	}
	// không hỏi được Docker thì không coi là "không có"
	if _, err := ClearStale(ctx, failing{&mem{}}, t.TempDir(), "web", "web-amp-old"); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatal(err)
	}
}

type failing struct{ *mem }

func (failing) Inspect(context.Context, string) (docker.Obj, error) {
	return nil, errors.New("daemon is restarting")
}

func TestOldContainerStaysWhileHealthcheckIsStarting(t *testing.T) {
	ctx, off, dir := context.Background(), false, t.TempDir()
	e := &mem{images: map[string]docker.Obj{"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}}, "ex/app:2": {"Id": "sha256:new", "Config": map[string]any{}}}}
	e.put(runCtr("web", "cid-old", true))
	res := Recreate(ctx, Request{Name: "web", ImageRef: "ex/app:2", Pull: &off, Engine: e, DataDir: dir,
		Wait: func(context.Context, string, int) (bool, string) {
			withState(e.byName["web"], 0, health("starting"))
			return true, "Running after 600s (healthcheck has not reported yet)"
		}}, nil)
	if !res.OK || e.byName["web-amp-old"] == nil || LoadPending(dir, "web") == nil {
		t.Fatal(res, e.removed)
	}
	withState(e.byName["web"], 0, health("unhealthy"))
	if lines := recovered(t, e, dir, false); docker.S(e.byName["web"], "Id") != "cid-old" || !strings.Contains(strings.Join(lines, " "), "restored") {
		t.Fatal(lines)
	}
}

// flaky: Docker không trả lời trong lúc down = true.
type flaky struct {
	*mem
	down bool
}

func (f *flaky) Inspect(ctx context.Context, n string) (docker.Obj, error) {
	if f.down {
		return nil, errors.New("daemon is restarting")
	}
	return f.mem.Inspect(ctx, n)
}

// FIX-59: lượt kiểm tra báo ổn nhưng lúc sắp xoá container cũ lại không chắc bản mới còn chạy → giữ container cũ + dấu.
func TestOldContainerStaysWhenTheNewOneCannotBeConfirmed(t *testing.T) {
	const old = "cid-old0"
	set := func(kv map[string]any) func(*flaky) {
		return func(f *flaky) { withState(f.byName["new-web"], 0, kv) }
	}
	for _, c := range []struct {
		name    string
		running bool
		breaks  func(*flaky)
		later   string // tên container cũ một phút sau; "" = đã xoá
	}{
		{"removed", true, func(f *flaky) { _ = f.mem.Remove(context.Background(), "new-web", true, false) }, "web-kept-cid-old0"},
		{"renamed", true, func(f *flaky) { _ = f.mem.Rename(context.Background(), "new-web", "web-renamed") }, "web-kept-cid-old0"},
		{"Docker error that goes away", true, func(f *flaky) { f.down = true }, ""},
		{"crashed", true, set(map[string]any{"Running": false, "Status": "exited", "ExitCode": 1.0}), "web"},
		{"unhealthy", true, set(health("unhealthy")), "web"},
		{"was stopped, starting now", false, set(health("starting")), "web-amp-old"},
		{"was stopped, Docker error", false, func(f *flaky) {
			withState(f.byName["new-web"], 0, map[string]any{"Running": false, "Status": "created"})
			f.down = true
		}, "web-amp-old"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, dir := context.Background(), t.TempDir()
			f := &flaky{mem: &mem{}}
			f.put(runCtr("web", old, c.running))
			_ = SavePending(dir, Pending{Name: "web", Leftover: "web-amp-old", OldID: old, WasRunning: c.running})
			_ = f.Rename(ctx, old, "web-amp-old")
			_, _ = f.Create(ctx, "web", Built{Body: map[string]any{"Image": "ex/app:2"}})
			c.breaks(f)
			msg := FinishOld(ctx, f, dir, "web", "web-amp-old", old, c.running)
			if f.byName[old] == nil || LoadPending(dir, "web") == nil || !strings.Contains(msg, "is kept for now") {
				t.Fatal(msg)
			}
			f.down = false
			if _, err := Recover(ctx, f, dir, nil, false); err != nil {
				t.Fatal(err)
			}
			now := ""
			if o := f.byName[old]; o != nil {
				now = docker.Name(o)
			}
			if now != c.later {
				t.Fatalf("a minute later: %q", now)
			}
		})
	}
	// chạy được thì vẫn xoá như trước
	ctx, dir, e := context.Background(), t.TempDir(), &mem{}
	e.put(runCtr("web-amp-old", old, false))
	_, _ = e.Create(ctx, "web", Built{Body: map[string]any{"Image": "ex/app:2"}})
	if FinishOld(ctx, e, dir, "web", "web-amp-old", old, true); e.byName[old] != nil {
		t.Fatal("not removed")
	}
	// không đọc được container hiện tại thì không coi là "không còn"
	if ok, why := RecreateFromSnapshot(ctx, failing{&mem{}}, "", "web", map[string]any{}, "x:1", nil, nil); ok || !strings.Contains(why, "nothing was changed") {
		t.Fatal(ok, why)
	}
}
