package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// AllApp là một app trong danh sách update-all (các trường update_all_apps_stream đọc).
type AllApp struct {
	Name, Title, Icon, Version, Remote string
	HasUpdate, CanUpdate, IsSelf       bool
}

// ListApps thay list_all_apps(True) trong test. nil = Apps.ListAll.
func (u *Service) listAllApps(ctx context.Context) ([]AllApp, error) {
	if u.ListApps != nil {
		return u.ListApps(ctx)
	}
	if u.Apps == nil {
		return nil, nil
	}
	l, err := u.Apps.ListAll(ctx, true)
	if err != nil {
		return nil, err
	}
	out := make([]AllApp, 0, len(l.Apps))
	for _, a := range l.Apps {
		out = append(out, allFrom(a))
	}
	return out, nil
}

func allFrom(a *apps.App) AllApp {
	if a == nil {
		return AllApp{}
	}
	return AllApp{
		Name: a.Name, Title: a.Str("title"), Icon: a.Str("icon"),
		Version: a.Str("version"), Remote: a.Str("remote_version"),
		HasUpdate: a.HasUpdate, CanUpdate: appBool(a, "can_update"), IsSelf: appBool(a, "is_self"),
	}
}

// Excluded = get_update_all_excluded(). JSON hỏng → rỗng.
func (u *Service) Excluded() []string {
	raw := "[]"
	if u.DB != nil {
		raw = u.DB.GetSetting("update_all_excluded", "[]")
	}
	if strings.TrimSpace(raw) == "" {
		raw = "[]"
	}
	var data []any
	if json.Unmarshal([]byte(raw), &data) != nil {
		return []string{}
	}
	out := []string{}
	for _, x := range data {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// NormalizeExcluded = thân POST /api/update-all/excluded:
// strip, bỏ rỗng, len(n)<=128 tính trên chuỗi gốc, duy nhất, sắp xếp, tối đa 500.
func NormalizeExcluded(names []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, n := range names {
		if n == "" || strings.TrimSpace(n) == "" || len(n) > 128 {
			continue
		}
		s := strings.TrimSpace(n)
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	if len(out) > 500 {
		out = out[:500]
	}
	return out
}

// SelectUpdateAll = lọc has_update + can_update + không bị loại, rồi app thường trước, app của mình sau.
// Giữ thứ tự danh sách gốc trong từng nhóm.
func SelectUpdateAll(apps []AllApp, excluded []string) []AllApp {
	ex := map[string]bool{}
	for _, n := range excluded {
		ex[n] = true
	}
	var regular, self []AllApp
	for _, a := range apps {
		if !a.HasUpdate || !a.CanUpdate || ex[a.Name] {
			continue
		}
		if a.IsSelf {
			self = append(self, a)
		} else {
			regular = append(regular, a)
		}
	}
	return append(regular, self...)
}

// RunUpdateAll phát đúng các sự kiện của update_all_apps_stream.
// update được gọi mode=batch. Một app lỗi không chặn app sau.
func RunUpdateAll(ctx context.Context, ordered []AllApp, update func(ctx context.Context, name string, log func(string)) jsonx.Ordered, send func(jsonx.Ordered)) {
	if send == nil {
		send = func(jsonx.Ordered) {}
	}
	items := make([]any, len(ordered))
	for i, a := range ordered {
		to := a.Remote
		if to == "" {
			to = "latest"
		}
		items[i] = jsonx.Ordered{
			{Key: "name", Val: a.Name}, {Key: "title", Val: a.Title}, {Key: "icon", Val: a.Icon},
			{Key: "from_version", Val: a.Version}, {Key: "to_version", Val: to},
			{Key: "is_self", Val: a.IsSelf}, {Key: "status", Val: "pending"},
		}
	}
	send(jsonx.Ordered{{Key: "type", Val: "init"}, {Key: "apps", Val: items}})
	if len(ordered) == 0 {
		send(jsonx.Ordered{{Key: "type", Val: "complete"}, {Key: "succeeded", Val: 0}, {Key: "failed", Val: 0}, {Key: "self_update", Val: false}})
		return
	}
	succeeded, failed := 0, 0
	selfTriggered := false
	n := len(ordered)
	for idx, app := range ordered {
		send(jsonx.Ordered{{Key: "type", Val: "app_start"}, {Key: "index", Val: idx}, {Key: "name", Val: app.Name}})
		send(jsonx.Ordered{{Key: "type", Val: "log"}, {Key: "text", Val: fmt.Sprintf("\n========== [%d/%d] %s ==========\n", idx+1, n, app.Title)}})
		res := jsonx.Ordered{}
		if update != nil {
			res = update(ctx, app.Name, func(text string) {
				send(jsonx.Ordered{{Key: "type", Val: "log"}, {Key: "text", Val: text}})
			})
		}
		ok := false
		if v, has := res.Get("ok"); has {
			ok, _ = v.(bool)
		}
		if ok {
			succeeded++
		} else {
			failed++
		}
		if v, has := res.Get("self_update"); has && pyx.Truthy(v) {
			selfTriggered = true
		}
		to := ""
		if v, has := res.Get("to_version"); has {
			to, _ = v.(string)
		}
		if to == "" {
			to = app.Remote
		}
		errText := ""
		if v, has := res.Get("error"); has {
			errText, _ = v.(string)
		}
		send(jsonx.Ordered{
			{Key: "type", Val: "app_done"}, {Key: "index", Val: idx}, {Key: "name", Val: app.Name},
			{Key: "ok", Val: ok}, {Key: "to_version", Val: to}, {Key: "error", Val: errText},
		})
	}
	send(jsonx.Ordered{
		{Key: "type", Val: "complete"}, {Key: "succeeded", Val: succeeded},
		{Key: "failed", Val: failed}, {Key: "self_update", Val: selfTriggered},
	})
}

// UpdateAll = update_all_apps_stream().
func (u *Service) UpdateAll(ctx context.Context, send func(jsonx.Ordered)) error {
	apps, err := u.listAllApps(ctx)
	if err != nil {
		return err
	}
	RunUpdateAll(ctx, SelectUpdateAll(apps, u.Excluded()), func(ctx context.Context, name string, log func(string)) jsonx.Ordered {
		return u.Update(ctx, name, "batch", "", log)
	}, send)
	return nil
}

// ApplyJobEvent = bộ lọc log của POST /api/update-all: chỉ log / app_start / complete.
// init và app_done không vào log job. summary giữ thứ tự khoá ok, succeeded, failed.
func ApplyJobEvent(ev jsonx.Ordered, log func(string), summary jsonx.Ordered) jsonx.Ordered {
	if log == nil {
		log = func(string) {}
	}
	switch ev.Str("type") {
	case "log":
		log(ev.Str("text"))
	case "app_start":
		log("\n==> " + ev.Str("name") + "\n")
	case "complete":
		failed := evInt(ev, "failed")
		summary = jsonx.Ordered{
			{Key: "ok", Val: failed == 0},
			{Key: "succeeded", Val: evInt(ev, "succeeded")},
			{Key: "failed", Val: failed},
		}
	}
	return summary
}

func evInt(ev jsonx.Ordered, k string) int {
	v, ok := ev.Get(k)
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}
