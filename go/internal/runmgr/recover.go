package runmgr

import (
	"context"
	"encoding/json"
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

// Recover = recover_interrupted_sync(). busy: app đang được cập nhật trong tiến trình này (bỏ qua).
func Recover(ctx context.Context, eng Engine, dataDir string, busy map[string]bool) []string {
	if eng == nil {
		return nil
	}
	list, err := eng.List(ctx)
	if err != nil {
		return nil
	}
	names := map[string]docker.Obj{}
	for _, c := range list {
		names[docker.Name(c)] = c
	}
	var actions []string
	for _, c := range list {
		sub := leftoverRe.FindStringSubmatch(docker.Name(c))
		if sub == nil {
			continue
		}
		base := sub[1]
		if busy[base] {
			continue
		}
		oldName := docker.Name(c)
		mark := LoadPending(dataDir, base)
		if mark == nil || mark.Leftover != oldName || mark.OldID != docker.S(c, "Id") {
			slog.Info("Recovery: left alone, not created by AppManager", "container", oldName)
			continue // FIX-43: chỉ trùng tên, không phải container AppManager giữ tạm
		}
		wasRunning := mark.WasRunning
		cur := names[base]
		started := false
		fail := func(err error) {
			actions = append(actions, fmt.Sprintf("%s: could not recover %s: %s", base, oldName, err.Error()))
		}
		if cur != nil {
			fresh, ierr := eng.Inspect(ctx, base)
			if ierr != nil {
				fail(ierr)
				continue
			}
			st := m(fresh, "State")
			health := str(m(st, "Health"), "Status")
			if truthy(st["Running"]) && !truthy(st["Restarting"]) && health != "unhealthy" {
				if rerr := eng.Remove(ctx, docker.S(c, "Id"), false, false); rerr != nil {
					fail(rerr)
					continue
				}
				ClearPending(dataDir, base)
				actions = append(actions, fmt.Sprintf("%s: the new container is running; removed the leftover %s", base, oldName))
				continue
			}
			if mark.Kept {
				continue // người dùng đã tắt tự trả lại: giữ cả hai container như lúc kết thúc
			}
			if rerr := eng.Remove(ctx, docker.S(fresh, "Id"), true, false); rerr != nil {
				fail(rerr)
				continue
			}
			actions = append(actions, fmt.Sprintf("%s: the new container was not running; removed it", base))
		}
		if rerr := eng.Rename(ctx, docker.S(c, "Id"), base); rerr != nil {
			fail(rerr)
			continue
		}
		ClearPending(dataDir, base)
		started = wasRunning || cur != nil
		if started {
			if rerr := eng.Start(ctx, docker.S(c, "Id")); rerr != nil {
				fail(rerr)
				continue
			}
		}
		line := fmt.Sprintf("%s: restored the previous container from %s", base, oldName)
		if started {
			line += " and started it"
		}
		actions = append(actions, line)
	}
	return append(actions, recoverBeforeRename(ctx, eng, dataDir, busy, list)...)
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
