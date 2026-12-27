package selfupdate

import (
	"os"
	"testing"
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

func TestRunModeKeepsForeignOldName(t *testing.T) {
	dir := t.TempDir()
	job := composeJob(dir, "recreate", 30)
	writeJob(t, dir, job.Set("run_body", map[string]any{"Image": "x"}))
	touched := false
	w := baseWorld(dir)
	w.Exists = func(string) bool { return true }
	w.RefOf = func(n string) string {
		if n == "app" {
			return "ghcr.io/x/app:1"
		}
		return "nginx:1"
	}
	w.Stop = func(string) error { touched = true; return nil }
	w.Remove = func(string, bool) error { touched = true; return nil }
	w.RunJob()
	if res := resultOf(t, dir); touched || res.Str("status") != "failed" {
		t.Fatal(touched, res.Str("message"))
	}
}
