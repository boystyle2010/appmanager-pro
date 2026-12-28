package compose

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/yamlx"
	"go.yaml.in/yaml/v4"
)

var secretWords = []string{"PASS", "SECRET", "TOKEN", "API_KEY", "APIKEY", "AUTH_KEY", "PRIVATE_KEY"}

// ParseYAMLToUI = parse_yaml_to_ui().
func ParseYAMLToUI(raw, preferred string) (jsonx.Ordered, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("No 'services' section found in docker-compose.yml")
	}
	_, root, err := loadDoc(raw)
	if err != nil {
		return nil, err
	}
	svcs := yMap(root, "services")
	if svcs == nil || svcs.Kind != yaml.MappingNode || len(svcs.Content) < 2 {
		return nil, fmt.Errorf("No 'services' section found in docker-compose.yml")
	}
	var names []any
	var nameStr []string
	for i := 0; i+1 < len(svcs.Content); i += 2 {
		names = append(names, svcs.Content[i].Value)
		nameStr = append(nameStr, svcs.Content[i].Value)
	}
	xRoot := yMap(root, "x-casaos")
	selected := ""
	if preferred != "" && hasName(nameStr, preferred) {
		selected = preferred
	}
	if selected == "" && xRoot != nil {
		if main := yStr(xRoot, "main"); hasName(nameStr, main) {
			selected = main
		}
	}
	if selected == "" {
		selected = nameStr[0]
	}
	svc := yChild(svcs, selected)
	xSvc := yMap(svc, "x-casaos")
	desc := map[string]string{}
	if xSvc != nil {
		if envs := ySeq(xSvc, "envs"); envs != nil {
			for _, e := range envs.Content {
				if e.Kind != yaml.MappingNode {
					continue
				}
				k := yStr(e, "container")
				if k != "" {
					desc[k] = localized(yGet(e, "description"))
				}
			}
		}
	}
	ports := []any{}
	if p := ySeq(svc, "ports"); p != nil {
		for _, e := range p.Content {
			ports = append(ports, parsePort(e))
		}
	}
	vols := []any{}
	if v := ySeq(svc, "volumes"); v != nil {
		for _, e := range v.Content {
			vols = append(vols, parseVol(e))
		}
	}
	restart := yStr(svc, "restart")
	if restart == "" {
		restart = "unless-stopped"
	}
	return jsonx.Ordered{
		{Key: "selected_service", Val: selected},
		{Key: "services", Val: names},
		{Key: "service", Val: jsonx.Ordered{
			{Key: "image", Val: yStr(svc, "image")},
			{Key: "container_name", Val: yStr(svc, "container_name")},
			{Key: "restart", Val: restart},
			{Key: "network_mode", Val: yStr(svc, "network_mode")},
			{Key: "privileged", Val: yBool(svc, "privileged")},
			{Key: "ports", Val: ports},
			{Key: "volumes", Val: vols},
			{Key: "environment", Val: parseEnv(yGet(svc, "environment"), desc)},
		}},
		{Key: "casaos", Val: jsonx.Ordered{
			{Key: "has_block", Val: xRoot != nil && len(xRoot.Content) > 0},
			{Key: "title", Val: localized(yGet(xRoot, "title"))},
			{Key: "icon", Val: yStr(xRoot, "icon")},
			{Key: "port_map", Val: yStr(xRoot, "port_map")},
			{Key: "scheme", Val: orStr(yStr(xRoot, "scheme"), "http")},
			{Key: "index", Val: orStr(yStr(xRoot, "index"), "/")},
			{Key: "category", Val: orStr(yStr(xRoot, "category"), "Utilities")},
		}},
	}, nil
}

// MergeUIIntoYAML = merge_ui_into_yaml().
// File dạng khối: chỉ vá đúng khoá vừa đổi (FIX-35). Khứ hồi form không đổi một byte (C-yaml-02).
// Service viết một dòng `{…}` thì không có chỗ để vá — dump cả file (ALLOWED_DIFF).
func MergeUIIntoYAML(base string, ui any) (string, error) {
	out, dumped, err := mergeSplice(base, ui)
	if err != nil || !dumped {
		return out, err
	}
	return mergeByDump(base, ui)
}

// mergeByDump là đường cũ: sửa cây rồi viết lại cả file. Chỉ khi mergeSplice không vá được.
func mergeByDump(base string, ui any) (string, error) {
	doc, root, err := loadDoc(base)
	if err != nil {
		return "", err
	}
	svcs := yMap(root, "services")
	if svcs == nil {
		svcs = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		ySet(root, "services", svcs)
	}
	selected := strOf(uiField(ui, "selected_service"))
	if selected == "" || yChild(svcs, selected) == nil {
		if len(svcs.Content) >= 2 {
			selected = svcs.Content[0].Value
		} else {
			return "", fmt.Errorf("No 'services' section found in docker-compose.yml")
		}
	}
	svc := yChild(svcs, selected)
	if svc == nil || svc.Kind != yaml.MappingNode {
		return "", fmt.Errorf("Cannot find service %s", selected)
	}
	sui, _ := uiField(ui, "service")
	if img := strings.TrimSpace(strOf(uiField(sui, "image"))); img != "" {
		ySet(svc, "image", yScalar(img))
	}
	setOrDel(svc, "container_name", strings.TrimSpace(strOf(uiField(sui, "container_name"))))
	if r := strings.TrimSpace(strOf(uiField(sui, "restart"))); yGet(svc, "restart") != nil || (r != "" && r != "unless-stopped") {
		setOrDel(svc, "restart", r)
	}
	setOrDel(svc, "network_mode", strings.TrimSpace(strOf(uiField(sui, "network_mode"))))
	if truthAny(uiField(sui, "privileged")) {
		ySet(svc, "privileged", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
	} else if yGet(svc, "privileged") != nil {
		yDel(svc, "privileged")
	}
	origPorts := seqNodes(yGet(svc, "ports"))
	useLongPorts := yMap(root, "x-casaos") != nil || anyMap(origPorts)
	var cleanP []*yaml.Node
	for _, p := range asList(uiField(sui, "ports")) {
		cPort := strings.TrimSpace(strOf(uiField(p, "container")))
		hPort := strings.TrimSpace(strOf(uiField(p, "host")))
		proto := strings.ToLower(strings.TrimSpace(strOf(uiField(p, "protocol"))))
		if proto == "" {
			proto = "tcp"
		}
		if cPort == "" {
			continue
		}
		if useLongPorts && !strings.Contains(hPort, ":") && digits(cPort) {
			entry := popLong(&origPorts, "target", cPort)
			if entry == nil {
				entry = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			}
			ySet(entry, "target", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: cPort})
			ySet(entry, "protocol", yScalar(proto))
			if hPort != "" {
				ySet(entry, "published", yScalar(hPort))
			} else {
				yDel(entry, "published")
			}
			cleanP = append(cleanP, entry)
		} else {
			base := cPort
			if hPort != "" {
				base = hPort + ":" + cPort
			}
			if proto != "tcp" {
				base += "/" + proto
			}
			cleanP = append(cleanP, yScalar(base))
		}
	}
	if len(cleanP) > 0 {
		ySet(svc, "ports", seqOf(cleanP))
	} else if yGet(svc, "ports") != nil {
		yDel(svc, "ports")
	}
	origVols := seqNodes(yGet(svc, "volumes"))
	useLongVols := anyMap(origVols)
	var cleanV []*yaml.Node
	for _, v := range asList(uiField(sui, "volumes")) {
		src := strings.TrimSpace(strOf(uiField(v, "source")))
		dst := strings.TrimSpace(strOf(uiField(v, "target")))
		ro := truthAny(uiField(v, "read_only"))
		if dst == "" {
			continue
		}
		if useLongVols && src != "" {
			entry := popLong(&origVols, "target", dst)
			if entry == nil {
				kind := "volume"
				if strings.HasPrefix(src, "/") || strings.HasPrefix(src, ".") || strings.HasPrefix(src, "~") {
					kind = "bind"
				}
				entry = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				ySet(entry, "type", yScalar(kind))
				if kind == "bind" {
					bind := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
					ySet(bind, "create_host_path", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
					ySet(entry, "bind", bind)
				}
			}
			ySet(entry, "source", yScalar(src))
			ySet(entry, "target", yScalar(dst))
			if ro {
				ySet(entry, "read_only", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
			} else {
				yDel(entry, "read_only")
			}
			cleanV = append(cleanV, entry)
		} else {
			s := dst
			if src != "" {
				s = src + ":" + dst
			}
			if mode := joinFlags(strOf(uiField(v, "flags")), ro); mode != "" {
				s += ":" + mode
			}
			cleanV = append(cleanV, yScalar(s))
		}
	}
	if len(cleanV) > 0 {
		ySet(svc, "volumes", seqOf(cleanV))
	} else if yGet(svc, "volumes") != nil {
		yDel(svc, "volumes")
	}
	envList := asList(uiField(sui, "environment"))
	if orig := yGet(svc, "environment"); orig != nil && orig.Kind == yaml.MappingNode {
		m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, e := range envList {
			k := strings.TrimSpace(strOf(uiField(e, "key")))
			if k == "" {
				continue
			}
			ySet(m, k, yScalar(envVal(e)))
		}
		if len(m.Content) > 0 {
			ySet(svc, "environment", m)
		} else {
			yDel(svc, "environment")
		}
	} else {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, e := range envList {
			k := strings.TrimSpace(strOf(uiField(e, "key")))
			if k == "" {
				continue
			}
			item := k + "=" + envVal(e)
			if truthAny(uiField(e, "from_host")) && envVal(e) == "" && !truthAny(uiField(e, "is_bool")) {
				item = k
			}
			seq.Content = append(seq.Content, yScalar(item))
		}
		if len(seq.Content) > 0 {
			ySet(svc, "environment", seq)
		} else if yGet(svc, "environment") != nil {
			yDel(svc, "environment")
		}
	}
	cui, _ := uiField(ui, "casaos")
	if truthAny(uiField(cui, "has_block")) || strings.TrimSpace(strOf(uiField(cui, "title"))) != "" || strings.TrimSpace(strOf(uiField(cui, "icon"))) != "" {
		x := yMap(root, "x-casaos")
		if x == nil {
			x = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			ySet(root, "x-casaos", x)
		}
		if title := strings.TrimSpace(strOf(uiField(cui, "title"))); title != "" {
			if cur := yGet(x, "title"); cur != nil && cur.Kind == yaml.MappingNode {
				lang := "en_US"
				if yGet(cur, "en_US") == nil {
					if yGet(cur, "en_us") != nil {
						lang = "en_us"
					} else if len(cur.Content) >= 2 {
						lang = cur.Content[0].Value
					}
				}
				if localized(cur) != title {
					ySet(cur, lang, yScalar(title))
				}
			} else if cur == nil || cur.Kind != yaml.ScalarNode || cur.Value != title {
				m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				ySet(m, "en_US", yScalar(title))
				ySet(x, "title", m)
			}
		}
		for _, key := range []string{"icon", "port_map"} {
			if _, ok := uiField(cui, key); ok {
				val := strings.TrimSpace(strOf(uiField(cui, key)))
				if val != "" || yGet(x, key) != nil {
					ySet(x, key, yScalar(val))
				}
			}
		}
		if sch := strings.TrimSpace(strOf(uiField(cui, "scheme"))); sch != "" && (yGet(x, "scheme") != nil || sch != "http") {
			ySet(x, "scheme", yScalar(sch))
		}
		if _, ok := uiField(cui, "index"); ok {
			idx := strings.TrimSpace(strOf(uiField(cui, "index")))
			if idx == "" {
				idx = "/"
			}
			if yGet(x, "index") != nil || idx != "/" {
				ySet(x, "index", yScalar(idx))
			}
		}
		if cat := strings.TrimSpace(strOf(uiField(cui, "category"))); cat != "" && (yGet(x, "category") != nil || cat != "Utilities") {
			ySet(x, "category", yScalar(cat))
		}
	}
	return dumpDoc(doc)
}

func envVal(e any) string {
	if truthAny(uiField(e, "is_bool")) {
		if truthAny(uiField(e, "bool_val")) {
			return "true"
		}
		return "false"
	}
	return strOf(uiField(e, "value"))
}

func setOrDel(svc *yaml.Node, key, val string) {
	if val != "" {
		ySet(svc, key, yScalar(val))
	} else if yGet(svc, key) != nil {
		yDel(svc, key)
	}
}

func loadDoc(raw string) (*yaml.Node, *yaml.Node, error) {
	var doc yaml.Node
	if err := yamlx.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("Invalid YAML root: expected a mapping")
	}
	return &doc, doc.Content[0], nil
}

func dumpDoc(doc *yaml.Node) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	err := enc.Encode(doc.Content[0])
	_ = enc.Close()
	if err != nil {
		return "", err
	}
	return buf.String(), nil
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

func yMap(n *yaml.Node, key string) *yaml.Node {
	c := yGet(n, key)
	if c != nil && c.Kind == yaml.MappingNode {
		return c
	}
	return nil
}

func ySeq(n *yaml.Node, key string) *yaml.Node {
	c := yGet(n, key)
	if c != nil && c.Kind == yaml.SequenceNode {
		return c
	}
	return nil
}

func yChild(m *yaml.Node, key string) *yaml.Node { return yMap(m, key) }

func yStr(n *yaml.Node, key string) string {
	c := yGet(n, key)
	if c == nil || c.Kind != yaml.ScalarNode || c.Tag == "!!null" {
		return ""
	}
	return c.Value
}

func yBool(n *yaml.Node, key string) bool {
	c := yGet(n, key)
	if c == nil || c.Kind != yaml.ScalarNode {
		return false
	}
	return c.Tag == "!!bool" && strings.EqualFold(c.Value, "true")
}

func ySet(m *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, val)
}

func yDel(m *yaml.Node, key string) {
	var keep []*yaml.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			continue
		}
		keep = append(keep, m.Content[i], m.Content[i+1])
	}
	m.Content = keep
}

func yScalar(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}

func seqOf(ns []*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: ns}
}

func seqNodes(n *yaml.Node) []*yaml.Node {
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	out := append([]*yaml.Node(nil), n.Content...)
	return out
}

func popLong(entries *[]*yaml.Node, key, value string) *yaml.Node {
	arr := *entries
	for i, e := range arr {
		if e.Kind == yaml.MappingNode {
			if g := yGet(e, key); g != nil && g.Value == value {
				*entries = append(arr[:i], arr[i+1:]...)
				return e
			}
		}
	}
	return nil
}

func anyMap(ns []*yaml.Node) bool {
	for _, n := range ns {
		if n.Kind == yaml.MappingNode {
			return true
		}
	}
	return false
}

func parsePort(n *yaml.Node) jsonx.Ordered {
	if n.Kind == yaml.MappingNode {
		proto := yStr(n, "protocol")
		if proto == "" {
			proto = "tcp"
		}
		return jsonx.Ordered{{Key: "host", Val: yStr(n, "published")}, {Key: "container", Val: yStr(n, "target")}, {Key: "protocol", Val: strings.ToLower(proto)}}
	}
	s := strings.TrimSpace(n.Value)
	proto := "tcp"
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s, proto = s[:i], strings.ToLower(s[i+1:])
	}
	parts := strings.Split(s, ":")
	host, cont := "", ""
	switch len(parts) {
	case 1:
		cont = parts[0]
	case 2:
		host, cont = parts[0], parts[1]
	default:
		host, cont = parts[0]+":"+parts[1], parts[2]
	}
	return jsonx.Ordered{{Key: "host", Val: host}, {Key: "container", Val: cont}, {Key: "protocol", Val: proto}}
}

func parseVol(n *yaml.Node) jsonx.Ordered {
	if n.Kind == yaml.MappingNode {
		return jsonx.Ordered{
			{Key: "source", Val: yStr(n, "source")}, {Key: "target", Val: yStr(n, "target")},
			{Key: "read_only", Val: yBool(n, "read_only")}, {Key: "flags", Val: ""},
		}
	}
	s := strings.TrimSpace(n.Value)
	parts := strings.Split(s, ":")
	src, dst, flags := "", "", ""
	ro := false
	switch len(parts) {
	case 1:
		dst = parts[0]
	case 2:
		src, dst = parts[0], parts[1]
	default:
		src, dst = parts[0], parts[1]
		flags, ro = splitVolFlags(strings.Join(parts[2:], ":"))
	}
	return jsonx.Ordered{
		{Key: "source", Val: src}, {Key: "target", Val: dst},
		{Key: "read_only", Val: ro}, {Key: "flags", Val: flags},
	}
}

func parseEnv(n *yaml.Node, desc map[string]string) []any {
	type pair struct {
		k, v     string
		fromHost bool
	}
	var pairs []pair
	if n == nil {
		return []any{}
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			v := ""
			if n.Content[i+1].Tag != "!!null" {
				v = n.Content[i+1].Value
			}
			pairs = append(pairs, pair{n.Content[i].Value, v, false})
		}
	} else if n.Kind == yaml.SequenceNode {
		for _, e := range n.Content {
			s := e.Value
			if i := strings.Index(s, "="); i >= 0 {
				pairs = append(pairs, pair{strings.TrimSpace(s[:i]), s[i+1:], false})
			} else {
				pairs = append(pairs, pair{strings.TrimSpace(s), "", true})
			}
		}
	}
	out := []any{}
	for _, p := range pairs {
		if p.k == "" {
			continue
		}
		low := strings.ToLower(strings.TrimSpace(p.v))
		// FIX-38: khoá mật có giá trị đúng chữ true/false vẫn là mật khẩu, không thành ô tick.
		secret := hasSecret(strings.ToUpper(p.k))
		isBool := !secret && (low == "true" || low == "false")
		out = append(out, jsonx.Ordered{
			{Key: "key", Val: p.k}, {Key: "value", Val: p.v}, {Key: "from_host", Val: p.fromHost},
			{Key: "is_bool", Val: isBool}, {Key: "bool_val", Val: low == "true"},
			{Key: "is_secret", Val: secret}, {Key: "reveal", Val: false}, {Key: "description", Val: desc[p.k]},
		})
	}
	return out
}

// splitVolFlags tách cờ sau destination. "ro" (đúng một token) là read-only; Z, z, cached, rw… giữ nguyên (FIX-37).
func splitVolFlags(mode string) (flags string, ro bool) {
	var keep []string
	for _, t := range strings.Split(mode, ",") {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if strings.EqualFold(t, "ro") {
			ro = true
			continue
		}
		keep = append(keep, t)
	}
	return strings.Join(keep, ","), ro
}

func hasSecret(ku string) bool {
	for _, w := range secretWords {
		if strings.Contains(ku, w) {
			return true
		}
	}
	return false
}

func localized(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	if n.Kind == yaml.ScalarNode && n.Tag != "!!null" {
		return n.Value
	}
	if n.Kind == yaml.MappingNode {
		if s := yStr(n, "en_US"); s != "" {
			return s
		}
		if s := yStr(n, "en_us"); s != "" {
			return s
		}
		if len(n.Content) >= 2 {
			return n.Content[1].Value
		}
	}
	return ""
}

func hasName(names []string, s string) bool {
	for _, n := range names {
		if n == s {
			return true
		}
	}
	return false
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func uiField(v any, k string) (any, bool) {
	switch o := v.(type) {
	case jsonx.Ordered:
		return o.Get(k)
	case map[string]any:
		x, ok := o[k]
		return x, ok
	default:
		return nil, false
	}
}

func strOf(v any, _ bool) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	default:
		if x == nil {
			return ""
		}
		return fmt.Sprint(x)
	}
}

func truthAny(v any, ok bool) bool {
	if !ok {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != "" && x != "false" && x != "0"
	default:
		return x != nil
	}
}

func asList(v any, ok bool) []any {
	if !ok || v == nil {
		return nil
	}
	a, _ := v.([]any)
	return a
}
