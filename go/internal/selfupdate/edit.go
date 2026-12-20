package selfupdate

import (
	"fmt"
	"os"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"gopkg.in/yaml.v3"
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

// applyEdit = edit_compose(). Dump YAML không khớp từng byte ruamel (ALLOWED_DIFF); volume / env thì khớp.
// compose_original được ghi vào file job TRƯỚC khi sửa compose (FIX-32). Dump YAML không khớp từng byte ruamel.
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
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return job, err
	}
	root := &doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	svc := findService(root, job.Str("service"), job.Str("container"))
	if svc == nil || svc.Kind != yaml.MappingNode {
		return job, fmt.Errorf("Cannot find the AppManager service in docker-compose.yml")
	}
	vols := ensureSeq(svc, "volumes")
	existing := map[string]bool{}
	for _, n := range vols.Content {
		existing[volSource(n)] = true
	}
	remove := strSet(job, "remove_volumes")
	if len(remove) > 0 {
		var keep []*yaml.Node
		for _, n := range vols.Content {
			src := volSource(n)
			if remove[src] {
				delete(existing, src)
				w.log("==> Removed volume " + src)
				continue
			}
			keep = append(keep, n)
		}
		vols.Content = keep
	}
	for _, p := range strList(job, "add_volumes") {
		if !existing[p] {
			vols.Content = append(vols.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: p + ":" + p})
			existing[p] = true
			w.log("==> Added volume " + p + ":" + p)
		}
	}
	if env, ok := envMap(job); ok {
		node := ensureEnv(svc)
		for _, kv := range env {
			setEnv(node, kv.Key, fmt.Sprint(kv.Val))
			w.log("==> Set environment " + kv.Key + "=" + fmt.Sprint(kv.Val))
		}
	}
	out, err := yaml.Marshal(root)
	if err != nil {
		return job, err
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return job, err
	}
	return job, nil
}

func findService(root *yaml.Node, service, container string) *yaml.Node {
	svcs := yGet(root, "services")
	if svcs == nil || svcs.Kind != yaml.MappingNode {
		return nil
	}
	if service != "" {
		if n := yGet(svcs, service); n != nil {
			return n
		}
	}
	for i := 0; i+1 < len(svcs.Content); i += 2 {
		n := svcs.Content[i+1]
		if n.Kind == yaml.MappingNode && yStr(n, "container_name") == container && container != "" {
			return n
		}
	}
	if len(svcs.Content) == 2 {
		return svcs.Content[1]
	}
	return nil
}

func yGet(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func yStr(n *yaml.Node, key string) string {
	v := yGet(n, key)
	if v == nil {
		return ""
	}
	return v.Value
}

func ensureSeq(svc *yaml.Node, key string) *yaml.Node {
	if n := yGet(svc, key); n != nil && n.Kind == yaml.SequenceNode {
		return n
	}
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	svc.Content = append(svc.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, n)
	return n
}

func volSource(n *yaml.Node) string {
	if n.Kind == yaml.ScalarNode {
		return strings.Split(n.Value, ":")[0]
	}
	if n.Kind == yaml.MappingNode {
		return yStr(n, "source")
	}
	return ""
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

func ensureEnv(svc *yaml.Node) *yaml.Node {
	if n := yGet(svc, "environment"); n != nil {
		return n
	}
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	svc.Content = append(svc.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "environment"}, n)
	return n
}

func setEnv(n *yaml.Node, key, val string) {
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				n.Content[i+1].Value = val
				return
			}
		}
		n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Value: val})
		return
	}
	item := key + "=" + val
	for _, c := range n.Content {
		if strings.SplitN(c.Value, "=", 2)[0] == key {
			c.Value = item
			return
		}
	}
	n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: item})
}
