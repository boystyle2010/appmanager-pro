package compose

import (
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// Lớp đọc YAML dùng cho kiểm tra compose: yaml.v3 Node đóng vai CommentedMap / CommentedSeq của ruamel (giữ dòng / cột,
// cột tính theo ký tự, gốc 1). Alias đi tới node gốc (ruamel cũng dùng chung đối tượng → vị trí = chỗ đặt anchor).

func res(n *yaml.Node) *yaml.Node {
	for i := 0; n != nil && n.Kind == yaml.AliasNode && i < 100; i++ {
		n = n.Alias
	}
	return n
}

func isMap(n *yaml.Node) bool { n = res(n); return n != nil && n.Kind == yaml.MappingNode }
func isSeq(n *yaml.Node) bool { n = res(n); return n != nil && n.Kind == yaml.SequenceNode }

func isNull(n *yaml.Node) bool {
	n = res(n)
	return n == nil || (n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null")
}

func isBool(n *yaml.Node) bool {
	n = res(n)
	return n != nil && n.Kind == yaml.ScalarNode && n.ShortTag() == "!!bool"
}

// pyStr = str(giá trị) của Python cho node đã dựng bởi ruamel.
func pyStr(n *yaml.Node) string {
	n = res(n)
	if n == nil {
		return "None"
	}
	switch n.Kind {
	case yaml.MappingNode, yaml.SequenceNode:
		return pyRepr(n)
	}
	switch n.ShortTag() {
	case "!!null":
		return "None"
	case "!!bool":
		if strings.EqualFold(n.Value, "true") {
			return "True"
		}
		return "False"
	case "!!int":
		if v, err := strconv.ParseInt(strings.ReplaceAll(n.Value, "_", ""), 0, 64); err == nil {
			return strconv.FormatInt(v, 10)
		}
	case "!!float":
		if f, err := strconv.ParseFloat(strings.ReplaceAll(n.Value, "_", ""), 64); err == nil {
			return jsonx.PyFloatRepr(f)
		}
		switch strings.ToLower(strings.TrimLeft(n.Value, "+")) {
		case ".inf":
			return "inf"
		case "-.inf":
			return "-inf"
		case ".nan":
			return "nan"
		}
	}
	return n.Value
}

// pyRepr = repr(giá trị) (dict / list kiểu Python) — dùng trong câu "found duplicate key".
func pyRepr(n *yaml.Node) string {
	n = res(n)
	if n == nil {
		return "None"
	}
	switch n.Kind {
	case yaml.MappingNode:
		var parts []string
		for _, e := range entries(n) {
			parts = append(parts, pyRepr(e.k)+": "+pyRepr(e.v))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case yaml.SequenceNode:
		var parts []string
		for _, x := range n.Content {
			parts = append(parts, pyRepr(x))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	switch n.ShortTag() {
	case "!!null", "!!bool", "!!int", "!!float":
		return pyStr(n)
	}
	return pyx.Repr(n.Value)
}

type entry struct {
	key    string     // str(khoá)
	k, v   *yaml.Node // v đã theo alias
	merged bool       // khoá lấy từ "<<" (ruamel: không có vị trí riêng → vị trí của map)
}

func isMergeKey(k *yaml.Node) bool {
	return k.Kind == yaml.ScalarNode && k.ShortTag() == "!!merge"
}

// entries = các cặp của map theo thứ tự ruamel: khoá của chính map trước, rồi khoá gộp từ "<<" (nguồn đầu thắng,
// khoá đã có thì bỏ).
func entries(n *yaml.Node) []entry {
	n = res(n)
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	var out []entry
	seen := map[string]bool{}
	var merges []*yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if isMergeKey(k) {
			merges = append(merges, v)
			continue
		}
		key := pyStr(k)
		seen[key] = true
		out = append(out, entry{key, k, res(v), false})
	}
	for _, mv := range merges {
		mv = res(mv)
		var srcs []*yaml.Node
		if mv != nil && mv.Kind == yaml.SequenceNode {
			srcs = mv.Content
		} else {
			srcs = []*yaml.Node{mv}
		}
		for _, src := range srcs {
			for _, e := range entries(src) {
				if !seen[e.key] {
					seen[e.key] = true
					out = append(out, entry{e.key, e.k, e.v, true})
				}
			}
		}
	}
	return out
}

// get = node.get(key) / key in node với khoá là CHUỖI (khoá số / bool của YAML không bằng chuỗi như ở Python).
func get(n *yaml.Node, key string) (*yaml.Node, bool) {
	for _, e := range entries(n) {
		if e.key == key && e.k != nil && e.k.ShortTag() == "!!str" {
			return e.v, true
		}
	}
	return nil, false
}

// pos = vị trí node (gốc 1) như node.lc.line / col.
func pos(n *yaml.Node) (int, int) {
	n = res(n)
	if n == nil {
		return 1, 1
	}
	return n.Line, n.Column
}
