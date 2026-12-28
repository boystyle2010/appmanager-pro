package selfupdate

import (
	"os"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// FIX-44: helper bị chạy lại sau khi bị cắt — kết quả phải đúng với container đang chạy thật.
func TestInterruptedResultMatchesWhatRuns(t *testing.T) {
	for _, c := range []struct {
		name, mode, oldID, id, image, status string
		restored                             bool
	}{
		{"before anything changed", "update", "old", "old", "sha256:0123456789abcdef", "failed", true},
		{"job without id", "update", "", "old", "sha256:0123456789abcdef", "failed", true},
		{"new version runs", "update", "old", "new", "sha256:new", "success", false},
		{"cut during rollback", "update", "old", "new2", "sha256:0123456789abcdef", "rolled_back", false},
		{"compose edit not applied", "recreate", "old", "old", "sha256:0123456789abcdef", "failed", true},
		{"compose edit applied", "recreate", "old", "new", "sha256:0123456789abcdef", "success", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			job := composeJob(dir, c.mode, 30)
			writeJob(t, dir, job.Set("old_container_id", c.oldID))
			path := job.Str("compose_path")
			_ = os.WriteFile(path, []byte("EDITED\n"), 0o644)
			_ = os.WriteFile(ProgressPath(dir), []byte(`{"started": 1}`), 0o644)
			w := baseWorld(dir)
			w.Exists = func(n string) bool { return n == "app" }
			w.Start = func(string) error { return nil }
			w.Healthy = func(string, int) (bool, string) { return true, "Web UI answers" }
			w.IDOf = func(string) string { return c.id }
			w.ImageOf = func(string) string { return c.image }
			w.RunJob()
			if res := resultOf(t, dir); res.Str("status") != c.status {
				t.Fatal(res.Str("status"), res.Str("message"))
			}
			b, _ := os.ReadFile(path)
			if (string(b) == job.Str("compose_original")) != c.restored {
				t.Fatalf("compose %q", b)
			}
		})
	}
}

// FIX-54: cùng tên, cùng image nhưng không có dấu đúng ID → không phải của AppManager.
func TestRunModeClearsOnlyRecordedLeftover(t *testing.T) {
	for mark, mine := range map[string]bool{"": false, `{"name":"app-amp-old","id":"else"}`: false, `{"name":"app-amp-old","id":"id-app-amp-old"}`: true} {
		dir := t.TempDir()
		job := composeJob(dir, "recreate", 30)
		writeJob(t, dir, job.Set("run_body", map[string]any{"Image": "x"}))
		if mark != "" {
			_ = os.WriteFile(leftoverPath(dir), []byte(mark), 0o644)
		}
		var removed []string
		stopped := false
		w := baseWorld(dir)
		w.Exists = func(string) bool { return true }
		w.Running = func(n string) bool { return n == "app" }
		w.IDOf = func(n string) string { return "id-" + n }
		w.Stop = func(string) error { stopped = true; return nil }
		w.Remove = func(n string, _ bool) error { removed = append(removed, n); return nil }
		w.Create = func(string, map[string]any, map[string]map[string]any) (string, error) {
			if b, _ := os.ReadFile(leftoverPath(dir)); string(b) != `{"name":"app-amp-old","id":"id-app"}` {
				t.Errorf("the container that is renamed now is not recorded: %s", b)
			}
			return "n", nil
		}
		w.Healthy = func(string, int) (bool, string) { return true, "ok" }
		w.RunJob()
		status := resultOf(t, dir).Str("status")
		if mine != (status == "success") || mine != stopped || !mine && len(removed) != 0 {
			t.Fatal(mark, status, removed)
		}
		if _, err := os.Stat(leftoverPath(dir)); mine && err == nil {
			t.Fatal("record not cleared")
		}
	}
}

func TestInterruptedKeepsOldNameWithoutID(t *testing.T) {
	for _, id := range []string{"", "id-app-amp-old"} {
		dir := t.TempDir()
		job := composeJob(dir, "update", 30)
		writeJob(t, dir, job.Set("old_container_id", id))
		_ = os.WriteFile(ProgressPath(dir), []byte(`{"started": 1}`), 0o644)
		removed := 0
		w := baseWorld(dir)
		w.Exists = func(string) bool { return true }
		w.Start = func(string) error { return nil }
		w.Healthy = func(string, int) (bool, string) { return true, "ok" }
		w.IDOf = func(n string) string { return "id-" + n }
		w.ImageOf = func(string) string { return "sha256:brand-new" }
		w.Remove = func(string, bool) error { removed++; return nil }
		w.RunJob()
		if (removed == 1) != (id != "") {
			t.Fatal(id, removed)
		}
	}
}

// FIX-51: AppManager chạy từ nhiều file compose.
func TestComposeCmdOfSeveralFiles(t *testing.T) {
	base := []string{"docker", "compose", "-p", "x", "--project-directory", "/s", "-f", "/s/a.yml", "-f", "/t/b.yml"}
	r := Request{ComposePath: "/t/b.yml", ComposeCmd: base, ComposeFiles: []string{"/s/a.yml", "/t/b.yml"}, DataDir: t.TempDir()}
	js, _ := jsonx.Dumps(jobJSON(r, ""), jsonx.PyDefault)
	obj, _ := jsonx.Loads([]byte(js))
	if got := strings.Join(composeCmd(obj.(jsonx.Ordered), r.ComposePath, "pull"), " "); got != strings.Join(base, " ")+" pull" {
		t.Fatal(got)
	}
	if b := strings.Join(specOf(r, "/d").Binds, " "); !strings.Contains(b, "/s:/s:rw") || !strings.Contains(b, "/t:/t:rw") {
		t.Fatal(b)
	}
	r = Request{ComposePath: "/s/a.yml", ComposeProject: "x"}
	js, _ = jsonx.Dumps(jobJSON(r, ""), jsonx.PyDefault)
	obj, _ = jsonx.Loads([]byte(js))
	if got := strings.Join(composeCmd(obj.(jsonx.Ordered), r.ComposePath, "pull"), " "); got != "docker compose -p x -f /s/a.yml pull" {
		t.Fatal(got)
	}
}
