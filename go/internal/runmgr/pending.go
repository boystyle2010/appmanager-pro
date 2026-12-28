package runmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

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
	Kept       bool   `json:"kept"`        // đã xong nhưng cố ý giữ container cũ (tắt tự trả lại): không bao giờ tự xoá / tự trả lại
	Done       bool   `json:"done"`        // bản mới đã chạy ổn, chỉ còn xoá container cũ: không trả lại nữa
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

// PendingNames: các app đang có dấu.
func PendingNames(dataDir string) []string {
	files, _ := filepath.Glob(filepath.Join(dataDir, "run-pending", "*.json"))
	var out []string
	for _, f := range files {
		out = append(out, strings.TrimSuffix(filepath.Base(f), ".json"))
	}
	return out
}

const (
	settle      = 25 * time.Second // không có healthcheck: chạy liền ngần này mới coi là ổn
	maxRestarts = 5
)

// containerState: container MỚI đã chắc chắn chạy được chưa — "ok" / "bad" / "wait" (chưa kết luận được: healthcheck
// chưa báo, vừa chạy, mới khởi động lại vài lần) / "stopped" (người dùng tắt lúc còn đang chờ). startup=false: lần xem
// lại định kỳ, không phải lúc AppManager khởi động sau sự cố. wasRunning=false: app vốn đang dừng nên bản mới được tạo mà
// chưa chạy lần nào → "stopped", không phải "bad".
func containerState(attrs docker.Obj, startup, wasRunning bool) string {
	st := m(attrs, "State")
	health := str(m(st, "Health"), "Status")
	restarts := num(attrs["RestartCount"])
	switch {
	case truthy(st["Restarting"]):
		if health == "unhealthy" && truthy(st["Running"]) || restarts >= maxRestarts {
			return "bad"
		}
		return "wait"
	case truthy(st["Running"]):
		if health == "unhealthy" {
			return "bad"
		}
		if health == "healthy" {
			return "ok"
		}
		if health == "starting" {
			return "wait"
		}
		at, err := time.Parse(time.RFC3339Nano, str(st, "StartedAt"))
		if err != nil || time.Since(at) >= settle {
			return "ok"
		}
		if restarts >= maxRestarts {
			return "bad"
		}
		return "wait"
	}
	if !startup && !wasRunning && str(st, "Status") == "created" {
		return "stopped"
	}
	if code := num(st["ExitCode"]); !startup && str(st, "Status") == "exited" && !truthy(st["OOMKilled"]) &&
		st["ExitCode"] != nil && (code == 0 || code == 137 || code == 143) {
		return "stopped"
	}
	return "bad"
}

var (
	workMu  sync.Mutex
	working = map[string]bool{}
)

const busyMsg = "This app is being changed or recovered right now, try again in a moment; nothing was changed"

// ErrBusy: nơi khác đang làm với app này.
var ErrBusy = errors.New(busyMsg)

// Work giữ app trong lúc tạo lại / phục hồi container của nó. false = nơi khác đang làm với app này, không được đụng vào.
func Work(name string) (release func(), ok bool) {
	workMu.Lock()
	defer workMu.Unlock()
	if working[name] {
		return func() {}, false
	}
	working[name] = true
	return func() {
		workMu.Lock()
		delete(working, name)
		workMu.Unlock()
	}, true
}

// setAside: container cũ không còn dùng để trả lại — KHÔNG xoá, đổi sang tên thường để hiện trong danh sách app.
func setAside(ctx context.Context, eng Engine, dataDir, name, id string) (string, error) {
	kept := name + "-kept-" + id[:min(8, len(id))]
	if err := eng.Rename(ctx, id, kept); err != nil {
		return "", err
	}
	ClearPending(dataDir, name)
	return fmt.Sprintf("the earlier container of %s is now called %s; it is stopped, not deleted", name, kept), nil
}

// ReleaseUninstalled: app vừa được gỡ mà AppManager còn giữ container cũ của nó → setAside. "" = không có.
func ReleaseUninstalled(ctx context.Context, eng Engine, dataDir, name string) string {
	p := LoadPending(dataDir, name)
	if p == nil {
		return ""
	}
	old, err := eng.Inspect(ctx, p.OldID)
	if err != nil || docker.Name(old) != p.Leftover {
		return ""
	}
	msg, err := setAside(ctx, eng, dataDir, name, p.OldID)
	if err != nil {
		slog.Warn("Cannot rename the container kept for "+name, "err", err)
	}
	return msg
}

// ClearStale dọn container giữ tạm của lần trước để lấy lại tên backup; trả câu nhật ký ("" = không có gì). Container
// trùng tên mà không phải của AppManager → lỗi, không đụng vào. Bản cũ được cố ý giữ lại, hoặc bản hiện tại chưa chắc
// chạy được → KHÔNG xoá, chỉ đổi sang tên thường.
func ClearStale(ctx context.Context, eng Engine, dataDir, name, backup string) (string, error) {
	stale, err := eng.Inspect(ctx, backup)
	if errors.Is(err, docker.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("Cannot check for a leftover container %s: %s; nothing was changed", backup, err)
	}
	id := docker.S(stale, "Id")
	p := LoadPending(dataDir, name)
	if p == nil || p.OldID != id || p.Leftover != backup {
		return "", fmt.Errorf("A container named %s already exists and was not left by AppManager. Rename or remove it first; nothing was changed", backup)
	}
	state := "bad"
	if cur, err := eng.Inspect(ctx, name); err == nil {
		state = containerState(cur, true, true)
	}
	if p.Done || state == "ok" && !p.Kept {
		if err = eng.Remove(ctx, id, true, false); err == nil {
			ClearPending(dataDir, name)
			return fmt.Sprintf("==> Removed the leftover container %s\n", backup), nil
		}
	} else {
		var msg string
		if msg, err = setAside(ctx, eng, dataDir, name, id); err == nil {
			return "==> " + msg + "\n", nil
		}
	}
	return "", fmt.Errorf("Cannot move the leftover container %s away: %s; nothing was changed", backup, err)
}

// unproven: vì sao CHƯA được xoá container cũ, dù lượt kiểm tra vừa báo bản mới ổn. "" = bản mới chắc chắn còn đó và chạy được.
func unproven(attrs docker.Obj, oldID string, wasRunning bool) string {
	st := m(attrs, "State")
	health, status, running := str(m(st, "Health"), "Status"), str(st, "Status"), truthy(st["Running"])
	id := docker.S(attrs, "Id")
	switch {
	case id == "" || id == oldID:
		return "the new container is not there"
	case running && health == "starting":
		return "its healthcheck has not reported yet"
	case running && health == "unhealthy":
		return "its healthcheck reports unhealthy"
	case truthy(st["Restarting"]) || truthy(st["Dead"]):
		return "its state is " + status
	case running || !wasRunning && status == "created":
		return ""
	case status == "":
		return "its state is unknown"
	}
	return "its state is " + status
}

// FinishOld xoá container cũ CHỈ KHI vừa thấy tận mắt bản mới còn đó và chạy được. Chưa rõ vì bất cứ lý do gì (healthcheck
// chưa báo, bản mới bị gỡ / đổi tên / tắt, Docker lỗi thoáng qua) → giữ container cũ cùng dấu của nó, Recover xem lại mỗi
// phút: ổn thì xoá, hỏng thì trả container cũ về. Trả câu nhật ký.
func FinishOld(ctx context.Context, eng Engine, dataDir, name, backup, oldID string, wasRunning bool) string {
	cur, err := eng.Inspect(ctx, name)
	why := ""
	if err != nil {
		why = "cannot read the new container: " + pyx.Cut(err.Error(), 200)
	} else {
		why = unproven(cur, oldID, wasRunning)
	}
	if why != "" {
		slog.Warn("Keeping "+backup, "why", why)
		return fmt.Sprintf("==> %s is kept for now (%s). It is checked again every minute: removed once the new container works, put back if it does not\n", backup, why)
	}
	if err := eng.Remove(ctx, oldID, false, false); err != nil {
		if serr := SavePending(dataDir, Pending{Name: name, Leftover: backup, OldID: oldID, WasRunning: wasRunning, Done: true}); serr != nil {
			slog.Error("Cannot update the pending marker of "+name, "err", serr)
		}
		return fmt.Sprintf("[WARN] Could not remove %s: %s\n", backup, err)
	}
	ClearPending(dataDir, name)
	return fmt.Sprintf("==> Removed %s (volumes and data kept)\n", backup)
}
