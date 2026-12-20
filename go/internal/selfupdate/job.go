// Package selfupdate = app/self_update_helper.py + phần kích hoạt trong updater.py (bước 4.6).
// File job / result / progress giữ được bằng json.loads của Python (khoá theo thứ tự bản Python).
// Lệnh container phụ là `amp self-update-helper` (image Go không có `python -m app.self_update_helper`).
package selfupdate

import (
	"os"
	"path/filepath"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

const (
	HelperName   = "appmanager-pro-self-updater"
	HelperLabel  = "self-update"
	JobFile      = "self-update-job.json"
	ResultFile   = "self-update-result.json"
	ProgressFile = "self-update-progress.json"
	DBBakFile    = "self-update-db.bak"
)

func path(dataDir, name string) string { return filepath.Join(dataDir, name) }

func JobPath(dataDir string) string      { return path(dataDir, JobFile) }
func ResultPath(dataDir string) string   { return path(dataDir, ResultFile) }
func ProgressPath(dataDir string) string { return path(dataDir, ProgressFile) }

func readFile(p string) ([]byte, error) { return os.ReadFile(p) }

func saveJob(dataDir string, job jsonx.Ordered) error {
	js, err := jsonx.Dumps(job, jsonx.PyDefault)
	if err != nil {
		return err
	}
	return os.WriteFile(JobPath(dataDir), []byte(js), 0o644)
}
