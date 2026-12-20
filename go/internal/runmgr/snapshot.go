package runmgr

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// SnapshotDir = <data>/run-snapshots.
func SnapshotDir(dataDir string) string { return filepath.Join(dataDir, "run-snapshots") }

// saveSnapshot = save_snapshot(): ghi tmp rồi đổi tên. Lỗi chỉ ghi log (không làm hỏng lần cập nhật).
func saveSnapshot(dataDir, name string, attrs, imageCfg map[string]any) {
	if dataDir == "" || name == "" {
		return
	}
	dir := SnapshotDir(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		slog.Error("Cannot save run snapshot of "+name, "err", err)
		return
	}
	if imageCfg == nil {
		imageCfg = map[string]any{}
	}
	if attrs == nil {
		attrs = map[string]any{}
	}
	raw, err := json.Marshal(map[string]any{"saved": time.Now().Unix(), "attrs": attrs, "image_config": imageCfg})
	if err != nil {
		slog.Error("Cannot save run snapshot of "+name, "err", err)
		return
	}
	tmp := filepath.Join(dir, name+".json.tmp")
	dst := filepath.Join(dir, name+".json")
	if err := os.WriteFile(tmp, raw, 0o666); err != nil {
		slog.Error("Cannot save run snapshot of "+name, "err", err)
		return
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		slog.Error("Cannot save run snapshot of "+name, "err", err)
	}
}

// LoadSnapshot = load_snapshot(). Không có / hỏng → nil.
func LoadSnapshot(dataDir, name string) map[string]any {
	b, err := os.ReadFile(filepath.Join(SnapshotDir(dataDir), name+".json"))
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil {
		return nil
	}
	return out
}
