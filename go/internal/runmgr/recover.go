package runmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

// leftoverRe = ^(.+?)(?:-amp-old|-pre-compose-\d+)$
var leftoverRe = regexp.MustCompile(`^(.+?)(?:-amp-old|-pre-compose-\d+)$`)

// Recover = recover_interrupted_sync(). Chỉ đụng container có dấu của AppManager (đúng tên + đúng ID):
//   - không còn container tên gốc → đổi tên container cũ về tên gốc, chạy lại nếu trước đó nó đang chạy;
//   - container mới CHẮC CHẮN chạy ổn → xoá container cũ; chưa chắc → chưa đụng gì, lần xem lại sau (mỗi phút) quyết định;
//   - container mới không chạy được → xoá nó, trả container cũ về.
//
// Container cũ được cố ý giữ (tắt tự trả lại) không bao giờ bị xoá hay tự đổi về. busy: app đang được cập nhật trong tiến
// trình này (bỏ qua). startup=false: lần xem lại định kỳ. Lỗi = không hỏi được Docker, chưa làm gì.
func Recover(ctx context.Context, eng Engine, dataDir string, busy map[string]bool, startup bool) ([]string, error) {
	list, err := eng.List(ctx)
	if err != nil {
		return nil, err
	}
	var actions []string
	for _, c := range list {
		sub := leftoverRe.FindStringSubmatch(docker.Name(c))
		if sub == nil || busy[sub[1]] {
			continue
		}
		if release, free := Work(sub[1]); free {
			actions = append(actions, recoverOne(ctx, eng, dataDir, sub[1], c, startup)...)
			release()
		}
	}
	if startup {
		actions = append(actions, recoverBeforeRename(ctx, eng, dataDir, busy, list)...)
	}
	return actions, nil
}

func recoverOne(ctx context.Context, eng Engine, dataDir, base string, c docker.Obj, startup bool) []string {
	oldName, id := docker.Name(c), docker.S(c, "Id")
	mark := LoadPending(dataDir, base)
	if mark == nil || mark.Leftover != oldName || mark.OldID != id {
		if startup {
			slog.Info("Recovery: left alone, not created by AppManager", "container", oldName)
		}
		return nil // FIX-43: chỉ trùng tên, không phải container AppManager giữ tạm
	}
	if mark.Kept {
		return nil // người dùng đã tắt tự trả lại: giữ cả hai container như lúc kết thúc
	}
	var actions []string
	fail := func(err error) []string {
		return []string{fmt.Sprintf("%s: could not recover %s: %s", base, oldName, err.Error())}
	}
	fresh, err := eng.Inspect(ctx, id)
	if err != nil {
		return fail(err)
	}
	if docker.Name(fresh) != oldName {
		return nil // vừa được xử lý xong ở nơi khác
	}
	cur, err := eng.Inspect(ctx, base)
	switch {
	case err != nil && !errors.Is(err, docker.ErrNotFound):
		return fail(err)
	case err != nil && (mark.Done || !startup): // app bị người dùng gỡ trong lúc chờ: không tự dựng lại bản cũ
		msg, err := setAside(ctx, eng, dataDir, base, id)
		if err != nil {
			return fail(err)
		}
		return []string{base + ": " + msg}
	case err == nil:
		state := "ok"
		if !mark.Done {
			state = containerState(cur, startup, mark.WasRunning)
		}
		switch state {
		case "wait":
			return nil
		case "stopped": // người dùng tự tắt app lúc còn đang chờ: để nguyên, không bật bản cũ lên
			mark.Kept = true
			if err := SavePending(dataDir, *mark); err != nil {
				return fail(err)
			}
			return nil
		case "ok":
			if err := eng.Remove(ctx, id, false, false); err != nil {
				return fail(err)
			}
			ClearPending(dataDir, base)
			return []string{fmt.Sprintf("%s: the new container is running; removed the leftover %s", base, oldName)}
		}
		if err := eng.Remove(ctx, docker.S(cur, "Id"), true, false); err != nil {
			return fail(err)
		}
		actions = append(actions, fmt.Sprintf("%s: the new container was not running; removed it", base))
	}
	if err := eng.Rename(ctx, id, base); err != nil {
		return fail(err)
	}
	ClearPending(dataDir, base)
	line := fmt.Sprintf("%s: restored the previous container from %s", base, oldName)
	if mark.WasRunning {
		if err := eng.Start(ctx, id); err != nil {
			return fail(err)
		}
		line += " and started it"
	}
	return append(actions, line)
}

// recoverBeforeRename: bị cắt giữa lúc dừng và đổi tên → container cũ vẫn mang tên gốc nhưng đang dừng: chạy lại.
// Dấu của container không còn nữa thì dọn.
func recoverBeforeRename(ctx context.Context, eng Engine, dataDir string, busy map[string]bool, list []docker.Obj) []string {
	files, _ := filepath.Glob(filepath.Join(dataDir, "run-pending", "*.json"))
	ids := map[string]docker.Obj{}
	for _, c := range list {
		ids[docker.S(c, "Id")] = c
	}
	var actions []string
	for _, f := range files {
		base := strings.TrimSuffix(filepath.Base(f), ".json")
		mark := LoadPending(dataDir, base)
		if mark == nil || busy[base] {
			continue
		}
		c := ids[mark.OldID]
		if c == nil {
			ClearPending(dataDir, base)
			continue
		}
		if docker.Name(c) != base {
			continue // đang mang tên tạm: đã xử lý ở trên
		}
		if mark.WasRunning && !truthy(m(c, "State")["Running"]) {
			if err := eng.Start(ctx, mark.OldID); err != nil {
				actions = append(actions, fmt.Sprintf("%s: could not start it again: %s", base, err))
				continue
			}
			actions = append(actions, fmt.Sprintf("%s: the change was interrupted before it started; restored the previous container (started again)", base))
		}
		ClearPending(dataDir, base)
	}
	return actions
}

// SettingsDiffer = settings_differ(): bỏ qua những gì Docker tự sinh (ID, hostname mặc định…).
func SettingsDiffer(cur, snap map[string]any) bool {
	return settingsKey(cur) != settingsKey(snap)
}

func settingsKey(a map[string]any) string {
	cfg := m(a, "Config")
	host := m(a, "HostConfig")
	nets := m(m(a, "NetworkSettings"), "Networks")
	env := strs(cfg["Env"])
	sort.Strings(env)
	labels := m(cfg, "Labels")
	var lab []any
	for _, k := range sortedKeys(labels) {
		lab = append(lab, []any{k, labels[k]})
	}
	binds := strs(host["Binds"])
	sort.Strings(binds)
	pb := m(host, "PortBindings")
	var ports []any
	for _, k := range sortedKeys(pb) {
		ports = append(ports, []any{k, pb[k]})
	}
	caps := strs(host["CapAdd"])
	sort.Strings(caps)
	tmp := m(host, "Tmpfs")
	var tmps []any
	for _, k := range sortedKeys(tmp) {
		tmps = append(tmps, []any{k, tmp[k]})
	}
	b, err := json.Marshal(map[string]any{
		"env": env, "cmd": cfg["Cmd"], "entry": cfg["Entrypoint"], "user": cfg["User"], "wd": cfg["WorkingDir"],
		"labels": lab, "image": cfg["Image"], "binds": binds, "ports": ports,
		"restart": m(host, "RestartPolicy")["Name"], "net": host["NetworkMode"], "priv": truthy(host["Privileged"]),
		"caps": caps, "dev": host["Devices"], "tmp": tmps, "nets": sortedKeys(nets),
		"mem": host["Memory"], "cpu": host["NanoCpus"],
	})
	if err != nil {
		return ""
	}
	return string(b)
}

func sortedKeys(o map[string]any) []string {
	out := make([]string, 0, len(o))
	for k := range o {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
