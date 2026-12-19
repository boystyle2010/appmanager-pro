package notify

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"syscall"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/monitor"
)

// OnHistory = on_history(): mọi lần cập nhật / khôi phục / sửa cấu hình (gắn vào db.HistoryHook).
func (n *Notifier) OnHistory(container, appTitle, fromV, toV, mode, status, message string) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("notify on_history failed", "err", r)
		}
	}()
	isSelf := container == "appmanager-pro" || appTitle == "AppManager Pro"
	arrow := toV
	if arrow == "" {
		arrow = fromV
	}
	if (fromV != "" || toV != "") && fromV != toV {
		arrow = fromV + " → " + toV
	}
	what := arrow
	if mode == "config" {
		what = n.Tr("config")
	} else if mode == "recovery" {
		what = n.Tr("recovery")
	}
	base := jsonx.Ordered{{Key: "app", Val: container}, {Key: "title", Val: appTitle}, {Key: "from", Val: fromV},
		{Key: "to", Val: toV}, {Key: "mode", Val: mode}, {Key: "status", Val: status}}
	switch status {
	case "success":
		if mode != "config" && mode != "recovery" && n.AfterUpdate != nil {
			func() {
				defer func() {
					if r := recover(); r != nil {
						slog.Error("vulnerability scan after update", "err", r)
					}
				}()
				n.AfterUpdate(container)
			}()
		}
		if isSelf {
			n.Notify("self_update", n.Tr("self_update")+": "+appTitle, what, base)
		} else {
			n.Notify("update_success", n.Tr("update_success")+": "+appTitle, what, base)
		}
	case "failed", "rolled_back":
		head := n.Tr("update_failed")
		if status == "rolled_back" {
			head = n.Tr("rolled_back")
		}
		text := strip(what + "\n" + message)
		n.Notify("update_failed", head+": "+appTitle, text, append(base, jsonx.KV{Key: "message", Val: message}))
		if isSelf {
			n.Notify("self_update", n.Tr("self_update")+": "+head, text, jsonx.Ordered{{Key: "app", Val: container},
				{Key: "title", Val: appTitle}, {Key: "status", Val: status}})
		}
	}
}

// OnUpdatesFound = on_updates_found(apps): sau mỗi lần kiểm tra, báo bản mới CHƯA từng báo (gộp một tin).
func (n *Notifier) OnUpdatesFound(list []jsonx.Ordered) {
	seen := jsonx.Ordered{}
	if v, ok := loads(n.setting("notify_seen_updates", "{}")); ok {
		o, isDict := v.(jsonx.Ordered)
		if !isDict {
			return // seen.get(...) của Python báo lỗi → không báo gì
		}
		seen = o
	}
	var fresh []jsonx.Ordered
	current := jsonx.Ordered{}
	for _, a := range list {
		if !truthy(get(a, "has_update")) || truthy(get(a, "is_skipped")) {
			continue
		}
		key := get(a, "remote_digest")
		if !truthy(key) {
			key = get(a, "remote_version")
		}
		if !truthy(key) {
			key = "?"
		}
		name := pyStr(get(a, "name"))
		current = current.Set(name, key)
		if old, ok := seen.Get(name); !ok || !jsonEq(old, key) {
			fresh = append(fresh, a)
		}
	}
	_ = n.DB.SetSetting("notify_seen_updates", dumps(current))
	if len(fresh) == 0 {
		return
	}
	or := func(v any) string {
		if truthy(v) {
			return pyStr(v)
		}
		return "?"
	}
	var lines []string
	items := make([]any, len(fresh))
	for i, a := range fresh {
		t := get(a, "title")
		if !truthy(t) {
			t = get(a, "name")
		}
		if i < 30 {
			lines = append(lines, "• "+pyStr(t)+": "+or(get(a, "version"))+" → "+or(get(a, "remote_version")))
		}
		items[i] = jsonx.Ordered{{Key: "name", Val: get(a, "name")}, {Key: "title", Val: t}, {Key: "from", Val: get(a, "version")},
			{Key: "to", Val: get(a, "remote_version")}}
	}
	n.Notify("update_available", fmt.Sprintf("%s (%d)", n.Tr("update_available"), len(fresh)), strings.Join(lines, "\n"),
		jsonx.Ordered{{Key: "apps", Val: items}, {Key: "pending", Val: int64(len(current))}})
}

func jsonEq(a, b any) bool {
	x, err1 := jsonx.Dumps(a, jsonx.PyDefault)
	y, err2 := jsonx.Dumps(b, jsonx.PyDefault)
	return err1 == nil && err2 == nil && x == y
}

// OnSecurity = on_security(text, data).
func (n *Notifier) OnSecurity(text string, data jsonx.Ordered) {
	if data == nil {
		data = jsonx.Ordered{}
	}
	n.Notify("security", n.Tr("security"), text, data)
}

// ---- app gặp sự cố (gọi định kỳ 2 phút): chỉ báo khi chuyển trạng thái

type healthState struct {
	bad     string
	rc      int64
	running bool
}

func num(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	}
	return 0, false
}

// CheckAppHealth = check_app_health(): trả tên các app vừa báo.
func (n *Notifier) CheckAppHealth(ctx context.Context) ([]string, error) {
	n.hmu.Lock()
	defer n.hmu.Unlock()
	busy := map[string]bool{}
	if n.Busy != nil {
		busy = n.Busy()
	}
	list, err := n.ListContainers(ctx)
	if err != nil {
		return nil, err
	}
	var sent []string
	now := map[string]healthState{}
	for _, c := range list {
		name := docker.Name(c)
		labels := docker.Labels(docker.M(docker.M(c, "Config"), "Labels"))
		if strings.HasSuffix(name, "-amp-old") || strings.Contains(name, "-pre-compose-") || apps.ManageKind(labels) == "helper" || busy[name] {
			continue
		}
		st := docker.M(c, "State")
		rc, _ := num(c["RestartCount"])
		health := docker.S(docker.M(st, "Health"), "Status")
		prev, hasPrev := n.health[name]
		prevRC := int64(0)
		if hasPrev {
			prevRC = prev.rc
		}
		status := docker.S(st, "Status")
		exit, exitOK := num(st["ExitCode"])
		bad := ""
		switch {
		case truthy(st["Restarting"]) || rc-prevRC >= 2:
			bad = fmt.Sprintf("keeps restarting (restart count %d)", rc)
		case health == "unhealthy":
			bad = "healthcheck unhealthy"
		case status == "exited" && !(exitOK && (exit == 0 || exit == 137 || exit == 143)) && hasPrev && prev.running:
			bad = "exited with code " + exitText(st["ExitCode"])
		case hasPrev && strings.HasPrefix(prev.bad, "keeps restarting") && status != "running":
			bad = prev.bad
		}
		now[name] = healthState{bad: bad, rc: rc, running: status == "running"}
		if !n.healthReady {
			continue
		}
		kind := firstWord(bad)
		prevKind := ""
		if hasPrev {
			prevKind = firstWord(prev.bad)
		}
		switch {
		case bad != "" && kind != prevKind:
			n.Notify("app_unhealthy", n.Tr("app_unhealthy")+": "+name, bad, jsonx.Ordered{{Key: "app", Val: name}, {Key: "problem", Val: bad}})
			sent = append(sent, name)
		case bad == "" && prevKind != "" && status == "running" && rc == prevRC:
			n.Notify("app_unhealthy", n.Tr("app_recovered")+": "+name, "", jsonx.Ordered{{Key: "app", Val: name}, {Key: "recovered", Val: true}})
			sent = append(sent, name)
		case bad == "" && prevKind != "" && rc != prevRC:
			s := now[name]
			s.bad = prev.bad // vừa khởi động lại thêm: chưa coi là đã hồi phục
			now[name] = s
		}
	}
	n.health = now
	n.healthReady = true
	return sent, nil
}

func firstWord(s string) string {
	if s == "" {
		return ""
	}
	return strings.SplitN(s, " ", 2)[0]
}

func exitText(v any) string {
	if v == nil {
		return "None"
	}
	if f, ok := v.(float64); ok {
		return itoa(int64(f))
	}
	return pyStr(v)
}

// DiskUsage = shutil.disk_usage(path): (total, used, free).
var DiskUsage = func(path string) (total, used, free uint64, err error) {
	var st syscall.Statfs_t
	if err = syscall.Statfs(path, &st); err != nil {
		return
	}
	bs := uint64(st.Frsize)
	if bs == 0 {
		bs = uint64(st.Bsize)
	}
	total = st.Blocks * bs
	free = st.Bavail * bs
	used = (st.Blocks - st.Bfree) * bs
	return
}

// CheckDisk = check_disk(): báo thư mục gần đầy (tối đa 1 lần / ngày / thư mục).
func (n *Notifier) CheckDisk() []string {
	limit := float64(90)
	if v, ok := n.Settings().Get("disk_pct"); ok {
		if i, ok := v.(int64); ok {
			limit = float64(i)
		}
	}
	sentLog := jsonx.Ordered{}
	if v, ok := loads(n.setting("notify_disk_sent", "{}")); ok {
		if o, ok := v.(jsonx.Ordered); ok {
			sentLog = o
		}
	}
	var out []string
	paths := []string{n.AppDataDir}
	if n.DataDir != n.AppDataDir {
		paths = append(paths, n.DataDir)
	}
	for _, p := range paths {
		total, used, free, err := DiskUsage(p)
		if err != nil {
			continue
		}
		var pct any = int64(0)
		pf := 0.0
		if total > 0 {
			r := monitor.PyRound(float64(used)/float64(total)*100, 1)
			pct, pf = r, float64(r)
		}
		last := 0.0
		if v, ok := sentLog.Get(p); ok {
			last = toFloat(v)
		}
		tm := n.Now()
		nowF := float64(tm.Unix()) + float64(tm.Nanosecond())/1e9
		if pf >= limit && nowF-last > 24*3600 {
			pctS := pyStr(pct)
			body := fmt.Sprintf("%s%% %s • %.1f GB %s", pctS, n.Tr("used"), float64(free)/(1<<30), n.Tr("free"))
			n.Notify("disk_low", n.Tr("disk_low")+": "+p, body, jsonx.Ordered{{Key: "path", Val: p}, {Key: "used_pct", Val: pct},
				{Key: "free_bytes", Val: int64(free)}})
			sentLog = sentLog.Set(p, nowF)
			out = append(out, p)
		}
	}
	_ = n.DB.SetSetting("notify_disk_sent", dumps(sentLog))
	return out
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case jsonx.PyFloat:
		return float64(x)
	case interface{ Float64() (float64, error) }:
		f, _ := x.Float64()
		return f
	case string:
		var f float64
		_, _ = fmt.Sscan(x, &f)
		return f
	}
	return 0
}

// Lịch của thông báo (scheduler.py): sức khoẻ app 2 phút (lần đầu sau 20 s), ổ đĩa 1 giờ (sau 2 phút), tin để dành 5 phút.
const (
	HealthEvery = 2 * time.Minute
	HealthFirst = 20 * time.Second
	DiskEvery   = time.Hour
	DiskFirst   = 2 * time.Minute
	FlushEvery  = 5 * time.Minute
)
