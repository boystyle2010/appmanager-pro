package runmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// Pending (FIX-43) = dấu ghi TRƯỚC khi đổi tên container cũ thành tên tạm, xoá khi xong việc. Tên "-amp-old" /
// "-pre-compose-<số>" một mình không chứng minh container đó do AppManager để lại: người dùng cũng đặt tên vậy được.
// Bản Python đọc / ghi cùng file này: <data>/run-pending/<tên app>.json.
type Pending struct {
	Name       string `json:"name"`
	Leftover   string `json:"leftover"`    // tên tạm
	OldID      string `json:"old_id"`      // ID đầy đủ của container cũ
	WasRunning bool   `json:"was_running"` //
	Kept       bool   `json:"kept"`        // đã xong nhưng cố ý giữ container cũ (tắt tự trả lại)
}

func pendingPath(dataDir, name string) string {
	return filepath.Join(dataDir, "run-pending", name+".json")
}

// SavePending: lỗi → người gọi phải dừng TRƯỚC khi đụng vào container.
func SavePending(dataDir string, p Pending) error {
	if dataDir == "" {
		return nil
	}
	if p.Name == "" || strings.ContainsAny(p.Name, "/\x00") || p.OldID == "" {
		return fmt.Errorf("invalid container name or id")
	}
	path := pendingPath(dataDir, p.Name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return pyx.WriteOver(path, string(b))
}

// LoadPending: không có / hỏng → nil.
func LoadPending(dataDir, name string) *Pending {
	if dataDir == "" || strings.ContainsAny(name, "/\x00") {
		return nil
	}
	b, err := os.ReadFile(pendingPath(dataDir, name))
	if err != nil {
		return nil
	}
	var p Pending
	if json.Unmarshal(b, &p) != nil || p.OldID == "" || p.Name != name {
		return nil
	}
	return &p
}

// ClearPending xoá dấu.
func ClearPending(dataDir, name string) {
	if dataDir == "" || name == "" || strings.ContainsAny(name, "/\x00") {
		return
	}
	if err := os.Remove(pendingPath(dataDir, name)); err != nil && !os.IsNotExist(err) {
		slog.Error("Cannot clear the pending marker of "+name, "err", err)
	}
}

// clearStale xoá container giữ tạm của lần trước. Container trùng tên mà không phải của AppManager → lỗi, không đụng vào.
func clearStale(ctx context.Context, eng Engine, dataDir, name, backup string) error {
	stale, err := eng.Inspect(ctx, backup)
	if err != nil {
		return nil // không có
	}
	id := docker.S(stale, "Id")
	if p := LoadPending(dataDir, name); p == nil || p.OldID != id || p.Leftover != backup {
		return fmt.Errorf("A container named %s already exists and was not left by AppManager. Rename or remove it first; nothing was changed", backup)
	}
	if err := eng.Remove(ctx, id, true, false); err != nil {
		return fmt.Errorf("Cannot remove the leftover container %s: %s; nothing was changed", backup, err)
	}
	return nil
}
