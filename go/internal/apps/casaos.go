package apps

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/yamlx"
	"go.yaml.in/yaml/v4"
)

// Meta = thông tin app CasaOS (load_casaos_metadata): đọc từ <CASAOS_APPS_DIR>/<app>/docker-compose.yml (khối x-casaos).
type Meta struct {
	AppID, ProjectName, ComposePath, Title, Icon, SourceHint, PortMap, Scheme, Index, Category, MainService string
	Services                                                                                                []string
}

// ynode = nút YAML đã giải (giữ thứ tự khoá).
type ynode = *yaml.Node

func mapGet(n ynode, key string) ynode {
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

func isNull(n ynode) bool { return n == nil || (n.Kind == yaml.ScalarNode && n.Tag == "!!null") }

// truthyNode ≈ bool(giá trị) của Python.
func truthyNode(n ynode) bool {
	if isNull(n) {
		return false
	}
	switch n.Kind {
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!str":
			return n.Value != ""
		case "!!bool":
			return n.Value == "true" || n.Value == "True" || n.Value == "TRUE"
		case "!!int", "!!float":
			var f float64
			if n.Decode(&f) == nil {
				return f != 0
			}
		}
		return true
	case yaml.MappingNode, yaml.SequenceNode:
		return len(n.Content) > 0
	case yaml.AliasNode:
		return truthyNode(n.Alias)
	}
	return true
}

// pyStrNode ≈ str(giá trị) của Python cho giá trị đơn (số, bool, chuỗi).
func pyStrNode(n ynode) string {
	if n == nil {
		return "None"
	}
	if n.Kind == yaml.AliasNode {
		return pyStrNode(n.Alias)
	}
	if n.Kind != yaml.ScalarNode {
		var v any
		n.Decode(&v)
		return fmt.Sprint(v)
	}
	switch n.Tag {
	case "!!bool":
		var b bool
		n.Decode(&b)
		if b {
			return "True"
		}
		return "False"
	case "!!int":
		var i int64
		if n.Decode(&i) == nil {
			return fmt.Sprint(i)
		}
	case "!!float":
		var f float64
		if n.Decode(&f) == nil {
			return jsonx.PyFloatRepr(f)
		}
	case "!!null":
		return "None"
	}
	return n.Value
}

// strOr = str(x.get(k) or def).
func strOr(n ynode, def string) string {
	if !truthyNode(n) {
		return def
	}
	return pyStrNode(n)
}

// localized = _extract_localized_str(): chuỗi, hoặc {en_US, en_us, vi_VN, giá trị đầu}.
func localized(n ynode, fallback string) string {
	if n == nil {
		return fallback
	}
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" {
		return n.Value
	}
	if n.Kind == yaml.MappingNode {
		for _, k := range []string{"en_US", "en_us", "vi_VN"} {
			if v := mapGet(n, k); truthyNode(v) {
				return pyStrNode(v)
			}
		}
		if len(n.Content) >= 2 {
			return pyStrNode(n.Content[1])
		}
		return fallback
	}
	return fallback
}

var rawGHRe = regexp.MustCompile(`raw\.githubusercontent\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)`)

// githubHint = _github_from_icon_or_meta().
func githubHint(x ynode) string {
	for _, k := range []string{"project_url", "source", "repository", "homepage"} {
		v := strings.TrimSpace(strOr(mapGet(x, k), ""))
		if strings.Contains(v, "github.com/") {
			return v
		}
	}
	if m := rawGHRe.FindStringSubmatch(strOr(mapGet(x, "icon"), "")); m != nil {
		return "https://github.com/" + m[1]
	}
	return ""
}

// LoadCasaOSMetadata = load_casaos_metadata(): khoá = tên thư mục (chữ thường), tên project, đường dẫn thư mục thật.
func LoadCasaOSMetadata(dir string) map[string]*Meta {
	out := map[string]*Meta{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		appDir := filepath.Join(dir, e.Name())
		if st, err := os.Stat(appDir); err != nil || !st.IsDir() {
			continue
		}
		compose := filepath.Join(appDir, "docker-compose.yml")
		if _, err := os.Stat(compose); err != nil {
			compose = filepath.Join(appDir, "docker-compose.yaml")
		}
		raw, err := os.ReadFile(compose)
		if err != nil {
			continue
		}
		var doc yaml.Node
		if yamlx.Unmarshal(raw, &doc) != nil {
			continue
		}
		var root ynode
		if len(doc.Content) > 0 {
			root = doc.Content[0]
		}
		if root != nil && !isNull(root) && root.Kind != yaml.MappingNode {
			continue // data.get(...) lỗi ở bản Python → bỏ qua app này
		}
		x := mapGet(root, "x-casaos")
		if !truthyNode(x) || x.Kind != yaml.MappingNode {
			x = nil
		}
		var services []string
		if sv := mapGet(root, "services"); sv != nil && sv.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(sv.Content); i += 2 {
				services = append(services, sv.Content[i].Value)
			}
		}
		main := ""
		if len(services) > 0 {
			main = services[0]
		}
		m := &Meta{
			AppID: e.Name(), ProjectName: strings.ToLower(strOr(mapGet(root, "name"), e.Name())), ComposePath: compose,
			Title: localized(mapGet(x, "title"), e.Name()), Icon: strOr(mapGet(x, "icon"), ""), SourceHint: githubHint(x),
			PortMap: strOr(mapGet(x, "port_map"), ""), Scheme: strOr(mapGet(x, "scheme"), "http"),
			Index: strOr(mapGet(x, "index"), "/"), Category: strOr(mapGet(x, "category"), "Other"),
			MainService: strOr(mapGet(x, "main"), main), Services: services,
		}
		out[strings.ToLower(e.Name())] = m
		out[m.ProjectName] = m
		out[resolveLoose(appDir)] = m
	}
	return out
}

// resolveLoose ≈ Path.resolve() (strict=False): theo symlink khi có, không có thì đường dẫn tuyệt đối gọn.
func resolveLoose(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		if a, err := filepath.Abs(r); err == nil {
			return a
		}
	}
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	// phần đầu tồn tại có thể là symlink: giải từng phần còn tồn tại
	dir, rest := a, ""
	for dir != "/" && dir != "." {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(r, rest)
		}
		dir, rest = filepath.Dir(dir), filepath.Join(filepath.Base(dir), rest)
	}
	return a
}

func filepathStat(p string) (os.FileInfo, error) {
	if p == "" {
		return nil, os.ErrNotExist
	}
	return os.Stat(p)
}
