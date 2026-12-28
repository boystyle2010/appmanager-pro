package selfupdate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

func TestEditComposeAddsVolume(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "docker-compose.yml")
	os.WriteFile(path, []byte("services:\n  app:\n    image: old\n"), 0o644)
	job := jsonx.Ordered{
		{Key: "compose_path", Val: path},
		{Key: "service", Val: "app"},
		{Key: "container", Val: "app"},
		{Key: "add_volumes", Val: []any{"/data"}},
	}
	w := &World{DataDir: dir, Now: func() time.Time { return time.Unix(0, 0) }}
	job, err := applyEdit(w, job)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "/data:/data") {
		t.Fatalf("%s", b)
	}
	if job.Str("compose_original") == "" || strings.Contains(job.Str("compose_original"), "/data:/data") {
		t.Fatal("original should be the file before the edit")
	}
	saved, err := os.ReadFile(JobPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "image: old") || strings.Contains(string(saved), "/data:/data") {
		t.Fatalf("job file lost the pre-edit compose: %s", saved)
	}
}

func TestWindow(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{"", 120}, {"abc", 120}, {"25", 100}, {"0", 90}, {"10", 90}, {"100", 300}, {" 30 ", 120},
	}
	for _, c := range cases {
		if got := Window(c.raw); got != c.want {
			t.Fatalf("Window(%q)=%d want %d", c.raw, got, c.want)
		}
	}
}

func TestTriggerJobJSONAndSpec(t *testing.T) {
	dir := t.TempDir()
	stack := filepath.Join(dir, "stack")
	if err := os.MkdirAll(filepath.Join(dir, "docker-config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docker-config", "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	compose := filepath.Join(stack, "docker-compose.yml")
	orig := "services:\n  app:\n    image: old\n"
	var spec Spec
	var removed, collected, backed bool
	err := Trigger(context.Background(), Request{
		DataDir: dir, ComposePath: compose, Mode: "update", Title: "AppManager Pro",
		From: "0.34", To: "0.35", HistoryMode: "manual", ComposeOriginal: &orig,
		OwnName: "appmanager-pro", OwnImageID: "sha256:abc", ImageRef: "ghcr.io/x/app:1",
		Service: "app", HealthWait: "25", Prune: true, Now: time.Unix(1700000000, 0),
		Mounts:       []Mount{{Type: "volume", Name: "ampvol", Destination: dir}},
		Extra:        jsonx.Ordered{{Key: "run_image_ref", Val: "ghcr.io/x/app:1"}},
		RemoveHelper: func(context.Context) error { removed = true; return nil },
		Collect:      func() { collected = true },
		BackupDB: func(dest string) error {
			backed = true
			if dest != filepath.Join(dir, DBBakFile) {
				t.Fatalf("backup dest %s", dest)
			}
			return nil
		},
		Run: func(_ context.Context, s Spec) error { spec = s; return nil },
	})
	if err != nil || !removed || !collected || !backed {
		t.Fatalf("err=%v removed=%v collected=%v backed=%v", err, removed, collected, backed)
	}
	raw, err := os.ReadFile(JobPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	obj, err := jsonx.Loads(raw)
	if err != nil {
		t.Fatal(err, got)
	}
	again, _ := jsonx.Dumps(obj, jsonx.PyDefault)
	if again != got {
		t.Fatal("job is not stable JSON")
	}
	o := obj.(jsonx.Ordered)
	keys := make([]string, len(o))
	for i, kv := range o {
		keys[i] = kv.Key
	}
	wantKeys := "container,service,compose_project,compose_path,compose_cmd,compose_original,old_image_id,old_container_id,image_ref,mode,history_mode,title,from_version,to_version,window,prune_old_image,started,run_image_ref,db_backup,db_name"
	if strings.Join(keys, ",") != wantKeys {
		t.Fatalf("keys %s", strings.Join(keys, ","))
	}
	if o.Str("compose_original") != orig || o.Str("db_backup") != DBBakFile || o.Str("db_name") != "appmanager.db" {
		t.Fatalf("%s", got)
	}
	if int(o.Float("window")) != 100 || int(o.Float("started")) != 1700000000 {
		t.Fatalf("window/started %s", got)
	}
	if spec.Image != "sha256:abc" || spec.Name != HelperName || spec.WorkDir != "/app" {
		t.Fatalf("%+v", spec)
	}
	if strings.Join(spec.Cmd, " ") != "amp self-update-helper" {
		t.Fatalf("cmd %v", spec.Cmd)
	}
	if spec.Labels["appmanager-pro.helper"] != HelperLabel {
		t.Fatal(spec.Labels)
	}
	if !strings.Contains(strings.Join(spec.Binds, ","), "/var/run/docker.sock:/var/run/docker.sock:rw") ||
		!strings.Contains(strings.Join(spec.Binds, ","), stack+":"+stack+":rw") ||
		!strings.Contains(strings.Join(spec.Binds, ","), "ampvol:"+dir+":rw") {
		t.Fatal(spec.Binds)
	}
	if !strings.Contains(strings.Join(spec.Env, ","), "APP_DATA_DIR="+dir) ||
		!strings.Contains(strings.Join(spec.Env, ","), "DOCKER_CONFIG="+filepath.Join(dir, "docker-config")) {
		t.Fatal(spec.Env)
	}
}

func TestTriggerRunFailDeletesJob(t *testing.T) {
	dir := t.TempDir()
	req := Request{
		DataDir: dir, OwnName: "app", Now: time.Unix(1, 0),
		Mounts: []Mount{{Type: "bind", Source: "/host", Destination: dir}},
		Run:    func(context.Context, Spec) error { return fmt.Errorf("docker down") },
	}
	if err := Trigger(context.Background(), req); err == nil || !strings.Contains(err.Error(), "docker down") {
		t.Fatal(err)
	}
	if _, err := os.Stat(JobPath(dir)); !os.IsNotExist(err) {
		t.Fatal("job left behind after run error")
	}
	req.Run = nil
	if err := Trigger(context.Background(), req); err == nil || !strings.Contains(err.Error(), "self-update helper is not available") {
		t.Fatal(err)
	}
	if _, err := os.Stat(JobPath(dir)); !os.IsNotExist(err) {
		t.Fatal("job left behind when Run is nil")
	}
}

func TestTriggerBackupFailWritesNoJob(t *testing.T) {
	dir := t.TempDir()
	err := Trigger(context.Background(), Request{
		DataDir: dir, Now: time.Unix(1, 0),
		Mounts:   []Mount{{Type: "bind", Source: "/host", Destination: dir}},
		BackupDB: func(string) error { return fmt.Errorf("disk full") },
		Run:      func(context.Context, Spec) error { t.Fatal("run after backup fail"); return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(JobPath(dir)); !os.IsNotExist(statErr) {
		t.Fatal("job written despite backup failure")
	}
	err = Trigger(context.Background(), Request{DataDir: dir, Now: time.Unix(1, 0)})
	if err == nil || !strings.Contains(err.Error(), "is not mounted") {
		t.Fatal(err)
	}
}

func writeJob(t *testing.T, dir string, o jsonx.Ordered) {
	t.Helper()
	js, err := jsonx.Dumps(o, jsonx.PyDefault)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(JobPath(dir), []byte(js), 0o644); err != nil {
		t.Fatal(err)
	}
}

func resultOf(t *testing.T, dir string) jsonx.Ordered {
	t.Helper()
	raw, err := os.ReadFile(ResultPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	obj, err := jsonx.Loads(raw)
	if err != nil {
		t.Fatal(err)
	}
	o, _ := obj.(jsonx.Ordered)
	return o
}

func TestCollectOnceAndUnlinkBeforeHistory(t *testing.T) {
	dir := t.TempDir()
	body := `{"container": "c", "title": "T", "from_version": "1", "to_version": "2", "history_mode": "manual", "status": "success", "message": "Updated", "log": "line"}`
	if err := os.WriteFile(ResultPath(dir), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	n := 0
	removed := 0
	c := &Collector{
		DataDir: dir,
		History: func(container, title, from, to, mode, status, message string) (int64, error) {
			matches, _ := filepath.Glob(ResultPath(dir) + ".*")
			if len(matches) != 1 {
				t.Fatalf("claimed file should stay until history succeeds: %v", matches)
			}
			if _, err := os.Stat(ResultPath(dir)); !os.IsNotExist(err) {
				t.Fatal("result path should already be renamed")
			}
			if container != "c" || status != "success" || message != "Updated" || from != "1" {
				t.Fatalf("%s %s %s %s", container, status, message, from)
			}
			n++
			return 7, nil
		},
		Attach: func(container string, before int64, log string) error {
			if before != 7 || log != "line" {
				t.Fatalf("attach %d %q", before, log)
			}
			return nil
		},
		RemoveFinished: func() { removed++ },
	}
	c.Collect()
	c.Collect()
	if n != 1 || removed != 1 {
		t.Fatalf("history %d remove %d", n, removed)
	}
}

func TestCollectGraceAndTimeout(t *testing.T) {
	dir := t.TempDir()
	writeJob(t, dir, jsonx.Ordered{
		{Key: "container", Val: "c"}, {Key: "title", Val: "T"},
		{Key: "from_version", Val: "a"}, {Key: "to_version", Val: "b"},
		{Key: "history_mode", Val: "manual"}, {Key: "started", Val: 1000},
	})
	n := 0
	c := &Collector{DataDir: dir, Now: func() time.Time { return time.Unix(1000+19*60, 0) },
		History:     func(string, string, string, string, string, string, string) (int64, error) { n++; return 0, nil },
		HelperAlive: func() bool { return false },
	}
	c.Collect()
	if n != 0 {
		t.Fatal("grace window wrote history")
	}
	if _, err := os.Stat(JobPath(dir)); err != nil {
		t.Fatal("job removed during grace")
	}
	c.Now = func() time.Time { return time.Unix(1000+20*60, 0) }
	c.HelperAlive = func() bool { return true }
	c.Collect()
	if n != 0 {
		t.Fatal("live helper wrote history")
	}
	c.HelperAlive = func() bool { return false }
	c.History = func(_, _, _, _, _, status, message string) (int64, error) {
		n++
		if status != "failed" || message != "Self-update helper stopped without reporting a result" {
			t.Fatalf("%s %s", status, message)
		}
		return 0, nil
	}
	c.Collect()
	if n != 1 {
		t.Fatalf("timeout history %d", n)
	}
	if _, err := os.Stat(JobPath(dir)); !os.IsNotExist(err) {
		t.Fatal("job not removed after timeout")
	}
}

func baseWorld(dir string) *World {
	return &World{
		DataDir: dir,
		Now:     func() time.Time { return time.Unix(1_700_000_000, 0) },
		Sleep:   func(time.Duration) {},
	}
}

func composeJob(dir, mode string, window int) jsonx.Ordered {
	return jsonx.Ordered{
		{Key: "container", Val: "app"},
		{Key: "service", Val: "app"},
		{Key: "compose_path", Val: filepath.Join(dir, "docker-compose.yml")},
		{Key: "compose_original", Val: "OLD\n"},
		{Key: "old_image_id", Val: "sha256:0123456789abcdef"},
		{Key: "image_ref", Val: "ghcr.io/x/app:1.2"},
		{Key: "mode", Val: mode},
		{Key: "history_mode", Val: "manual"},
		{Key: "title", Val: "AppManager Pro"},
		{Key: "from_version", Val: "1"},
		{Key: "to_version", Val: "2"},
		{Key: "window", Val: window},
		{Key: "prune_old_image", Val: false},
		{Key: "db_backup", Val: DBBakFile},
		{Key: "db_name", Val: "appmanager.db"},
	}
}

func TestHelperPullFailRestores(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "docker-compose.yml")
	os.WriteFile(path, []byte("NEW\n"), 0o644)
	writeJob(t, dir, composeJob(dir, "update", 30))
	var cmds []string
	w := baseWorld(dir)
	w.Run = func(cmd []string, _ string) int {
		cmds = append(cmds, strings.Join(cmd, " "))
		return 1
	}
	if w.RunJob() != 1 {
		t.Fatal("exit")
	}
	b, _ := os.ReadFile(path)
	if string(b) != "OLD\n" {
		t.Fatalf("compose %q", b)
	}
	if len(cmds) != 1 || !strings.Contains(cmds[0], " pull") || strings.Contains(cmds[0], " up ") {
		t.Fatalf("cmds %v", cmds)
	}
	res := resultOf(t, dir)
	if res.Str("status") != "failed" || res.Str("message") != "docker compose pull failed; nothing was changed" {
		t.Fatal(res.Str("status"), res.Str("message"))
	}
}

func TestHelperRollbackRetag(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("NEW\n"), 0o644)
	writeJob(t, dir, composeJob(dir, "update", 30))
	var cmds []string
	var tagged string
	healths := 0
	w := baseWorld(dir)
	w.Run = func(cmd []string, _ string) int {
		cmds = append(cmds, strings.Join(cmd, " "))
		return 0
	}
	w.Healthy = func(string, int) (bool, string) {
		healths++
		if healths == 1 {
			return false, "Web UI did not answer within 30s (status=running health=- restarts=0)"
		}
		return true, "Web UI answers"
	}
	w.Tag = func(id, repo, tag string) error {
		tagged = id + " " + repo + ":" + tag
		return nil
	}
	if w.RunJob() != 1 {
		t.Fatal("exit")
	}
	if tagged != "sha256:0123456789abcdef ghcr.io/x/app:1.2" {
		t.Fatal(tagged)
	}
	ups := 0
	for _, c := range cmds {
		if strings.Contains(c, " up ") {
			ups++
		}
	}
	if ups != 2 {
		t.Fatalf("ups %d %v", ups, cmds)
	}
	res := resultOf(t, dir)
	if res.Str("status") != "rolled_back" || !strings.Contains(res.Str("message"), "previous version restored") {
		t.Fatal(res.Str("status"), res.Str("message"))
	}
	b, _ := os.ReadFile(filepath.Join(dir, "docker-compose.yml"))
	if string(b) != "OLD\n" {
		t.Fatalf("not restored %q", b)
	}
}

func TestHelperRetagFailStillRecreates(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("NEW\n"), 0o644)
	job := composeJob(dir, "update", 30)
	writeJob(t, dir, job)
	ups := 0
	w := baseWorld(dir)
	w.Run = func(cmd []string, _ string) int {
		if strings.Contains(strings.Join(cmd, " "), " up ") {
			ups++
		}
		return 0
	}
	w.Healthy = func(string, int) (bool, string) {
		if ups < 2 {
			return false, "bad"
		}
		return true, "Web UI answers"
	}
	w.Tag = func(string, string, string) error { return fmt.Errorf("denied") }
	if w.RunJob() != 1 {
		t.Fatal("exit")
	}
	if ups != 2 {
		t.Fatalf("retag failure skipped recreate, ups=%d", ups)
	}
	if resultOf(t, dir).Str("status") != "rolled_back" {
		t.Fatal(resultOf(t, dir).Str("status"))
	}
}

func TestHelperDigestNotRetagged(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("NEW\n"), 0o644)
	job := composeJob(dir, "recreate", 30)
	job = job.Set("image_ref", "ghcr.io/x/app@sha256:dead")
	writeJob(t, dir, job)
	w := baseWorld(dir)
	w.Run = func([]string, string) int { return 0 }
	w.Healthy = func(string, int) (bool, string) { return false, "bad" }
	w.Tag = func(string, string, string) error { t.Fatal("digest ref was re-tagged"); return nil }
	_ = w.RunJob()
}

func TestHelperWindowZeroStaysZero(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("Y\n"), 0o644)
	writeJob(t, dir, composeJob(dir, "recreate", 0))
	got := -1
	w := baseWorld(dir)
	w.Run = func([]string, string) int { return 0 }
	w.Healthy = func(_ string, window int) (bool, string) {
		got = window
		return true, "Web UI answers"
	}
	if w.RunJob() != 0 || got != 0 {
		t.Fatalf("exit/window %d", got)
	}
}

func TestHelperPruneRemoves(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("Y\n"), 0o644)
	job := composeJob(dir, "update", 30)
	job = job.Set("prune_old_image", true)
	writeJob(t, dir, job)
	var removed string
	w := baseWorld(dir)
	w.Run = func([]string, string) int { return 0 }
	w.Healthy = func(string, int) (bool, string) { return true, "Web UI answers" }
	w.ImageOf = func(string) string { return "sha256:newimage0123456789" }
	w.RemoveImage = func(id string) error { removed = id; return nil }
	if w.RunJob() != 0 {
		t.Fatal("exit")
	}
	if removed != "sha256:0123456789abcdef" {
		t.Fatal(removed)
	}
	res := resultOf(t, dir)
	if !strings.Contains(res.Str("log"), "Removed old image sha256:0123456789a") {
		t.Fatal(res.Str("log"))
	}
	if res.Str("status") != "success" || res.Str("message") != "Updated" {
		t.Fatal(res.Str("status"), res.Str("message"))
	}
}

func TestRecoverInterruptedKeepsHealthy(t *testing.T) {
	dir := t.TempDir()
	writeJob(t, dir, composeJob(dir, "update", 30))
	os.WriteFile(ProgressPath(dir), []byte(`{"started": 1}`), 0o644)
	w := baseWorld(dir)
	w.Exists = func(name string) bool { return name == "app" }
	w.Start = func(string) error { return nil }
	w.Healthy = func(string, int) (bool, string) { return true, "Web UI answers" }
	if w.RunJob() != 0 {
		t.Fatal("exit")
	}
	res := resultOf(t, dir)
	if res.Str("status") != "success" || res.Str("message") != "Completed after an interruption" {
		t.Fatal(res.Str("status"), res.Str("message"))
	}
}

func TestRecoverMissing(t *testing.T) {
	dir := t.TempDir()
	writeJob(t, dir, composeJob(dir, "update", 30))
	os.WriteFile(ProgressPath(dir), []byte(`{"started": 1}`), 0o644)
	w := baseWorld(dir)
	w.Exists = func(string) bool { return false }
	w.RunJob()
	res := resultOf(t, dir)
	if res.Str("status") != "failed" || res.Str("message") != "Interrupted and no AppManager container could be found" {
		t.Fatal(res.Str("status"), res.Str("message"))
	}
}

func TestRunModeNilCreateIsNotSuccess(t *testing.T) {
	dir := t.TempDir()
	job := composeJob(dir, "recreate", 30)
	job = job.Set("run_body", map[string]any{"Image": "ghcr.io/x/app:1"})
	writeJob(t, dir, job)
	w := baseWorld(dir)
	w.Stop = func(string) error { return nil }
	w.Rename = func(string, string) error { return nil }
	w.Start = func(string) error { return nil }
	w.Healthy = func(string, int) (bool, string) { return true, "Web UI answers" }
	if w.RunJob() != 1 {
		t.Fatal("nil Create must not succeed")
	}
	res := resultOf(t, dir)
	if res.Str("status") == "success" || !strings.Contains(res.Str("message"), "docker create is not available") {
		t.Fatal(res.Str("status"), res.Str("message"))
	}
}

func TestRunModeDBRestore(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, DBBakFile), []byte("OLDDB"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "appmanager.db"), []byte("NEWDB"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "appmanager.db-wal"), []byte("w"), 0o644)
	job := composeJob(dir, "recreate", 30)
	job = job.Set("run_body", map[string]any{"Image": "x"})
	writeJob(t, dir, job)
	h := 0
	w := baseWorld(dir)
	w.Create = func(string, map[string]any, map[string]map[string]any) (string, error) { return "cid", nil }
	w.Stop = func(string) error { return nil }
	w.Rename = func(string, string) error { return nil }
	w.Start = func(string) error { return nil }
	w.Remove = func(string, bool) error { return nil }
	w.Healthy = func(string, int) (bool, string) {
		h++
		if h < 3 {
			return false, "bad"
		}
		return true, "Web UI answers"
	}
	if w.RunJob() != 1 {
		t.Fatal("exit")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "appmanager.db"))
	if string(b) != "OLDDB" {
		t.Fatalf("db %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "appmanager.db-wal")); !os.IsNotExist(err) {
		t.Fatal("wal left")
	}
	res := resultOf(t, dir)
	if res.Str("status") != "rolled_back" || !strings.Contains(res.Str("log"), "database restored") {
		t.Fatal(res.Str("status"), res.Str("log"))
	}
}

func TestFinishRetriesWhenNotRunning(t *testing.T) {
	dir := t.TempDir()
	writeJob(t, dir, composeJob(dir, "update", 30))
	os.WriteFile(ProgressPath(dir), []byte(`{"started":1}`), 0o644)
	calls := 0
	starts := 0
	w := baseWorld(dir)
	w.Exists = func(string) bool { return true }
	w.Running = func(string) bool { calls++; return calls >= 2 }
	w.Start = func(string) error { starts++; return nil }
	if w.Finish() != 0 || starts != 1 {
		t.Fatalf("finish starts=%d calls=%d", starts, calls)
	}
	if _, err := os.Stat(JobPath(dir)); !os.IsNotExist(err) {
		t.Fatal("job kept after confirmed running")
	}
	if _, err := os.Stat(ProgressPath(dir)); !os.IsNotExist(err) {
		t.Fatal("progress kept")
	}

	writeJob(t, dir, composeJob(dir, "update", 30))
	w.Running = func(string) bool { return false }
	if w.Finish() != 1 {
		t.Fatal("down container should keep the job")
	}
	if _, err := os.Stat(JobPath(dir)); err != nil {
		t.Fatal("job deleted while not running")
	}
}

func TestWaitHealthyNeedsThreeProbes(t *testing.T) {
	now := time.Unix(0, 0)
	probes := 0
	ok, reason := WaitHealthy(30, func() time.Time { return now }, func(d time.Duration) { now = now.Add(d) }, func() (ProbeView, error) {
		probes++
		return ProbeView{Status: "running", Probe: 0}, nil
	})
	if !ok || reason != "Web UI answers" || probes != 3 {
		t.Fatalf("ok=%v %s probes=%d", ok, reason, probes)
	}
	now = time.Unix(0, 0)
	ok, reason = WaitHealthy(30, func() time.Time { return now }, func(d time.Duration) { now = now.Add(d) }, func() (ProbeView, error) {
		return ProbeView{Status: "running", Health: "unhealthy"}, nil
	})
	if ok || reason != "Healthcheck reports unhealthy" {
		t.Fatalf("%v %s", ok, reason)
	}
}

func TestCollectHistoryFailRestoresResult(t *testing.T) {
	dir := t.TempDir()
	body := `{"container":"c","status":"success","message":"Updated"}`
	os.WriteFile(ResultPath(dir), []byte(body), 0o644)
	n := 0
	c := &Collector{DataDir: dir, History: func(string, string, string, string, string, string, string) (int64, error) {
		n++
		if n == 1 {
			return 0, fmt.Errorf("db busy")
		}
		return 1, nil
	}}
	c.Collect()
	if _, err := os.Stat(ResultPath(dir)); err != nil {
		t.Fatal("result was dropped after a failed history write")
	}
	c.Collect()
	if n != 2 {
		t.Fatalf("retries %d", n)
	}
	if _, err := os.Stat(ResultPath(dir)); !os.IsNotExist(err) {
		t.Fatal("result left after success")
	}
}

func TestTriggerRefusesLiveJobAndAbandonsDead(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(dir, 0o755)
	writeJob(t, dir, jsonx.Ordered{{Key: "container", Val: "app"}, {Key: "title", Val: "T"}, {Key: "started", Val: int(time.Now().Unix())}})
	err := Trigger(context.Background(), Request{
		DataDir: dir, Now: time.Now(),
		Mounts:  []Mount{{Type: "bind", Source: "/h", Destination: dir}},
		Running: func() bool { return true },
		Run:     func(context.Context, Spec) error { t.Fatal("ran"); return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(JobPath(dir)); statErr != nil {
		t.Fatal("live job was removed")
	}
	abandoned := ""
	err = Trigger(context.Background(), Request{
		DataDir: dir, Now: time.Now(),
		Mounts:  []Mount{{Type: "bind", Source: "/h", Destination: dir}},
		Running: func() bool { return false },
		OnAbandon: func(container, title, _, _, _ string) error {
			abandoned = container + "/" + title
			return nil
		},
		Run: func(context.Context, Spec) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if abandoned != "app/T" {
		t.Fatal(abandoned)
	}
}

func TestHelperRetagFailUnchangedDoesNotUp(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("OLD\n"), 0o644)
	writeJob(t, dir, composeJob(dir, "update", 30))
	ups := 0
	w := baseWorld(dir)
	w.Run = func(cmd []string, _ string) int {
		if strings.Contains(strings.Join(cmd, " "), " up ") {
			ups++
		}
		return 0
	}
	w.Healthy = func(string, int) (bool, string) { return false, "bad" }
	w.Tag = func(string, string, string) error { return fmt.Errorf("denied") }
	if w.RunJob() != 1 {
		t.Fatal("exit")
	}
	if ups != 1 {
		t.Fatalf("second up ran, ups=%d", ups)
	}
	msg := resultOf(t, dir).Str("message")
	if resultOf(t, dir).Str("status") != "failed" || !strings.Contains(msg, "Cannot restore previous image") {
		t.Fatal(resultOf(t, dir).Str("status"), msg)
	}
}

func TestHelperDigestUnchangedDoesNotUp(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("OLD\n"), 0o644)
	job := composeJob(dir, "recreate", 30)
	job = job.Set("image_ref", "ghcr.io/x/app@sha256:dead")
	writeJob(t, dir, job)
	ups := 0
	w := baseWorld(dir)
	w.Run = func(cmd []string, _ string) int {
		if strings.Contains(strings.Join(cmd, " "), " up ") {
			ups++
		}
		return 0
	}
	w.Healthy = func(string, int) (bool, string) { return false, "bad" }
	w.Tag = func(string, string, string) error { t.Fatal("digest tagged"); return nil }
	if w.RunJob() != 1 || ups != 1 {
		t.Fatalf("ups %d", ups)
	}
	if !strings.Contains(resultOf(t, dir).Str("message"), "pinned by digest") {
		t.Fatal(resultOf(t, dir).Str("message"))
	}
}

func TestHelperComposeProjectFlag(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("Y\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "stack.env"), []byte("A=1\n"), 0o644)
	job := composeJob(dir, "update", 30)
	job = job.Set("compose_project", "portainer")
	writeJob(t, dir, job)
	var cmd string
	w := baseWorld(dir)
	w.Run = func(c []string, _ string) int {
		cmd = strings.Join(c, " ")
		return 1
	}
	w.RunJob()
	if !strings.Contains(cmd, "-p portainer") || !strings.Contains(cmd, "--env-file "+filepath.Join(dir, "stack.env")) {
		t.Fatal(cmd)
	}
}
