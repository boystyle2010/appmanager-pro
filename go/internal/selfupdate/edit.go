package selfupdate

import (
	"fmt"
	"os"

	"github.com/boystyle2010/appmanager-pro/go/internal/compose"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

func hasEdit(job jsonx.Ordered) bool {
	return nonempty(job, "add_volumes") || nonempty(job, "remove_volumes") || nonempty(job, "set_env")
}

func nonempty(job jsonx.Ordered, k string) bool {
	v, ok := job.Get(k)
	if !ok || v == nil {
		return false
	}
	switch x := v.(type) {
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case jsonx.Ordered:
		return len(x) > 0
	default:
		return true
	}
}

// applyEdit = edit_compose(). Chỉ vá dòng volume / env (FIX-35), không dump cả file.
// compose_original được ghi vào file job TRƯỚC khi sửa compose (FIX-32).
func applyEdit(w *World, job jsonx.Ordered) (jsonx.Ordered, error) {
	path := job.Str("compose_path")
	raw, err := os.ReadFile(path)
	if err != nil {
		return job, err
	}
	if v, ok := job.Get("compose_original"); !ok || v == nil {
		job = job.Set("compose_original", string(raw))
		// FIX-32: bản Python chỉ giữ bản gốc trong bộ nhớ. Helper chết sau khi sửa file thì không còn gì để trả.
		if w != nil && w.DataDir != "" {
			if err := saveJob(w.DataDir, job); err != nil {
				return job, err
			}
		}
	}
	var env [][2]string
	if o, ok := envMap(job); ok {
		for _, kv := range o {
			env = append(env, [2]string{kv.Key, fmt.Sprint(kv.Val)})
		}
	}
	out, logs, err := compose.EditComposeText(string(raw), job.Str("service"), job.Str("container"), strList(job, "remove_volumes"), strList(job, "add_volumes"), env)
	if err != nil {
		return job, err
	}
	for _, l := range logs {
		w.log(l)
	}
	if err := pyx.WriteText(path, out); err != nil {
		return job, err
	}
	return job, nil
}

func strList(job jsonx.Ordered, key string) []string {
	v, _ := job.Get(key)
	xs, _ := v.([]any)
	var out []string
	for _, x := range xs {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func strSet(job jsonx.Ordered, key string) map[string]bool {
	out := map[string]bool{}
	for _, s := range strList(job, key) {
		out[s] = true
	}
	return out
}

func envMap(job jsonx.Ordered) (jsonx.Ordered, bool) {
	v, ok := job.Get("set_env")
	if !ok || v == nil {
		return nil, false
	}
	if o, ok := v.(jsonx.Ordered); ok {
		return o, len(o) > 0
	}
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil, false
	}
	var o jsonx.Ordered
	for k, val := range m {
		o = o.Set(k, val)
	}
	return o, true
}
