package datasetup

import (
	"context"
	"errors"
	"slices"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// InputError = ValueError của Python (→ 400 với đúng câu).
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func bad(msg string) error { return &InputError{msg} }

// ErrNoTrigger: chưa gắn container phụ tự cập nhật (bước 4.6).
var ErrNoTrigger = errors.New("the self-update helper is not available in this build yet")

// CheckPath = check_path(): kiểm tra đường dẫn nhập tay bằng container phụ. Kết quả ok=false → 400 với "error".
func (s *Service) CheckPath(ctx context.Context, raw string) (jsonx.Ordered, error) {
	ok, p := PathAllowed(raw)
	if !ok {
		return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: p}}, nil
	}
	own, err := s.ownContainer(ctx)
	if err != nil {
		return nil, err
	}
	out, err := s.runHelper(ctx, own, "data-check", []string{p}, CheckTimeout, false)
	if err != nil {
		return nil, err
	}
	ll, has := lastLine(out)
	if !has {
		return nil, errors.New("list index out of range")
	}
	v, err := jsonx.Loads([]byte(ll))
	if err != nil {
		return nil, err
	}
	info, _ := v.(jsonx.Ordered)
	if ex, _ := info.Get("exists"); !pyx.Truthy(ex) {
		return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: p + " does not exist on the host"}}, nil
	}
	mounted := false
	for _, m := range ownMountPaths(own) {
		if covers(m, p) {
			mounted = true
		}
	}
	list, err := s.composeApps(ctx, docker.S(own, "Id"))
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, a := range list {
		if covers(p, a.workingDir) {
			set[a.name] = true
		}
	}
	count, ok2 := info.Get("compose")
	if !ok2 {
		count = 0
	}
	apps, ok3 := info.Get("apps")
	if !ok3 {
		apps = []any{}
	}
	return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "path", Val: p}, {Key: "count", Val: count}, {Key: "apps", Val: apps},
		{Key: "mounted", Val: mounted}, {Key: "covers_apps", Val: strList(sortedKeys(set), -1)}}, nil
}

func statusStrings(st jsonx.Ordered, key string) []string {
	v, _ := st.Get(key)
	var out []string
	for _, x := range anySlice(v) {
		out = append(out, pyx.Str(x))
	}
	return out
}

func anySlice(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	}
	return nil
}

func envOrdered(env [][2]string) jsonx.Ordered {
	out := jsonx.Ordered{}
	for _, kv := range env {
		out = append(out, jsonx.KV{Key: kv[0], Val: kv[1]})
	}
	return out
}

func anyStrings(xs []string) []any {
	out := []any{}
	for _, x := range xs {
		out = append(out, x)
	}
	return out
}

func (s *Service) trigger(ctx context.Context, ownCompose string, extra jsonx.Ordered) error {
	if s.Trigger == nil {
		return ErrNoTrigger
	}
	return s.Trigger(ctx, ownCompose, extra)
}

// ApplyPaths = apply_paths(): thêm volume <p>:<p> vào compose của AppManager rồi tạo lại (container phụ).
func (s *Service) ApplyPaths(ctx context.Context, paths []string) (jsonx.Ordered, error) {
	var clean []string
	for _, raw := range paths {
		ok, p := PathAllowed(raw)
		if !ok {
			return nil, bad(p)
		}
		if !slices.Contains(clean, p) {
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 || len(clean) > 10 {
		return nil, bad("Choose 1 to 10 folders")
	}
	st, err := s.DataStatus(ctx)
	if err != nil {
		return nil, err
	}
	if ca, _ := st.Get("can_apply"); !pyx.Truthy(ca) {
		return nil, bad("AppManager was not started with Docker Compose; add the volume to its run command manually")
	}
	mounted := statusStrings(st, "mounted")
	var added []string
	for _, p := range clean {
		if !anyCovers(mounted, p) {
			added = append(added, p)
		}
	}
	if len(added) == 0 {
		return nil, bad("These folders are already mounted")
	}
	var env [][2]string
	// Thư mục Data mặc định không có trên máy này → dùng thư mục đầu tiên cho sao lưu app
	if !anyCovers(mounted, s.appData()) && !isDir(s.appData()) {
		env = append(env, [2]string{"APPDATA_DIR", added[0]})
	}
	oc, _ := st.Get("own_compose")
	extra := jsonx.Ordered{{Key: "add_volumes", Val: anyStrings(added)}, {Key: "set_env", Val: envOrdered(env)}}
	if err := s.trigger(ctx, pyx.Str(oc), extra); err != nil {
		return nil, err
	}
	return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "added", Val: anyStrings(added)}, {Key: "env", Val: envOrdered(env)}}, nil
}

// UpdatePaths = update_paths(): bỏ volume cũ / thêm volume mới rồi tạo lại AppManager.
func (s *Service) UpdatePaths(ctx context.Context, add, remove []string) (jsonx.Ordered, error) {
	st, err := s.DataStatus(ctx)
	if err != nil {
		return nil, err
	}
	if av, _ := st.Get("available"); !pyx.Truthy(av) {
		r, _ := st.Get("reason")
		msg := pyx.Str(r)
		if msg == "" {
			msg = "AppManager is not running in Docker"
		}
		return nil, bad(msg)
	}
	if ca, _ := st.Get("can_apply"); !pyx.Truthy(ca) {
		return nil, bad("AppManager was not started with Docker Compose; change the volume in its run command manually")
	}
	fv, _ := st.Get("folders")
	var folders []jsonx.Ordered
	var current []string
	for _, f := range anySlice(fv) {
		o, _ := f.(jsonx.Ordered)
		folders = append(folders, o)
		current = append(current, pathOf(o))
	}
	var rem []string
	for _, raw := range remove {
		p := NormalizeHostPath(raw)
		if !slices.Contains(current, p) {
			return nil, bad(raw + " is not a data folder of AppManager")
		}
		if !slices.Contains(rem, p) {
			rem = append(rem, p)
		}
	}
	var added []string
	for _, raw := range add {
		ok, p := PathAllowed(raw)
		if !ok {
			return nil, bad(p)
		}
		if !slices.Contains(added, p) && !slices.Contains(rem, p) {
			added = append(added, p)
		}
	}
	var keep []string
	for _, p := range current {
		if !slices.Contains(rem, p) {
			keep = append(keep, p)
		}
	}
	var fresh []string
	for _, p := range added {
		if !anyCovers(keep, p) {
			fresh = append(fresh, p)
		}
	}
	if len(rem) == 0 && len(fresh) == 0 {
		return nil, bad("Nothing to change")
	}
	if len(fresh) > 10 {
		return nil, bad("Choose 1 to 10 folders")
	}
	oc, _ := st.Get("own_compose")
	ownCfg := pyx.Str(oc)
	after := append(append([]string{}, keep...), fresh...)
	if anyCovers(rem, ownCfg) && !anyCovers(after, ownCfg) {
		return nil, bad("AppManager's own docker-compose.yml (" + ownCfg + ") is in this folder; the new folder must still contain it")
	}
	var env [][2]string
	ad := s.appData()
	if anyCovers(rem, ad) && !anyCovers(after, ad) {
		target := ""
		if len(fresh) > 0 {
			target = fresh[0]
		} else if len(keep) > 0 {
			target = keep[0]
		}
		if target != "" {
			env = append(env, [2]string{"APPDATA_DIR", target})
		}
	}
	lostSet := map[string]bool{}
	for _, f := range folders {
		if slices.Contains(rem, pathOf(f)) {
			av, _ := f.Get("apps")
			for _, a := range anySlice(av) {
				lostSet[pyx.Str(a)] = true
			}
		}
	}
	extra := jsonx.Ordered{{Key: "add_volumes", Val: anyStrings(fresh)}, {Key: "remove_volumes", Val: anyStrings(rem)},
		{Key: "set_env", Val: envOrdered(env)}}
	if err := s.trigger(ctx, ownCfg, extra); err != nil {
		return nil, err
	}
	return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "added", Val: anyStrings(fresh)}, {Key: "removed", Val: anyStrings(rem)},
		{Key: "env", Val: envOrdered(env)}, {Key: "apps", Val: anyStrings(sortedKeys(lostSet))}}, nil
}

// anyCovers: một thư mục trong list chứa p (_covers(x, p)).
func anyCovers(list []string, p string) bool {
	for _, x := range list {
		if covers(x, p) {
			return true
		}
	}
	return false
}
