package updater

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/runmgr"
	"github.com/boystyle2010/appmanager-pro/go/internal/selfupdate"
)

type runEng struct {
	obj    docker.Obj
	images map[string]docker.Obj
	byName map[string]docker.Obj
	list   []docker.Obj
}

func (e *runEng) Inspect(_ context.Context, name string) (docker.Obj, error) {
	if e.byName != nil {
		if o, ok := e.byName[name]; ok {
			return o, nil
		}
	}
	if name == "myapp" || name == docker.S(e.obj, "Id") {
		return e.obj, nil
	}
	return nil, fmt.Errorf("%w: no such container: %s", docker.ErrNotFound, name)
}
func (e *runEng) InspectImage(_ context.Context, ref string) (docker.Obj, error) {
	if o, ok := e.images[ref]; ok {
		return o, nil
	}
	return nil, errors.New("missing image " + ref)
}
func (e *runEng) Remove(context.Context, string, bool, bool) error { return nil }
func (e *runEng) Stop(context.Context, string, int) error          { return nil }
func (e *runEng) Rename(_ context.Context, id, newName string) error {
	if e.byName == nil {
		e.byName = map[string]docker.Obj{}
	}
	o := e.obj
	if e.byName[id] != nil {
		o = e.byName[id]
	}
	delete(e.byName, docker.Name(o))
	o["Name"] = "/" + newName
	e.byName[newName] = o
	e.byName[docker.S(o, "Id")] = o
	return nil
}
func (e *runEng) Start(context.Context, string) error { return nil }
func (e *runEng) Create(_ context.Context, name string, _ runmgr.Built) (string, error) {
	id := "cid-new"
	o := docker.Obj{"Id": id, "Name": "/" + name, "Image": "sha256:new", "Config": map[string]any{"Image": "ex/app:1.2", "Labels": map[string]any{}}, "State": map[string]any{"Running": true}}
	if e.byName == nil {
		e.byName = map[string]docker.Obj{}
	}
	e.byName[name] = o
	e.byName[id] = o
	return id, nil
}
func (e *runEng) List(context.Context) ([]docker.Obj, error) { return e.list, nil }

func runApp(t *testing.T) (*Service, *apps.App) {
	t.Helper()
	u, app, _ := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	u.DB.SetSetting("prune_old_images", "false")
	app.Ordered = app.Ordered.Set("manage", "run")
	app.Ordered = app.Ordered.Set("compose_path", "")
	app.Ordered = app.Ordered.Set("service", "")
	app.Ordered = app.Ordered.Set("target_tag", "1.2")
	app.Ordered = app.Ordered.Set("image_id", "sha256:old")
	return u, app
}

func runAttrs(running bool) docker.Obj {
	return docker.Obj{
		"Id": "cid-old", "Name": "/myapp", "Image": "sha256:old",
		"Config":     map[string]any{"Image": "ex/app:1.0", "Labels": map[string]any{}, "StopTimeout": 10.0},
		"HostConfig": map[string]any{"NetworkMode": "bridge"},
		"State":      map[string]any{"Running": running, "Status": "running"},
	}
}

func (e *runEng) ready() {
	e.images = map[string]docker.Obj{
		"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}},
		"ex/app:1.2": {"Id": "sha256:new", "Config": map[string]any{}},
		"ex/app:1.0": {"Id": "sha256:old", "Config": map[string]any{}},
	}
	e.obj = runAttrs(true)
	e.byName = map[string]docker.Obj{"myapp": e.obj, "cid-old": e.obj}
}

func TestUpdateRunSuccessLog(t *testing.T) {
	u, app := runApp(t)
	eng := &runEng{}
	eng.ready()
	n := 0
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) {
		n++
		if n > 1 {
			app.Ordered = app.Ordered.Set("version", "1.2")
		}
		return app, eng.obj, nil
	}
	u.RunEngine = eng
	u.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	u.Probe = func(context.Context, string) (Probe, error) {
		return Probe{ID: "cid-new", Status: "running", Health: "healthy"}, nil
	}
	res := u.Update(context.Background(), "myapp", "auto", "", nil)
	if !okOf(res) || res.Str("from_version") != "1.0" || res.Str("to_version") != "1.2" {
		t.Fatal(res)
	}
	want := "" +
		"==> Pinned tag: ex/app:1.0 -> ex/app:1.2\n" +
		"==> Updating My App (myapp) — docker run container, recreated with the same settings\n\n" +
		"$ docker pull ex/app:1.2\n" +
		"==> Stopping myapp and keeping it as myapp-amp-old until the new container works\n" +
		"==> Creating myapp from ex/app:1.2 with the same settings\n" +
		"==> Checking the new container for 25s...\n" +
		"==> Healthcheck is healthy\n" +
		"==> Removed myapp-amp-old (volumes and data kept)\n" +
		"==> Refreshing update status...\n" +
		"\n✅ My App updated successfully (1.0 -> 1.2)!\n"
	if got := historyLog(t, u.DB); got != want {
		t.Fatalf("GOT:\n%s\nWANT:\n%s", got, want)
	}
	h := historyRow(t, u.DB)
	if h.status != "success" || h.msg != "Recreated (docker run)" || h.to != "1.2" {
		t.Fatal(h)
	}
}

func TestUpdateRunAlreadyCurrentWhenAuto(t *testing.T) {
	u, app := runApp(t)
	app.Ordered = app.Ordered.Set("target_tag", "")
	eng := &runEng{}
	eng.ready()
	eng.images["ex/app:1.0"] = docker.Obj{"Id": "sha256:old", "Config": map[string]any{}}
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, eng.obj, nil }
	u.RunEngine = eng
	pulled := 0
	u.Run = func(context.Context, []string, string, func(string)) int { pulled++; return 0 }
	res := u.Update(context.Background(), "myapp", "auto", "", nil)
	if !okOf(res) || pulled == 0 {
		t.Fatalf("%v pulled %d", res, pulled)
	}
	log := historyLog(t, u.DB)
	if !strings.Contains(log, "==> The container already runs this image; nothing to do.\n") {
		t.Fatal(log)
	}
	if !strings.Contains(log, "\n✅ My App updated successfully (1.0 -> 1.0)!\n") {
		t.Fatal(log)
	}
	if h := historyRow(t, u.DB); h.msg != "Already up to date" || h.status != "success" {
		t.Fatal(h)
	}
}

func TestUpdateRunRollbackAndStopped(t *testing.T) {
	u, app := runApp(t)
	eng := &runEng{}
	eng.ready()
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, eng.obj, nil }
	u.RunEngine = eng
	u.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	n := 0
	u.Probe = func(context.Context, string) (Probe, error) {
		n++
		if n == 1 {
			return Probe{Status: "running", Health: "unhealthy"}, nil
		}
		return Probe{Status: "running", Health: "healthy"}, nil
	}
	u.RunDiag = func(context.Context, string, int) string { return "--- Last 40 log lines of myapp:\nboom\n" }
	res := u.Update(context.Background(), "myapp", "auto", "", nil)
	if okOf(res) || !strings.Contains(res.Str("error"), "rolled back to 1.0") {
		t.Fatal(res)
	}
	log := historyLog(t, u.DB)
	if !strings.Contains(log, "--- Last 40 log lines of myapp:\nboom\n") || !strings.Contains(log, "==> Previous container: Healthcheck is healthy\n") {
		t.Fatal(log)
	}
	if !strings.Contains(log, "\n↩️ Rolled back: the previous container is running again.\n") {
		t.Fatal(log)
	}
	if h := historyRow(t, u.DB); h.status != "rolled_back" || h.msg != "Update failed (Healthcheck reports unhealthy); previous container restored" {
		t.Fatal(h)
	}

	u2, app2 := runApp(t)
	eng2 := &runEng{}
	eng2.ready()
	eng2.obj = runAttrs(false)
	eng2.byName = map[string]docker.Obj{"myapp": eng2.obj, "cid-old": eng2.obj}
	u2.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app2, eng2.obj, nil }
	u2.RunEngine = eng2
	u2.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	u2.Probe = func(context.Context, string) (Probe, error) {
		t.Fatal("stopped container must not be probed")
		return Probe{}, nil
	}
	res = u2.Update(context.Background(), "myapp", "auto", "", nil)
	if !okOf(res) {
		t.Fatal(res)
	}
	if !strings.Contains(historyLog(t, u2.DB), "==> Container created (it was stopped before, so it is left stopped)\n") {
		t.Fatal(historyLog(t, u2.DB))
	}
}

func TestUpdateRunRMAndSelfAndBackup(t *testing.T) {
	u, app := runApp(t)
	eng := &runEng{}
	eng.ready()
	eng.obj["HostConfig"].(map[string]any)["AutoRemove"] = true
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, eng.obj, nil }
	u.RunEngine = eng
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if okOf(res) || !strings.Contains(res.Str("error"), "--rm") {
		t.Fatal(res)
	}
	if h := historyRow(t, u.DB); h.status != "failed" || !strings.Contains(h.msg, "nothing was changed") {
		t.Fatal(h)
	}

	u2, app2 := runApp(t)
	u2.DB.SetSetting("backup_before_update", "true")
	eng2 := &runEng{}
	eng2.ready()
	u2.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) {
		app2.Ordered = app2.Ordered.Set("version", "1.2")
		return app2, eng2.obj, nil
	}
	u2.RunEngine = eng2
	u2.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	u2.Probe = func(context.Context, string) (Probe, error) {
		return Probe{Status: "running", Health: "healthy"}, nil
	}
	if !okOf(u2.Update(context.Background(), "myapp", "auto", "", nil)) {
		t.Fatal("backup update")
	}
	log := historyLog(t, u2.DB)
	if !strings.Contains(log, "==> Backing up image + container settings and config files (no config folder)...\n") || !strings.Contains(log, "container settings") {
		t.Fatal(log)
	}

	u3, app3 := runApp(t)
	app3.Ordered = app3.Ordered.Set("is_self", true)
	u3.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app3, nil, nil }
	res = u3.Update(context.Background(), "myapp", "manual", "", nil)
	if okOf(res) || !strings.Contains(res.Str("error"), "not applied") {
		t.Fatal(res)
	}
	self := historyLog(t, u3.DB)
	if !strings.Contains(self, "==> Detected self-update of My App (docker run): ex/app:1.0 -> ex/app:1.2\n") || !strings.Contains(self, "==> Launching detached helper container to pull & recreate...\n") {
		t.Fatal(self)
	}

	u4, app4 := runApp(t)
	app4.Ordered = app4.Ordered.Set("is_self", true)
	attrs := docker.Obj{"Mounts": []any{map[string]any{"Type": "bind", "Source": "/host/data", "Destination": u4.DataDir}},
		"Config": map[string]any{"Image": "ex/app:1.0", "Labels": map[string]any{}}, "Image": "sha256:abc",
		"HostConfig": map[string]any{"Binds": []any{u4.DataDir + ":" + u4.DataDir, "/var/run/docker.sock:/var/run/docker.sock"}}}
	u4.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app4, attrs, nil }
	u4.SelfTrigger = func(context.Context, selfupdate.Request) error { return nil }
	res = u4.Update(context.Background(), "myapp", "manual", "", nil)
	if !okOf(res) || !truthy(res, "self_update") {
		t.Fatal(res)
	}
}

func TestUpdateRunTier2RestoresConfig(t *testing.T) {
	u, app := runApp(t)
	u.DB.SetSetting("backup_before_update", "true")
	u.Backup.Now = func() time.Time { return time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC) }
	eng := &runEng{}
	eng.ready()
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, eng.obj, nil }
	u.RunEngine = eng
	u.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	u.Probe = func(context.Context, string) (Probe, error) {
		return Probe{Status: "running", Health: "unhealthy"}, nil
	}
	u.RunDiag = func(context.Context, string, int) string { return "" }
	u.RunRestoreFn = func(context.Context, string, string) any {
		return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "log", Val: []any{"files put back"}}}
	}
	// WaitHealthy uses Probe, which stays unhealthy, so container rollback is not "rolled_back"
	// (previous container also unhealthy). Then tier 2 sees the container running.
	calls := 0
	u.Probe = func(context.Context, string) (Probe, error) {
		calls++
		if calls < 3 {
			return Probe{Status: "running", Health: "unhealthy"}, nil
		}
		return Probe{Status: "running"}, nil
	}
	res := u.Update(context.Background(), "myapp", "auto", "", nil)
	if okOf(res) || !strings.Contains(res.Str("error"), "config files restored from") {
		t.Fatal(res)
	}
	log := historyLog(t, u.DB)
	if !strings.Contains(log, "restoring 20261219-000000.tar.gz...\n") || !strings.Contains(log, "    files put back\n") {
		t.Fatal(log)
	}
	if h := historyRow(t, u.DB); h.status != "rolled_back" || !strings.Contains(h.msg, "previous container restored") {
		t.Fatal(h)
	}
}
