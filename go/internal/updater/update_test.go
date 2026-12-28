package updater

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/backup"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/selfupdate"
	"github.com/boystyle2010/appmanager-pro/go/internal/snapshot"
)

func TestLogPhrasesMatchPythonSource(t *testing.T) {
	py := string(mustRead(t, "../../../app/core/updater.py"))
	run := string(mustRead(t, "../../../app/core/run_manager.py"))
	for _, s := range []string{
		"This app is already being updated. Please wait for it to finish.",
		"No accessible docker-compose.yml found for this container.",
		"Image tag uses an env variable; please edit compose manually.",
		"Could not locate service image in docker-compose.yml",
		"==> Switching release channel: ",
		"==> Switching image version: ",
		"==> [NOTE] ",
		"==> Backup created: ",
		"==> Updated compose image: ",
		"==> Updating ",
		"==> Compose file: ",
		"==> Backing up image + docker-compose.yml and config files (",
		" — archive ",
		"    Included: ",
		"    Skipped mount: ",
		"    Skipped: ",
		"more skipped item(s)",
		"continuing without data backup",
		"(a failed update still restores docker-compose.yml and the previous image).",
		"docker compose pull failed (exit ",
		"docker-compose.yml restored (nothing else was changed).",
		"==> Checking the new container for ",
		"Healthcheck is healthy",
		"Healthcheck reports unhealthy",
		"Container keeps restarting (count=",
		"Container finished with exit code 0",
		"Container exited with code ",
		"Running after ",
		"healthcheck has not reported yet",
		"Status after ",
		"New version is unhealthy. Rolling back to the previous version (app data is kept)...",
		"docker-compose.yml restored to the previous working version.",
		"Cannot re-tag previous image: ",
		"Cannot restore previous image: ",
		"Previous image is unknown",
		"Previous image ",
		" re-tagged as ",
		"Rollback up failed (exit ",
		"Previous version is running with the current app data (nothing was restored).",
		"Previous version does not start with the current data: ",
		"Restoring the app configuration backed up before the update (",
		"Configuration restore failed: ",
		"configuration restore failed",
		"Previous version is not healthy either: ",
		"Rolled back: the previous version is running again.",
		"Update failed (",
		"); previous version restored",
		"rolled back to ",
		"Rollback failed: ",
		"Refreshing update status...",
		"Container status: ",
		"updated successfully (",
		"Container status after update: ",
		"Check Live Logs.",
		"Status is ",
		"Detected self-update for ",
		"Detected self-update of ",
		"Launching detached helper container to pull & recreate...",
		"Self-update failed: ",
		"docker run container, recreated with the same settings",
		"Backing up image + container settings and config files (",
		"continuing without backup",
		"The previous container does not start with the current config files",
		"Recreated (docker run)",
		"Already up to date",
		"previous container restored",
		"Rolled back: the previous container is running again.",
		"Switching image: ",
		"Pinned tag: ",
		"Cannot collect diagnostics: ",
		"--- Container state: status=",
		"--- Healthcheck exit ",
		"--- Last ",
		" log lines of ",
		"(empty)",
		"(no output)",
		"Old image ",
		" kept: still used by ",
		"Removed unused old image ",
		"Image is pinned by digest; cannot retag",
	} {
		if !strings.Contains(py, s) {
			t.Errorf("phrase missing from updater.py:\n%s", s)
		}
	}
	hint := "[HINT] The registry refused access: this image needs a login. Run `docker login <registry>` on the " +
		"host and mount its credentials into AppManager (e.g. /root/.docker/config.json:/root/.docker/config.json:ro).\n"
	if AuthHint != hint || !strings.Contains(run, "The registry refused access") || !strings.Contains(run, "config.json:ro).") {
		t.Fatal("AUTH_HINT bytes differ from run_manager.py")
	}
	for _, s := range []string{
		"This container is not a docker run container managed by AppManager",
		"The container was started with --rm",
		"The container already runs this image; nothing to do.",
		"until the new container works",
		"Container created (it was stopped before, so it is left stopped)",
		"(volumes and data kept)",
		"shares this container's network",
		"is linked to this container (--link)",
		"Automatic rollback is disabled",
		"Rolling back to the previous container",
		"Previous container: ",
		"Cannot stop / rename the container: ",
		"Cannot create/start the new container: ",
		"the new container is running; removed the leftover",
		"restored the previous container from ",
		"could not recover ",
		"Container recreated from the saved settings",
		"Previous container started again",
		"Restored container did not start: ",
		"Cannot restore the previous container: ",
		"using the image already on this host",
	} {
		if !strings.Contains(run, s) {
			t.Errorf("phrase missing from run_manager.py:\n%s", s)
		}
	}
	bak := string(mustRead(t, "../../../app/core/app_backup.py"))
	for _, s := range []string{
		"Image and container settings already match the backup.",
		"Container settings differ from the backup; recreating with the backed-up settings",
		"and container settings restored.",
	} {
		if !strings.Contains(bak, s) {
			t.Errorf("phrase missing from app_backup.py:\n%s", s)
		}
	}
}

func TestJudgeFinalVersionHealthLimit(t *testing.T) {
	if ok, reason, decided := Judge(Probe{Health: "unhealthy"}, 0); !decided || ok || reason != "Healthcheck reports unhealthy" {
		t.Fatalf("%v %s", ok, reason)
	}
	if ok, reason, decided := Judge(Probe{Restarting: true, RestartCount: 4}, 1); !decided || ok || reason != "Container keeps restarting (count=4)" {
		t.Fatalf("%s", reason)
	}
	if ok, reason, decided := Judge(Probe{Status: "exited", ExitCode: 0}, 0); !decided || !ok || reason != "Container finished with exit code 0" {
		t.Fatalf("%v %s", ok, reason)
	}
	if ok, reason, decided := Judge(Probe{Status: "dead", ExitCode: 2}, 0); !decided || ok || reason != "Container exited with code 2" {
		t.Fatalf("%s", reason)
	}
	if _, _, decided := Judge(Probe{Status: "running"}, 0); decided {
		t.Fatal("running with no health must wait")
	}
	ns := 1_000_000_000.0
	if HealthLimit(map[string]any{"Interval": 30 * ns, "Retries": 3.0}) != 125 {
		t.Fatal(HealthLimit(map[string]any{"Interval": 30 * ns, "Retries": 3.0}))
	}
	if got := HealthLimit(map[string]any{"Interval": 5 * ns, "StartPeriod": 10 * ns, "Retries": 1.0}); got != 25 {
		t.Fatal(got)
	}
	// FIX-22: Retries 0 là giá trị hợp lệ (hỏng ngay lần đầu). Python coi 0 là thiếu (`or 3`) → 25.
	if got := HealthLimit(map[string]any{"Interval": 5 * ns, "Retries": 0.0}); got != 10 {
		t.Fatalf("retries 0: got %d want 10", got)
	}
	if got := HealthLimit(map[string]any{"Interval": 5 * ns}); got != 25 {
		t.Fatalf("missing retries: got %d want 25", got)
	}
	if FinalVersion("beta", "1.2.3", "beta") != "1.2.3" || FinalVersion("1.4.0", "9.9.9", "") != "1.4.0" || FinalVersion("", "1.0", "") != "1.0" {
		t.Fatal(FinalVersion("beta", "1.2.3", "beta"), FinalVersion("1.4.0", "9.9.9", ""), FinalVersion("", "1.0", ""))
	}
	repo, tag := SplitImageRef("ghcr.io/a/b:1.2")
	if repo != "ghcr.io/a/b" || tag != "1.2" {
		t.Fatal(repo, tag)
	}
	if a, b := SplitImageRef("ex/app@sha256:abc"); a != "" || b != "" {
		t.Fatal(a, b)
	}
}

func TestBumpKeepsEveryOtherByte(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "docker-compose.yml")
	orig := "# keep me\nservices:\n  app:\n    image: ex/app:1.0\n"
	if err := os.WriteFile(path, []byte(orig), 0o666); err != nil {
		t.Fatal(err)
	}
	br := bumpComposeTag(path, "app", "myapp", "ex/app:1.0", "1.2")
	if br.err != "" || !br.changed || br.newImg != "ex/app:1.2" {
		t.Fatal(br)
	}
	got, _ := os.ReadFile(path)
	bak, _ := os.ReadFile(path + ".bak")
	if string(bak) != orig {
		t.Fatalf("bak %q", bak)
	}
	if !strings.Contains(string(got), "# keep me\n") || !strings.Contains(string(got), "image: ex/app:1.2") || strings.Contains(string(got), "image: ex/app:1.0") {
		t.Fatalf("edited file changed more than the image line:\n%s", got)
	}
	same := bumpComposeTag(path, "app", "myapp", "ex/app:1.2", "1.2")
	if same.changed || same.err != "" {
		t.Fatal(same)
	}
	bad := filepath.Join(dir, "env.yml")
	os.WriteFile(bad, []byte("services:\n  app:\n    image: ex/app:${TAG}\n"), 0o666)
	env := bumpComposeTag(bad, "app", "myapp", "ex/app:1", "2")
	if env.err != "Image tag uses an env variable; please edit compose manually." {
		t.Fatal(env.err)
	}
	miss := bumpComposeTag(path, "nope", "other", "no/such:1", "2")
	if miss.err != "Could not locate service image in docker-compose.yml" {
		t.Fatal(miss.err)
	}
}

func TestUpdateSuccessLogMatchesPython(t *testing.T) {
	u, app, path := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	u.DB.SetSetting("prune_old_images", "false")
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Probe = func(context.Context, string) (Probe, error) {
		return Probe{ID: "abc", Status: "running", Health: "healthy"}, nil
	}
	u.Run = func(_ context.Context, cmd []string, _ string, log func(string)) int {
		if strings.Contains(strings.Join(cmd, " "), " up ") {
			app.Ordered = app.Ordered.Set("version", "1.2")
		}
		log("done\n")
		return 0
	}
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if !okOf(res) || res.Str("to_version") != "1.2" || res.Str("from_version") != "1.0" {
		t.Fatal(res)
	}
	want := "" +
		"==> Updating My App (myapp)\n" +
		"==> Compose file: " + path + "\n\n" +
		"$ docker compose -f " + path + " pull app\n" +
		"done\n" +
		"\n$ docker compose -f " + path + " up -d app\n" +
		"done\n" +
		"\n==> Checking the new container for 25s...\n" +
		"==> Healthcheck is healthy\n" +
		"==> Refreshing update status...\n" +
		"\n✅ My App updated successfully (1.0 -> 1.2)!\n"
	if got := historyLog(t, u.DB); got != want {
		t.Fatalf("log bytes differ\nGOT:\n%s\nWANT:\n%s", got, want)
	}
	h := historyRow(t, u.DB)
	if h.status != "success" || h.msg != "Container status: running" || h.from != "1.0" || h.to != "1.2" {
		t.Fatal(h)
	}
}

func TestPullFailureRestoresComposeAndLog(t *testing.T) {
	u, app, path := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	app.Ordered = app.Ordered.Set("target_tag", "1.2")
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Run = func(context.Context, []string, string, func(string)) int { return 7 }
	before, _ := os.ReadFile(path)
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if okOf(res) || res.Str("error") != "Pull failed (exit 7)" {
		t.Fatal(res)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatalf("compose not restored:\n%s", after)
	}
	log := historyLog(t, u.DB)
	for _, s := range []string{
		"==> Backup created: " + path + ".bak\n",
		"==> Updated compose image: ex/app:1.0 -> ex/app:1.2\n\n",
		"==> docker-compose.yml restored (nothing else was changed).\n",
		"\n[ERROR] docker compose pull failed (exit 7).\n",
	} {
		if !strings.Contains(log, s) {
			t.Errorf("missing %q\nLOG:\n%s", s, log)
		}
	}
	if h := historyRow(t, u.DB); h.status != "failed" || h.msg != "Pull exit 7" {
		t.Fatal(h)
	}
}

func TestRollbackTier1Log(t *testing.T) {
	u, app, path := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	u.DB.SetSetting("prune_old_images", "false")
	app.Ordered = app.Ordered.Set("image_id", "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	calls := 0
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Probe = func(context.Context, string) (Probe, error) {
		calls++
		if calls == 1 {
			return Probe{ID: "old", Status: "running", Health: "healthy"}, nil
		}
		if calls == 2 {
			return Probe{ID: "new", Status: "running", Health: "unhealthy"}, nil
		}
		return Probe{ID: "old2", Status: "running", Health: "healthy"}, nil
	}
	u.Diag = func(context.Context, string) string {
		return "\n--- Container state: status=running exit_code=1 restarts=0 error=-\n--- Last 60 log lines of myapp:\nboom\n"
	}
	u.Retag = func(context.Context, string, string) string { return "" }
	u.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if okOf(res) || res.Str("error") != "Update failed (Healthcheck reports unhealthy); rolled back to 1.0" {
		t.Fatal(res)
	}
	wantTail := "" +
		"==> Healthcheck reports unhealthy\n" +
		"\n--- Container state: status=running exit_code=1 restarts=0 error=-\n--- Last 60 log lines of myapp:\nboom\n" +
		"\n==> New version is unhealthy. Rolling back to the previous version (app data is kept)...\n" +
		"==> Previous image sha256:aaaaaaaaaaaa re-tagged as ex/app:1.0\n" +
		"$ docker compose -f " + path + " up -d --force-recreate --no-deps app\n" +
		"==> Previous version is running with the current app data (nothing was restored).\n" +
		"\n↩️ Rolled back: the previous version is running again.\n"
	log := historyLog(t, u.DB)
	if !strings.HasSuffix(log, wantTail) {
		t.Fatalf("rollback log tail differs\nGOT:\n%s\nWANT TAIL:\n%s", log, wantTail)
	}
	if h := historyRow(t, u.DB); h.status != "rolled_back" || h.msg != "Update failed (Healthcheck reports unhealthy); previous version restored" {
		t.Fatal(h)
	}
}

func TestAutoRollbackOffLeavesFailure(t *testing.T) {
	u, app, _ := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	u.DB.SetSetting("auto_rollback", "false")
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Probe = func(context.Context, string) (Probe, error) {
		return Probe{ID: "n", Status: "running", Health: "unhealthy"}, nil
	}
	u.Diag = func(context.Context, string) string {
		return "\n--- Container state: status=running exit_code=1 restarts=1 error=-\n--- Last 60 log lines of myapp:\n(empty)\n"
	}
	u.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if okOf(res) || res.Str("error") != "Status is running" {
		t.Fatal(res)
	}
	log := historyLog(t, u.DB)
	if strings.Contains(log, "Rolling back") {
		t.Fatal("rolled back despite auto_rollback=false")
	}
	if !strings.Contains(log, "\n⚠️ Container status after update: running. Check Live Logs.\n") {
		t.Fatal(log)
	}
	if h := historyRow(t, u.DB); h.status != "failed" || h.msg != "Healthcheck reports unhealthy (status: running)" {
		t.Fatal(h)
	}
}

func TestHealthcheckWaitExtendsAndRestartLoop(t *testing.T) {
	u, app, _ := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	u.DB.SetSetting("health_wait_seconds", "10")
	u.DB.SetSetting("auto_rollback", "false")
	n := 0
	var slept []time.Duration
	u.Sleep = func(d time.Duration) { slept = append(slept, d) }
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Probe = func(context.Context, string) (Probe, error) {
		n++
		if n == 1 {
			return Probe{ID: "a", Status: "running"}, nil
		}
		if n == 2 {
			return Probe{ID: "b", Status: "running", Health: "starting", HCLimit: 40}, nil
		}
		return Probe{ID: "b", Status: "running", Health: "healthy"}, nil
	}
	u.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if !okOf(res) {
		t.Fatal(res)
	}
	if len(slept) != 1 || slept[0] != 3*time.Second {
		t.Fatalf("sleeps %v", slept)
	}
	if !strings.Contains(historyLog(t, u.DB), "==> Checking the new container for 10s...\n==> Healthcheck is healthy\n") {
		t.Fatal(historyLog(t, u.DB))
	}

	u2, app2, _ := newUpdater(t)
	u2.DB.SetSetting("backup_before_update", "false")
	u2.DB.SetSetting("auto_rollback", "false")
	u2.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app2, docker.Obj{}, nil }
	u2.Probe = func(context.Context, string) (Probe, error) {
		return Probe{ID: "z", Status: "restarting", Restarting: true, RestartCount: 3}, nil
	}
	u2.Diag = func(context.Context, string) string {
		return "\n--- Container state: status=restarting exit_code=1 restarts=3 error=-\n--- Last 60 log lines of myapp:\n(empty)\n"
	}
	u2.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	res = u2.Update(context.Background(), "myapp", "manual", "", nil)
	if okOf(res) {
		t.Fatal("restart loop must fail")
	}
	if !strings.Contains(historyLog(t, u2.DB), "==> Container keeps restarting (count=3)\n") {
		t.Fatal(historyLog(t, u2.DB))
	}
}

func TestLockRejectsSecondUpdate(t *testing.T) {
	u, app, _ := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Probe = func(context.Context, string) (Probe, error) {
		return Probe{ID: "a", Status: "running", Health: "healthy"}, nil
	}
	started := make(chan struct{})
	release := make(chan struct{})
	u.Run = func(_ context.Context, cmd []string, _ string, log func(string)) int {
		if strings.Contains(strings.Join(cmd, " "), " pull") {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
		}
		log("done\n")
		return 0
	}
	done := make(chan jsonx.Ordered, 1)
	go func() { done <- u.Update(context.Background(), "myapp", "manual", "", nil) }()
	<-started
	res := u.Update(context.Background(), "myapp", "auto", "", nil)
	close(release)
	<-done
	if okOf(res) || res.Str("error") != "This app is already being updated. Please wait for it to finish." {
		t.Fatal(res)
	}
}

func TestCrashLogIsNotDoubled(t *testing.T) {
	u, app, _ := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	n := 0
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) {
		n++
		if n > 1 {
			panic("boom")
		}
		return app, docker.Obj{}, nil
	}
	u.Probe = func(context.Context, string) (Probe, error) {
		return Probe{ID: "a", Status: "running", Health: "healthy"}, nil
	}
	u.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if okOf(res) || res.Str("error") != "Unexpected error: boom" {
		t.Fatal(res)
	}
	log := historyLog(t, u.DB)
	if strings.Count(log, "[ERROR] Unexpected error: boom") != 1 {
		t.Fatalf("FIX-21: error line count = %d\n%s", strings.Count(log, "[ERROR] Unexpected error: boom"), log)
	}
}

func TestBadBackupNumbersResetTogether(t *testing.T) {
	u, _, _ := newUpdater(t)
	u.DB.SetSetting("backup_max_mb", "nope")
	u.DB.SetSetting("backup_keep", "1")
	u.DB.SetSetting("backup_file_max_mb", "9")
	a, b, c := u.backupLimits()
	if a != 2048 || b != 3 || c != 50 {
		t.Fatalf("%d %d %d", a, b, c)
	}
	u.DB.SetSetting("backup_max_mb", "10")
	u.DB.SetSetting("backup_keep", "2")
	u.DB.SetSetting("backup_file_max_mb", " 4 ")
	a, b, c = u.backupLimits()
	if a != 10 || b != 2 || c != 4 {
		t.Fatalf("%d %d %d", a, b, c)
	}
}

func TestChannelSwitchLine(t *testing.T) {
	u, app, path := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	u.DB.SetSetting("auto_rollback", "false")
	app.Ordered = append(app.Ordered,
		jsonx.KV{Key: "image_tag", Val: "1.0"},
		jsonx.KV{Key: "channels", Val: []any{jsonx.Ordered{{Key: "tag", Val: "beta"}, {Key: "version", Val: "2.0.0"}}}},
	)
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Probe = func(context.Context, string) (Probe, error) {
		return Probe{ID: "a", Status: "running", Health: "healthy"}, nil
	}
	u.Run = func(_ context.Context, _ []string, _ string, log func(string)) int {
		log("done\n")
		return 0
	}
	res := u.Update(context.Background(), "myapp", "manual", "beta", nil)
	if !okOf(res) || res.Str("from_version") != "1.0" {
		t.Fatal(res)
	}
	log := historyLog(t, u.DB)
	if !strings.HasPrefix(log, "==> Switching release channel: 1.0 -> beta\n==> Backup created: "+path+".bak\n==> Updated compose image: ex/app:1.0 -> ex/app:beta\n\n") {
		t.Fatal(log)
	}
	body, _ := os.ReadFile(path)
	if !strings.Contains(string(body), "image: ex/app:beta") || !strings.Contains(string(body), "# keep me\n") {
		t.Fatalf("compose:\n%s", body)
	}
}

func TestRollbackTier2RestoresConfig(t *testing.T) {
	u, app, path := newUpdater(t)
	u.DB.SetSetting("prune_old_images", "false")
	src := filepath.Join(filepath.Dir(path), "AppData", "myapp")
	if err := os.MkdirAll(src, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.conf"), []byte("secret"), 0o666); err != nil {
		t.Fatal(err)
	}
	app.Ordered = app.Ordered.Set("appdata_path", src)
	n := 0
	restored := ""
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Probe = func(context.Context, string) (Probe, error) {
		n++
		if n < 4 {
			return Probe{ID: "bad", Status: "running", Health: "unhealthy"}, nil
		}
		return Probe{ID: "ok", Status: "running", Health: "healthy"}, nil
	}
	u.Diag = func(context.Context, string) string {
		return "\n--- Container state: status=running exit_code=1 restarts=0 error=-\n--- Last 60 log lines of myapp:\n(empty)\n"
	}
	u.Retag = func(context.Context, string, string) string { return "" }
	u.RestoreFn = func(_ context.Context, _, file string) any {
		restored = file
		return map[string]any{"ok": true, "message": "Config files restored from " + file + "."}
	}
	u.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if okOf(res) || !strings.Contains(res.Str("error"), "rolled back to 1.0") {
		t.Fatal(res)
	}
	if restored == "" {
		t.Fatal("tier 2 did not restore the backup")
	}
	log := historyLog(t, u.DB)
	for _, s := range []string{
		"==> Previous version does not start with the current data: Healthcheck reports unhealthy\n",
		"==> Restoring the app configuration backed up before the update (" + restored + ")...\n",
		"==> Config files restored from " + restored + ".\n",
		"\n↩️ Rolled back: the previous version is running again.\n",
	} {
		if !strings.Contains(log, s) {
			t.Errorf("missing %q\n%s", s, log)
		}
	}
	if strings.Contains(log, "not healthy either") {
		t.Fatal(log)
	}
}

func TestNeedsLoginPhrases(t *testing.T) {
	if !NeedsLogin("Error: pull access denied for x") || NeedsLogin("pulled ok") {
		t.Fatal("needs_login")
	}
}

type hist struct{ status, msg, from, to string }

func newUpdater(t *testing.T) (*Service, *apps.App, string) {
	t.Helper()
	root := t.TempDir()
	data := filepath.Join(root, "data")
	d, err := db.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "docker-compose.yml")
	if err := os.WriteFile(path, []byte("# keep me\nservices:\n  app:\n    image: ex/app:1.0\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	app := &apps.App{Name: "myapp", Title: "My App", Status: "running", ComposePath: path, Ordered: jsonx.Ordered{
		{Key: "name", Val: "myapp"}, {Key: "title", Val: "My App"}, {Key: "status", Val: "running"},
		{Key: "manage", Val: "compose"}, {Key: "compose_path", Val: path}, {Key: "service", Val: "app"},
		{Key: "version", Val: "1.0"}, {Key: "remote_version", Val: "1.2"}, {Key: "image", Val: "ex/app:1.0"},
		{Key: "is_self", Val: false}, {Key: "can_update", Val: true},
	}}
	u := New(d, nil, nil, backup.New(data, filepath.Join(root, "AppData"), nil), snapshot.New(data), data)
	u.Sleep = func(time.Duration) {}
	u.Now = func() time.Time { return time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC) }
	return u, app, path
}

func historyLog(t *testing.T, d *db.DB) string {
	t.Helper()
	h := historyRow(t, d)
	row, err := d.UpdateLog(h.id)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	return row.Str("log")
}

type histRow struct {
	id          int64
	status, msg string
	from, to    string
}

func historyRow(t *testing.T, d *db.DB) histRow {
	t.Helper()
	rows, err := d.UpdateHistory(5)
	if err != nil || len(rows) == 0 {
		t.Fatal(err, rows)
	}
	r := rows[0]
	return histRow{id: r.Int("id"), status: r.Str("status"), msg: r.Str("message"), from: r.Str("from_version"), to: r.Str("to_version")}
}

func okOf(o jsonx.Ordered) bool {
	v, ok := o.Get("ok")
	return ok && v == true
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSelfUpdateDoesNotClobberHelperLog(t *testing.T) {
	u, app, _ := newUpdater(t)
	app.Ordered = app.Ordered.Set("is_self", true)
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) {
		return app, docker.Obj{}, nil
	}
	u.SelfTrigger = func(context.Context, selfupdate.Request) error {
		before, _ := u.DB.LastUpdateHistoryID()
		if err := u.DB.AddUpdateHistory("myapp", "My App", "1.0", "1.2", "manual", "success", "Updated"); err != nil {
			t.Fatal(err)
		}
		if err := u.DB.AttachUpdateLog("myapp", before, "LONG HELPER LOG"); err != nil {
			t.Fatal(err)
		}
		return nil
	}
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if !okOf(res) || !truthy(res, "self_update") {
		t.Fatal(res)
	}
	if got := historyLog(t, u.DB); got != "LONG HELPER LOG" {
		t.Fatalf("helper log overwritten: %q", got)
	}
}

// FIX-53: start_period dài hơn hai phút vẫn được chờ; lưu cấu hình thì dừng ở SaveMaxWait.
func TestLongStartPeriodIsWaitedFor(t *testing.T) {
	const ns = 1e9
	limit := HealthLimit(map[string]any{"Interval": 30 * ns, "StartPeriod": 240 * ns, "Retries": 3.0})
	if limit != 365 {
		t.Fatal(limit)
	}
	for maxWait, wantOK := range map[int]bool{HealthMaxWait: false, SaveMaxWait: true} {
		slept := 0
		u := &Service{}
		u.Sleep = func(d time.Duration) { slept += int(d.Seconds()) }
		u.Probe = func(context.Context, string) (Probe, error) {
			if slept >= 300 {
				return Probe{ID: "n", Status: "running", Health: "unhealthy", HCLimit: limit}, nil
			}
			return Probe{ID: "n", Status: "running", Health: "starting", HCLimit: limit}, nil
		}
		if ok, why := u.WaitHealthyMax(context.Background(), "x", nil, 25, nil, maxWait); ok != wantOK {
			t.Fatal(maxWait, ok, why, slept)
		}
	}
}
