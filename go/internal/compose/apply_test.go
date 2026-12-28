package compose

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newApply(t *testing.T) (*Applier, string, *int) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "docker-compose.yml")
	if err := os.WriteFile(path, []byte("services:\n  web:\n    image: old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mono := 1000.0
	ups := 0
	a := &Applier{
		DataDir:   filepath.Join(dir, "data"),
		SyncWatch: true,
		Now:       func() time.Time { return time.Date(2026, 12, 20, 1, 2, 3, 0, time.UTC) },
		Mono:      func() float64 { return mono },
		Sleep:     func(d time.Duration) { mono += d.Seconds() },
		Window:    func() int { return 25 },
		TryLock:   func(string) (func(), bool) { return func() {}, true },
		Validate:  func(string, string) (bool, string) { return true, "Valid Docker Compose configuration ✓" },
		Up: func(string, string, string, []string) (int, string) {
			ups++
			return 0, "up ok"
		},
	}
	return a, path, &ups
}

func TestApplyLockBusy(t *testing.T) {
	a, path, ups := newApply(t)
	a.TryLock = func(string) (func(), bool) { return nil, false }
	raw := "services:\n  web:\n    image: new\n"
	res := a.Apply("web", "Web", "1", "web", path, raw, false)
	if truth(res, "ok") || !strings.Contains(res.Str("error"), "being updated or changed") {
		t.Fatalf("%v", res)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "services:\n  web:\n    image: old\n" || *ups != 0 {
		t.Fatalf("file or up changed: %s ups=%d", b, *ups)
	}
}

func TestApplyValidateDoesNotWrite(t *testing.T) {
	a, path, ups := newApply(t)
	a.Validate = func(string, string) (bool, string) { return false, "YAML must define a 'services' section." }
	res := a.Apply("web", "Web", "1", "web", path, "nope", false)
	if res.Str("error") != "YAML must define a 'services' section." {
		t.Fatal(res.Str("error"))
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "image: old") || *ups != 0 {
		t.Fatalf("wrote or up: %s", b)
	}
}

func TestApplyUpFailRestores(t *testing.T) {
	a, path, _ := newApply(t)
	n := 0
	a.Up = func(string, string, string, []string) (int, string) {
		n++
		if n == 1 {
			return 2, "boom"
		}
		return 0, "restored"
	}
	a.Wait = func(string, func(string), int, *Probe) (bool, string) { return true, "Healthcheck is healthy" }
	raw := "services:\n  web:\n    image: new\n"
	res := a.Apply("web", "Web", "1", "web", path, raw, false)
	if truth(res, "ok") || !strings.Contains(res.Str("error"), "was restored") {
		t.Fatalf("%v", res)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "image: old") {
		t.Fatalf("not restored: %s", b)
	}
	if a.Status("web").Str("phase") != "failed" {
		t.Fatal(a.Status("web"))
	}
}

func TestApplyUnchangedSkipsWait(t *testing.T) {
	a, path, _ := newApply(t)
	waited := false
	saved := false
	a.Probe = func(string) (Probe, error) {
		return Probe{ID: "same", Status: "running"}, nil
	}
	a.Wait = func(string, func(string), int, *Probe) (bool, string) {
		waited = true
		return true, "x"
	}
	a.SaveGood = func(string, string, string) { saved = true }
	raw := "services:\n  web:\n    image: old\n    container_name: web\n"
	res := a.Apply("web", "Web", "1", "web", path, raw, false)
	if !truth(res, "ok") || waited || !saved {
		t.Fatalf("ok=%v waited=%v saved=%v %v", truth(res, "ok"), waited, saved, res)
	}
	if _, ok := res.Get("watching"); ok {
		t.Fatal("should not watch an unchanged container")
	}
	if !strings.Contains(res.Str("logs"), "was not recreated") {
		t.Fatal(res.Str("logs"))
	}
}

func TestWatchCrashRestoresWhenLockFree(t *testing.T) {
	a, path, _ := newApply(t)
	calls := 0
	a.Probe = func(string) (Probe, error) {
		calls++
		if calls == 1 {
			return Probe{ID: "old", Status: "running"}, nil
		}
		if calls < 5 {
			return Probe{ID: "new", Status: "running", Health: "healthy"}, nil
		}
		return Probe{ID: "new", Status: "running", Health: "unhealthy"}, nil
	}
	a.Wait = func(string, func(string), int, *Probe) (bool, string) { return true, "Healthcheck is healthy" }
	nUp := 0
	a.Up = func(_, _, _ string, extra []string) (int, string) {
		nUp++
		return 0, "up"
	}
	var hist string
	a.History = func(_, _, _, status, msg string) { hist = status + " " + msg }
	raw := "services:\n  web:\n    image: new\n"
	res := a.Apply("web", "Web", "1.2", "web", path, raw, false)
	if _, ok := res.Get("watching"); !ok {
		t.Fatalf("want watching: %v", res)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "image: old") {
		t.Fatalf("compose not restored: %s", b)
	}
	st := a.Status("web")
	if st.Str("phase") != "rolled_back" || !strings.Contains(hist, "rolled_back") {
		t.Fatalf("status %v hist %s", st, hist)
	}
	if nUp < 2 {
		t.Fatalf("restore up not called: %d", nUp)
	}
}

func TestWatchDoesNotRestoreWhenBusyOrChanged(t *testing.T) {
	a, path, _ := newApply(t)
	a.Held = func(string) bool { return true }
	calls := 0
	a.Probe = func(string) (Probe, error) {
		calls++
		if calls == 1 {
			return Probe{ID: "old", Status: "running"}, nil
		}
		if calls < 5 {
			return Probe{ID: "new", Status: "running"}, nil
		}
		return Probe{ID: "new", Status: "exited", ExitCode: 1}, nil
	}
	a.Wait = func(string, func(string), int, *Probe) (bool, string) { return true, "running" }
	ups := 0
	a.Up = func(string, string, string, []string) (int, string) { ups++; return 0, "up" }
	raw := "services:\n  web:\n    image: new\n"
	a.Apply("web", "Web", "1", "web", path, raw, false)
	b, _ := os.ReadFile(path)
	if string(b) != raw || ups != 1 {
		t.Fatalf("restored while busy: ups=%d file=%s", ups, b)
	}
	if a.Status("web").Str("phase") != "failed" || !strings.Contains(a.Status("web").Str("message"), "not restored automatically") {
		t.Fatal(a.Status("web"))
	}

	a2, path2, _ := newApply(t)
	calls = 0
	a2.Probe = func(string) (Probe, error) {
		calls++
		if calls == 1 {
			return Probe{ID: "old", Status: "running"}, nil
		}
		if calls < 5 {
			return Probe{ID: "new", Status: "running"}, nil
		}
		_ = os.WriteFile(path2, []byte("changed-again\n"), 0o644)
		return Probe{ID: "new", Status: "exited", ExitCode: 2}, nil
	}
	a2.Wait = func(string, func(string), int, *Probe) (bool, string) { return true, "running" }
	ups = 0
	a2.Up = func(string, string, string, []string) (int, string) { ups++; return 0, "up" }
	raw2 := "services:\n  web:\n    image: new\n"
	a2.Apply("web", "Web", "1", "web", path2, raw2, false)
	if ups != 1 {
		t.Fatalf("restored after file changed: ups=%d", ups)
	}
}

func TestWatchCancelDoesNotRestore(t *testing.T) {
	a, path, _ := newApply(t)
	calls := 0
	a.Probe = func(name string) (Probe, error) {
		calls++
		if calls == 1 {
			return Probe{ID: "old", Status: "running"}, nil
		}
		if calls == 4 {
			a.nextGen(name)
		}
		return Probe{ID: "new", Status: "running"}, nil
	}
	a.Wait = func(string, func(string), int, *Probe) (bool, string) { return true, "ok" }
	ups := 0
	a.Up = func(string, string, string, []string) (int, string) { ups++; return 0, "up" }
	raw := "services:\n  web:\n    image: new\n"
	a.Apply("web", "Web", "1", "web", path, raw, false)
	b, _ := os.ReadFile(path)
	if string(b) != raw || ups != 1 {
		t.Fatalf("cancelled watch restored: ups=%d %s", ups, b)
	}
}

func TestNameAfterUsesService(t *testing.T) {
	raw := "services:\n  db:\n    image: pg\n    container_name: db1\n  web:\n    image: n\n    container_name: web1\n"
	if nameAfter(raw, "db", "fallback") != "db1" || nameAfter(raw, "missing", "fallback") != "fallback" {
		t.Fatal(nameAfter(raw, "db", "fallback"), nameAfter(raw, "missing", "fallback"))
	}
}

// FIX-56: mỗi request dựng một Applier mới — tiến trình và lần sửa phải dùng chung. FIX-53: healthcheck còn "starting"
// thì theo dõi lâu hơn hai phút.
func TestApplyStateIsShared(t *testing.T) {
	a, path, _ := newApply(t)
	n := 0
	a.Probe = func(string) (Probe, error) {
		if n++; n == 1 {
			return Probe{ID: "old", Status: "running"}, nil
		}
		return Probe{ID: "new", Status: "running", Health: "starting", HCLimit: 365}, nil
	}
	a.Wait = func(string, func(string), int, *Probe) (bool, string) { return true, "running" }
	a.Shared = &ApplyState{}
	started := make(chan struct{})
	var once sync.Once
	block := make(chan struct{})
	a.SyncWatch = false
	a.Sleep = func(time.Duration) { once.Do(func() { close(started) }); <-block }
	saved := make(chan struct{}, 1)
	a.SaveGood = func(string, string, string) { saved <- struct{}{} }
	res := a.Apply("web", "Web", "1", "web", path, "services:\n  web:\n    image: new\n", false)
	if w, _ := res.Get("watching"); w != 365 {
		t.Fatal(res)
	}
	<-started
	b := &Applier{Shared: a.Shared, Now: a.Now, DataDir: a.DataDir}
	if st := b.Status("web"); st.Str("phase") != "watch" {
		t.Fatal(st)
	}
	g := a.generation("web")
	b.nextGen("web") // lần lưu tiếp theo (request khác)
	if a.generation("web") == g {
		t.Fatal("a new save does not cancel the earlier watch")
	}
	close(block)
	select {
	case <-saved:
		t.Fatal("cancelled watch still recorded the compose file")
	case <-time.After(50 * time.Millisecond):
	}
}
