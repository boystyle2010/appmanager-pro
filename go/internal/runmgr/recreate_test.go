package runmgr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

type mem struct {
	byName     map[string]docker.Obj
	images     map[string]docker.Obj
	order      []string
	removed    []string
	started    []string
	stopped    []int
	renamed    []string
	created    []Built
	failCreate error
}

func (e *mem) put(o docker.Obj) {
	if e.byName == nil {
		e.byName = map[string]docker.Obj{}
	}
	name := docker.Name(o)
	e.byName[name] = o
	if docker.S(o, "Id") != "" {
		e.byName[docker.S(o, "Id")] = o
	}
	for _, n := range e.order {
		if n == name {
			return
		}
	}
	e.order = append(e.order, name)
}

func (e *mem) Inspect(_ context.Context, name string) (docker.Obj, error) {
	if o, ok := e.byName[name]; ok {
		return o, nil
	}
	return nil, fmt.Errorf("%w: no such container: %s", docker.ErrNotFound, name)
}

func (e *mem) InspectImage(_ context.Context, ref string) (docker.Obj, error) {
	if o, ok := e.images[ref]; ok {
		return o, nil
	}
	return nil, errors.New("no such image: " + ref)
}

func (e *mem) Remove(_ context.Context, id string, force, volumes bool) error {
	e.removed = append(e.removed, id)
	o := e.byName[id]
	if o != nil {
		delete(e.byName, docker.Name(o))
		delete(e.byName, docker.S(o, "Id"))
	}
	_ = force
	_ = volumes
	return nil
}

func (e *mem) Stop(_ context.Context, id string, timeout int) error {
	e.stopped = append(e.stopped, timeout)
	return nil
}

func (e *mem) Rename(_ context.Context, id, newName string) error {
	o := e.byName[id]
	if o == nil {
		return errors.New("missing " + id)
	}
	delete(e.byName, docker.Name(o))
	o["Name"] = "/" + newName
	e.byName[newName] = o
	e.byName[docker.S(o, "Id")] = o
	e.renamed = append(e.renamed, newName)
	e.order = append(e.order, newName)
	return nil
}

func (e *mem) Start(_ context.Context, id string) error {
	e.started = append(e.started, id)
	return nil
}

func (e *mem) Create(_ context.Context, name string, built Built) (string, error) {
	e.created = append(e.created, built)
	if e.failCreate != nil {
		return "", e.failCreate
	}
	id := "new-" + name
	o := docker.Obj{
		"Id": id, "Name": "/" + name, "Image": "sha256:new",
		"Config":     map[string]any{"Image": built.Body["Image"], "Labels": map[string]any{}},
		"State":      map[string]any{"Running": true, "Status": "running"},
		"HostConfig": map[string]any{},
	}
	e.put(o)
	return id, nil
}

func (e *mem) List(context.Context) ([]docker.Obj, error) {
	seen := map[string]bool{}
	var out []docker.Obj
	for _, n := range e.order {
		o := e.byName[n]
		if o == nil || seen[docker.S(o, "Id")] {
			continue
		}
		seen[docker.S(o, "Id")] = true
		out = append(out, o)
	}
	return out, nil
}

func runCtr(name, id string, running bool) docker.Obj {
	return docker.Obj{
		"Id": id, "Name": "/" + name, "Image": "sha256:old",
		"Config": map[string]any{
			"Image": "ex/app:1", "Hostname": "web", "Env": []any{"A=1", "B=2"},
			"Labels": map[string]any{}, "StopTimeout": 10.0,
		},
		"HostConfig": map[string]any{"NetworkMode": "bridge", "Binds": []any{"/host:/data"}},
		"State":      map[string]any{"Running": running, "Status": map[bool]string{true: "running", false: "exited"}[running]},
		"NetworkSettings": map[string]any{"Networks": map[string]any{
			"bridge": map[string]any{},
		}},
	}
}

func TestImageRefWithTag(t *testing.T) {
	if ImageRefWithTag("ex/app:1.0", "2") != "ex/app:2" {
		t.Fatal(ImageRefWithTag("ex/app:1.0", "2"))
	}
	if ImageRefWithTag("ex/app@sha256:abc", "2") != "ex/app:2" {
		t.Fatal("digest")
	}
	if ImageRefWithTag("localhost:5000/app", "2") != "localhost:5000/app:2" {
		t.Fatal("registry port")
	}
	if ImageRefWithTag("localhost:5000/app:1", "2") != "localhost:5000/app:2" {
		t.Fatal("registry port with tag")
	}
	if ImageRefWithTag("ex/app:1", "") != "ex/app:1" {
		t.Fatal("empty tag")
	}
}

func TestBuildCreateConfigKeepsOnlyUserFields(t *testing.T) {
	cid := "abcdef1234567890ffff"
	attrs := map[string]any{
		"Id": cid,
		"Config": map[string]any{
			"Hostname": cid[:12], "Domainname": "lan", "User": "root", "WorkingDir": "/app",
			"Env": []any{"A=1", "B=2", "KEEP=1"}, "Cmd": []any{"run"}, "Entrypoint": []any{"/entry"},
			"Labels":       map[string]any{"a": "1", "b": "2"},
			"ExposedPorts": map[string]any{"80/tcp": map[string]any{}, "90/tcp": map[string]any{}},
			"Healthcheck":  map[string]any{"Test": []any{"CMD", "true"}},
		},
		"HostConfig": map[string]any{
			"NetworkMode":  "bridge",
			"Binds":        []any{"/host:/data"},
			"PortBindings": map[string]any{"80/tcp": []any{map[string]any{"HostPort": "8080"}}},
			"Links":        []any{"/db-amp-old:db"},
		},
		"Mounts": []any{map[string]any{"Type": "volume", "Name": "vol", "Destination": "/var/lib", "RW": false}},
		"NetworkSettings": map[string]any{"Networks": map[string]any{
			"bridge": map[string]any{"Aliases": []any{cid[:12], "web"}, "IPAMConfig": map[string]any{"IPv4Address": "172.18.0.4"}, "MacAddress": "02:42:ac:11:00:04"},
			"other":  map[string]any{"Aliases": []any{"extra"}},
		}},
	}
	img := map[string]any{
		"Env": []any{"A=1", "B=2"}, "Cmd": []any{"run"}, "User": "root", "WorkingDir": "/app",
		"Labels": map[string]any{"a": "1"}, "ExposedPorts": map[string]any{"90/tcp": map[string]any{}},
		"Entrypoint": []any{"/img"}, "Healthcheck": map[string]any{"Test": []any{"NONE"}},
	}
	built := BuildCreateConfig(attrs, img, "ex/app:2")
	body := built.Body
	if body["Hostname"] != nil {
		t.Fatal("default hostname must be dropped")
	}
	if body["Domainname"] != "lan" || body["User"] != nil {
		t.Fatalf("user/domain: %v %v", body["User"], body["Domainname"])
	}
	env, _ := body["Env"].([]any)
	if len(env) != 1 || env[0] != "KEEP=1" {
		t.Fatalf("env %v", env)
	}
	if body["Cmd"] != nil {
		t.Fatal("cmd matches image")
	}
	ep, _ := body["Entrypoint"].([]any)
	if len(ep) != 1 || ep[0] != "/entry" {
		t.Fatal(ep)
	}
	labels := body["Labels"].(map[string]any)
	if labels["b"] != "2" || labels["a"] != nil {
		t.Fatal(labels)
	}
	exposed := body["ExposedPorts"].(map[string]any)
	if _, ok := exposed["90/tcp"]; ok {
		t.Fatal("image port kept")
	}
	if _, ok := exposed["80/tcp"]; !ok {
		t.Fatal("binding port missing")
	}
	host := body["HostConfig"].(map[string]any)
	binds := host["Binds"].([]any)
	if len(binds) != 2 || binds[1] != "vol:/var/lib:ro" {
		t.Fatal(binds)
	}
	links := host["Links"].([]any)
	if links[0] != "/db:db" {
		t.Fatal(links)
	}
	nc := body["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)
	br := nc["bridge"].(map[string]any)
	aliases := br["Aliases"].([]any)
	if len(aliases) != 1 || aliases[0] != "web" {
		t.Fatal(aliases)
	}
	if br["MacAddress"] != "02:42:ac:11:00:04" {
		t.Fatal(br)
	}
	if built.ExtraNetworks["other"] == nil || built.ExtraNetworks["bridge"] != nil {
		t.Fatal(built.ExtraNetworks)
	}

	attrs["Config"].(map[string]any)["Hostname"] = "custom"
	attrs["HostConfig"].(map[string]any)["NetworkMode"] = "container:main"
	shared := BuildCreateConfig(attrs, img, "ex/app:2")
	if shared.Body["Hostname"] != nil || shared.Body["ExposedPorts"] != nil || shared.Body["NetworkingConfig"] != nil {
		t.Fatal("shared network must strip hostname, ports, endpoints")
	}
	sh := shared.Body["HostConfig"].(map[string]any)
	if sh["PortBindings"] != nil || sh["Links"] != nil {
		t.Fatal(sh)
	}
	if len(shared.ExtraNetworks) != 0 {
		t.Fatal(shared.ExtraNetworks)
	}
}

func TestPrimaryNetIsSortedWhenModeMissing(t *testing.T) {
	attrs := map[string]any{
		"Id": "id", "Config": map[string]any{},
		"HostConfig": map[string]any{"NetworkMode": "default"},
		"NetworkSettings": map[string]any{"Networks": map[string]any{
			"zeta": map[string]any{}, "alpha": map[string]any{"Aliases": []any{"a"}},
		}},
	}
	built := BuildCreateConfig(attrs, map[string]any{}, "ex/app:1")
	nc := built.Body["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)
	if _, ok := nc["alpha"]; !ok || built.ExtraNetworks["zeta"] == nil {
		t.Fatalf("primary %+v extra %+v", nc, built.ExtraNetworks)
	}
}

func TestRecreateSuccessStoppedRollbackAndRM(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	e := &mem{images: map[string]docker.Obj{
		"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}},
		"ex/app:2":   {"Id": "sha256:new", "Config": map[string]any{}},
	}}
	e.put(runCtr("web", "cid-old", true))
	var logs []string
	log := func(s string) { logs = append(logs, s) }
	pulled := 0
	on := true
	off := false
	res := Recreate(ctx, Request{
		Name: "web", ImageRef: "ex/app:2", Window: 25, AutoRollback: &on, DataDir: dir, Engine: e,
		PullFn: func(context.Context, string, func(string)) int { pulled++; return 0 },
		Wait:   func(context.Context, string, int) (bool, string) { return true, "Healthcheck is healthy" },
	}, log)
	text := strings.Join(logs, "")
	if !res.OK || !res.Changed || res.NewImageID != "sha256:new" || pulled != 1 {
		t.Fatalf("%+v pulled %d", res, pulled)
	}
	for _, s := range []string{
		"$ docker pull ex/app:2\n",
		"==> Stopping web and keeping it as web-amp-old until the new container works\n",
		"==> Creating web from ex/app:2 with the same settings\n",
		"==> Checking the new container for 25s...\n",
		"==> Healthcheck is healthy\n",
		"==> Removed web-amp-old (volumes and data kept)\n",
	} {
		if !strings.Contains(text, s) {
			t.Errorf("missing %q\n%s", s, text)
		}
	}
	if e.stopped[0] != 10 {
		t.Fatalf("stop timeout %v", e.stopped)
	}
	if _, err := os.Stat(dir + "/run-snapshots/web.json"); err != nil {
		t.Fatal(err)
	}

	e2 := &mem{images: map[string]docker.Obj{"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}}}}
	c := runCtr("web", "cid-old", true)
	e2.images["ex/app:1"] = e2.images["sha256:old"]
	e2.put(c)
	logs = nil
	res = Recreate(ctx, Request{
		Name: "web", ImageRef: "ex/app:1", Pull: &off, Force: false, AutoRollback: &on, Engine: e2,
		Wait: func(context.Context, string, int) (bool, string) { t.Fatal("wait"); return false, "" },
	}, log)
	if !res.OK || res.Changed || !strings.Contains(strings.Join(logs, ""), "already runs this image") {
		t.Fatalf("%+v %s", res, logs)
	}

	e3 := &mem{}
	rm := runCtr("web", "cid", true)
	rm["HostConfig"].(map[string]any)["AutoRemove"] = true
	e3.put(rm)
	res = Recreate(ctx, Request{Name: "web", ImageRef: "ex/app:2", Engine: e3}, log)
	if res.OK || !strings.Contains(res.Reason, "--rm") || !strings.Contains(res.Reason, "nothing was changed") {
		t.Fatal(res.Reason)
	}

	ext := runCtr("web", "cid", true)
	ext["Config"].(map[string]any)["Labels"] = map[string]any{"com.docker.swarm.task": "1"}
	e4 := &mem{}
	e4.put(ext)
	res = Recreate(ctx, Request{Name: "web", ImageRef: "x", Engine: e4}, log)
	if res.OK || res.Reason != "This container is not a docker run container managed by AppManager" {
		t.Fatal(res.Reason)
	}
}

func TestRecreatePullRollbackStoppedAndSidecar(t *testing.T) {
	ctx := context.Background()
	on := true
	off := false
	logb := func() (func(string), *strings.Builder) {
		var b strings.Builder
		return func(s string) { b.WriteString(s) }, &b
	}
	e := &mem{images: map[string]docker.Obj{}}
	e.put(runCtr("web", "cid-old", true))
	log, buf := logb()
	res := Recreate(ctx, Request{
		Name: "web", ImageRef: "ex/app:2", AutoRollback: &on, Engine: e,
		PullFn: func(context.Context, string, func(string)) int { return 4 },
	}, log)
	if res.OK || res.Reason != "docker pull failed (exit 4); nothing was changed" || len(e.renamed) != 0 {
		t.Fatal(res.Reason, e.renamed)
	}

	e.images["ex/app:2"] = docker.Obj{"Id": "sha256:new", "Config": map[string]any{}}
	e.images["sha256:old"] = docker.Obj{"Id": "sha256:old", "Config": map[string]any{}}
	log, buf = logb()
	res = Recreate(ctx, Request{
		Name: "web", ImageRef: "ex/app:2", AutoRollback: &on, DataDir: t.TempDir(), Engine: e,
		PullFn: func(context.Context, string, func(string)) int { return 4 },
		Wait:   func(context.Context, string, int) (bool, string) { return true, "Healthcheck is healthy" },
	}, log)
	if !res.OK || !strings.Contains(buf.String(), "[WARN] docker pull failed; using the image already on this host\n") {
		t.Fatal(res, buf.String())
	}

	e = &mem{images: map[string]docker.Obj{
		"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}},
		"ex/app:2":   {"Id": "sha256:new", "Config": map[string]any{}},
	}}
	e.put(runCtr("web", "cid-old", true))
	waits := 0
	log, buf = logb()
	res = Recreate(ctx, Request{
		Name: "web", ImageRef: "ex/app:2", Window: 12, Pull: &off, AutoRollback: &on, Engine: e,
		Wait: func(context.Context, string, int) (bool, string) {
			waits++
			if waits == 1 {
				return false, "Healthcheck reports unhealthy"
			}
			return true, "Healthcheck is healthy"
		},
		Diag: func(context.Context, string, int) (string, error) {
			return "--- Last 40 log lines of web:\nboom\n", nil
		},
	}, log)
	text := buf.String()
	if res.OK || !res.RolledBack || !strings.Contains(text, "--- Last 40 log lines of web:\nboom\n") {
		t.Fatalf("%+v\n%s", res, text)
	}
	if !strings.Contains(text, "==> Rolling back to the previous container...\n") || !strings.Contains(text, "==> Previous container: Healthcheck is healthy\n") {
		t.Fatal(text)
	}
	if e.byName["web"] == nil || docker.S(e.byName["web"], "Id") != "cid-old" {
		t.Fatal("old container not restored")
	}

	e = &mem{images: map[string]docker.Obj{
		"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}},
		"ex/app:2":   {"Id": "sha256:new", "Config": map[string]any{}},
	}}
	e.put(runCtr("web", "cid-old", true))
	log, buf = logb()
	res = Recreate(ctx, Request{
		Name: "web", ImageRef: "ex/app:2", Pull: &off, AutoRollback: &off, Engine: e,
		Wait: func(context.Context, string, int) (bool, string) { return false, "Healthcheck reports unhealthy" },
	}, log)
	if res.RolledBack || !strings.Contains(buf.String(), "Automatic rollback is disabled") || e.byName["web-amp-old"] == nil {
		t.Fatalf("%+v %s", res, buf.String())
	}

	e = &mem{images: map[string]docker.Obj{
		"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}},
		"ex/app:2":   {"Id": "sha256:new", "Config": map[string]any{}},
	}}
	stopped := runCtr("web", "cid-old", false)
	e.put(stopped)
	log, buf = logb()
	res = Recreate(ctx, Request{
		Name: "web", ImageRef: "ex/app:2", Pull: &off, Force: true, AutoRollback: &on, Engine: e,
		Wait: func(context.Context, string, int) (bool, string) {
			t.Fatal("stopped must not be health-checked")
			return false, ""
		},
	}, log)
	if !res.OK || !res.Changed || !strings.Contains(res.Reason, "left stopped") || len(e.started) != 0 || len(e.stopped) != 0 {
		t.Fatalf("%+v started %v stopped %v\n%s", res, e.started, e.stopped, buf.String())
	}

	e = &mem{images: map[string]docker.Obj{
		"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}},
		"ex/app:2":   {"Id": "sha256:new", "Config": map[string]any{}},
		"side:1":     {"Id": "sha256:side", "Config": map[string]any{}},
	}}
	e.put(runCtr("web", "cid-old", true))
	side := docker.Obj{
		"Id": "side-id", "Name": "/side", "Image": "sha256:side",
		"Config":     map[string]any{"Image": "side:1", "Labels": map[string]any{}},
		"HostConfig": map[string]any{"NetworkMode": "container:web", "AutoRemove": false},
		"State":      map[string]any{"Running": true, "Status": "running"},
	}
	comp := docker.Obj{
		"Id": "comp-id", "Name": "/comp", "Image": "sha256:old",
		"Config":     map[string]any{"Image": "ex/app:1", "Labels": map[string]any{"com.docker.compose.project": "p"}},
		"HostConfig": map[string]any{"Links": []any{"/web:web"}},
		"State":      map[string]any{"Running": true},
	}
	e.put(side)
	e.put(comp)
	log, buf = logb()
	res = Recreate(ctx, Request{
		Name: "web", ImageRef: "ex/app:2", Window: 25, Pull: &off, AutoRollback: &on, Engine: e,
		Wait: func(context.Context, string, int) (bool, string) { return true, "Healthcheck is healthy" },
	}, log)
	text = buf.String()
	if !res.OK || !strings.Contains(text, "==> side shares this container's network; recreating it to use the new container\n") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "[WARN] comp is linked to this container (--link) but is managed by compose; recreate it so it uses the new container\n") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "==> side: ok\n") {
		t.Fatal(text)
	}
	var sideBuilt Built
	for _, b := range e.created {
		if strings.HasPrefix(str(m(b.Body, "HostConfig"), "NetworkMode"), "container:web") {
			sideBuilt = b
		}
	}
	if sideBuilt.Body == nil {
		t.Fatal("sidecar was not recreated with container:web")
	}
}

func TestRecoverAndSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	e := &mem{}
	old := runCtr("web-amp-old", "old-id", false)
	e.put(old)
	mark := func(leftover string) {
		if err := SavePending(dir, Pending{Name: "web", Leftover: leftover, OldID: "old-id", WasRunning: true}); err != nil {
			t.Fatal(err)
		}
	}
	mark("web-amp-old")
	lines, _ := Recover(ctx, e, dir, nil, true)
	if len(lines) != 1 || lines[0] != "web: restored the previous container from web-amp-old and started it" {
		t.Fatal(lines)
	}
	if docker.Name(e.byName["old-id"]) != "web" || len(e.started) != 1 {
		t.Fatal(e.byName, e.started)
	}

	e = &mem{}
	e.put(runCtr("web", "new-id", true))
	e.put(runCtr("web-amp-old", "old-id", false))
	mark("web-amp-old")
	lines, _ = Recover(ctx, e, dir, nil, true)
	if len(lines) != 1 || !strings.Contains(lines[0], "removed the leftover web-amp-old") || e.byName["web-amp-old"] != nil {
		t.Fatal(lines)
	}

	e = &mem{}
	e.put(runCtr("web", "new-id", false))
	e.put(runCtr("web-amp-old", "old-id", false))
	lines, _ = Recover(ctx, e, dir, map[string]bool{"web": true}, true)
	if len(lines) != 0 {
		t.Fatal("busy app must be skipped", lines)
	}

	e = &mem{}
	broken := runCtr("web", "new-id", false)
	broken["State"] = map[string]any{"Running": true, "Restarting": true, "Status": "restarting"}
	broken["RestartCount"] = 6.0
	e.put(broken)
	e.put(runCtr("web-pre-compose-2", "old-id", false))
	mark("web-pre-compose-2")
	lines, _ = Recover(ctx, e, dir, nil, true)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "web: the new container was not running; removed it") || !strings.Contains(joined, "restored the previous container from web-pre-compose-2 and started it") {
		t.Fatal(lines)
	}

	e = &mem{images: map[string]docker.Obj{}}
	snap := map[string]any{"attrs": runCtr("web", "old", true), "image_config": map[string]any{}}
	var slog []string
	ok, why := RecreateFromSnapshot(ctx, e, dir, "web", snap, "ex/app:1", &slog, func(context.Context, string) (bool, string) {
		return true, "Healthcheck is healthy"
	})
	if !ok || why != "Healthcheck is healthy" || !strings.Contains(strings.Join(slog, "|"), "does not exist any more") || !strings.Contains(strings.Join(slog, "|"), "Container recreated from the saved settings") {
		t.Fatal(ok, why, slog)
	}

	same := runCtr("web", "id", true)
	if SettingsDiffer(same, same) {
		t.Fatal("identical settings differ")
	}
	other := runCtr("web", "id", true)
	other["Config"].(map[string]any)["Env"] = []any{"A=9"}
	if !SettingsDiffer(same, other) {
		t.Fatal("env change not seen")
	}
}

func TestStopTimeoutZeroMeansTwenty(t *testing.T) {
	e := &mem{images: map[string]docker.Obj{
		"sha256:old": {"Id": "sha256:old", "Config": map[string]any{}},
		"ex/app:2":   {"Id": "sha256:new", "Config": map[string]any{}},
	}}
	c := runCtr("web", "cid-old", true)
	c["Config"].(map[string]any)["StopTimeout"] = 0.0
	e.put(c)
	off := false
	on := true
	_ = Recreate(context.Background(), Request{
		Name: "web", ImageRef: "ex/app:2", Pull: &off, AutoRollback: &on, Engine: e,
		Wait: func(context.Context, string, int) (bool, string) { return true, "ok" },
	}, func(string) {})
	if len(e.stopped) != 1 || e.stopped[0] != 20 {
		t.Fatal(e.stopped)
	}
}
