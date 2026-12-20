package runmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"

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
		wasRunning := snapshotWasRunning(LoadSnapshot(dataDir, base))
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
				actions = append(actions, fmt.Sprintf("%s: the new container is running; removed the leftover %s", base, oldName))
				continue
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
	return actions
}

func snapshotWasRunning(snap map[string]any) bool {
	if snap == nil {
		return true
	}
	st := asMap(asMap(snap["attrs"])["State"])
	if _, ok := st["Running"]; !ok {
		return true
	}
	return truthy(st["Running"])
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
