package runmgr

import (
	"context"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

// FIX-43: container của người dùng chỉ trùng tên "-amp-old" không được đụng tới.
func TestRecoverLeavesForeignLeftover(t *testing.T) {
	ctx := context.Background()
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
	untouched(e, Recover(ctx, e, dir, nil))
	// có dấu nhưng của container khác
	if err := SavePending(dir, Pending{Name: "foo", Leftover: "foo-amp-old", OldID: "gone-id", WasRunning: true}); err != nil {
		t.Fatal(err)
	}
	e = setup()
	untouched(e, Recover(ctx, e, dir, nil))
	if LoadPending(dir, "foo") != nil {
		t.Fatal("stale marker not cleared")
	}
	// tắt tự trả lại: giữ nguyên cả hai
	_ = SavePending(dir, Pending{Name: "foo", Leftover: "foo-amp-old", OldID: "mine-id", WasRunning: true, Kept: true})
	e = setup()
	untouched(e, Recover(ctx, e, dir, nil))
}

func TestRecoverStartsStoppedBeforeRename(t *testing.T) {
	dir := t.TempDir()
	_ = SavePending(dir, Pending{Name: "foo", Leftover: "foo-amp-old", OldID: "foo-id", WasRunning: true})
	e := &mem{}
	e.put(runCtr("foo", "foo-id", false))
	lines := Recover(context.Background(), e, dir, nil)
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
