package updater

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

func TestUpRemoveOrphansOnlyWithoutService(t *testing.T) {
	u, app, path := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	u.DB.SetSetting("prune_old_images", "false")
	app.Ordered = app.Ordered.Set("service", "")
	var cmds []string
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Probe = func(context.Context, string) (Probe, error) {
		return Probe{ID: "abc", Status: "running", Health: "healthy"}, nil
	}
	u.Run = func(_ context.Context, cmd []string, _ string, log func(string)) int {
		cmds = append(cmds, strings.Join(cmd, " "))
		log("done\n")
		return 0
	}
	if !okOf(u.Update(context.Background(), "myapp", "manual", "", nil)) {
		t.Fatal("update failed")
	}
	got := strings.Join(cmds, "\n")
	wantUp := "docker compose -f " + path + " up -d --remove-orphans"
	if !strings.Contains(got, wantUp) || strings.Contains(got, "--remove-orphans app") {
		t.Fatalf("FIX-24 whole file:\n%s", got)
	}
}

func TestRetagFailDoesNotRecreateSameTag(t *testing.T) {
	u, app, _ := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	u.DB.SetSetting("prune_old_images", "false")
	app.Ordered = app.Ordered.Set("image_id", "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Probe = func(context.Context, string) (Probe, error) {
		return Probe{ID: "n", Status: "running", Health: "unhealthy"}, nil
	}
	u.Diag = func(context.Context, string) string { return "\n--- Last 60 log lines of myapp:\n(empty)\n" }
	u.Retag = func(context.Context, string, string) string { return "daemon said no" }
	u.Run = func(_ context.Context, cmd []string, _ string, log func(string)) int {
		log("done\n")
		return 0
	}
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if okOf(res) || res.Str("error") != "Status is running" {
		t.Fatal(res)
	}
	log := historyLog(t, u.DB)
	if !strings.Contains(log, "[WARN] Cannot re-tag previous image: daemon said no\n") {
		t.Fatal(log)
	}
	if !strings.Contains(log, "\n[ERROR] Rollback failed: Cannot restore previous image: daemon said no\n") {
		t.Fatal(log)
	}
	if strings.Contains(log, "up -d --force-recreate") {
		t.Fatal(log)
	}
	if h := historyRow(t, u.DB); h.status != "failed" || !strings.Contains(h.msg, "rollback failed: Cannot restore previous image: daemon said no") {
		t.Fatal(h)
	}
}

func TestRetagFailDoesNotTrustDataBackup(t *testing.T) {
	u, app, _ := newUpdater(t)
	u.DB.SetSetting("prune_old_images", "false")
	u.Backup.Now = func() time.Time { return time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC) }
	app.Ordered = app.Ordered.Set("image_id", "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd")
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) {
		return app, docker.Obj{"Mounts": []any{}}, nil
	}
	u.Probe = func(context.Context, string) (Probe, error) {
		return Probe{ID: "n", Status: "running", Health: "unhealthy"}, nil
	}
	u.Diag = func(context.Context, string) string { return "\n--- Last 60 log lines of myapp:\n(empty)\n" }
	u.Retag = func(context.Context, string, string) string { return "daemon said no" }
	u.Run = func(context.Context, []string, string, func(string)) int { return 0 }
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if okOf(res) {
		t.Fatal(res)
	}
	log := historyLog(t, u.DB)
	if strings.Contains(log, "up -d --force-recreate") {
		t.Fatal("FIX-23: data backup must not make rollback `compose up` when the tag still points at the new image\n" + log)
	}
	if !strings.Contains(log, "Cannot restore previous image: daemon said no") {
		t.Fatal(log)
	}
}

func TestBumpErrorWritesHistory(t *testing.T) {
	u, app, path := newUpdater(t)
	os.WriteFile(path, []byte("services:\n  app:\n    image: ex/app:${TAG}\n"), 0o666)
	app.Ordered = app.Ordered.Set("target_tag", "2")
	app.Ordered = app.Ordered.Set("image", "ex/app:${TAG}")
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	want := "Image tag uses an env variable; please edit compose manually."
	if okOf(res) || res.Str("error") != want {
		t.Fatal(res)
	}
	h := historyRow(t, u.DB)
	if h.status != "failed" || h.msg != want {
		t.Fatalf("FIX-25 history: %+v", h)
	}
	if !strings.Contains(historyLog(t, u.DB), "[ERROR] "+want+"\n") {
		t.Fatal(historyLog(t, u.DB))
	}
}

func TestRetagFailStillRollsBackWhenComposeChanged(t *testing.T) {
	u, app, path := newUpdater(t)
	u.DB.SetSetting("backup_before_update", "false")
	u.DB.SetSetting("prune_old_images", "false")
	app.Ordered = app.Ordered.Set("image_id", "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc")
	app.Ordered = app.Ordered.Set("target_tag", "1.2")
	calls := 0
	u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
	u.Probe = func(context.Context, string) (Probe, error) {
		calls++
		if calls <= 2 {
			return Probe{ID: "n", Status: "running", Health: "unhealthy"}, nil
		}
		return Probe{ID: "old", Status: "running", Health: "healthy"}, nil
	}
	u.Diag = func(context.Context, string) string { return "\n--- Last 60 log lines of myapp:\n(empty)\n" }
	u.Retag = func(context.Context, string, string) string { return "tag failed" }
	sawUp := false
	u.Run = func(_ context.Context, cmd []string, _ string, log func(string)) int {
		if strings.Contains(strings.Join(cmd, " "), "up -d --force-recreate") {
			sawUp = true
		}
		log("done\n")
		return 0
	}
	res := u.Update(context.Background(), "myapp", "manual", "", nil)
	if !sawUp {
		t.Fatal("compose was restored to a different tag; rollback up should run")
	}
	if okOf(res) {
		t.Fatal(res)
	}
	_ = path
	if !strings.Contains(historyLog(t, u.DB), "[WARN] Cannot re-tag previous image: tag failed\n") {
		t.Fatal(historyLog(t, u.DB))
	}
}

// FIX-60: pull, up và rollback của một lần cập nhật dùng cùng một lệnh; file override mất giữa chừng → không chạy bằng một file.
func TestUpdateKeepsEveryComposeFile(t *testing.T) {
	for _, c := range []struct {
		name, gone string // xoá override ngay sau lệnh này
		wantCmds   int
		wantErr    string
	}{
		{"nothing disappears", "", 3, "rolled back"},
		{"during the pull", "pull", 1, "over.yml cannot be read"},
		{"after up", "up", 2, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, app, path := newUpdater(t)
			u.DB.SetSetting("backup_before_update", "false")
			u.DB.SetSetting("prune_old_images", "false")
			app.Ordered = app.Ordered.Set("image_id", "sha256:"+strings.Repeat("b", 64))
			over := filepath.Join(t.TempDir(), "over.yml")
			if err := os.WriteFile(over, []byte("services: {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			built := 0
			u.ComposeCmd = func(p, _ string) ([]string, error) {
				if built++; built > 1 { // danh sách app đã được đọc lại: dựng lại sẽ ra lệnh khác
					return []string{"docker", "compose", "-f", p}, nil
				}
				return []string{"docker", "compose", "-f", p, "-f", over}, nil
			}
			u.Lookup = func(context.Context, string) (*apps.App, docker.Obj, error) { return app, docker.Obj{}, nil }
			u.Retag = func(context.Context, string, string) string { return "" }
			u.Diag = func(context.Context, string) string { return "" }
			probes := 0
			u.Probe = func(context.Context, string) (Probe, error) {
				if probes++; probes < 3 {
					return Probe{ID: "n", Status: "running", Health: "unhealthy"}, nil
				}
				return Probe{ID: "n", Status: "running", Health: "healthy"}, nil
			}
			var cmds []string
			u.Run = func(_ context.Context, cmd []string, _ string, _ func(string)) int {
				cmds = append(cmds, strings.Join(cmd, " "))
				if c.gone != "" && strings.Contains(strings.Join(cmd, " ")+" ", " "+c.gone+" ") {
					_ = os.Remove(over)
				}
				return 0
			}
			res := u.Update(context.Background(), "myapp", "manual", "", nil)
			if okOf(res) || len(cmds) != c.wantCmds || !strings.Contains(res.Str("error"), c.wantErr) {
				t.Fatal(res, cmds)
			}
			for _, x := range cmds {
				if !strings.Contains(x, "-f "+path+" -f "+over) {
					t.Fatal(x)
				}
			}
			if c.gone == "up" && !strings.Contains(historyLog(t, u.DB), "Rollback was not started") {
				t.Fatal(historyLog(t, u.DB))
			}
		})
	}
}
