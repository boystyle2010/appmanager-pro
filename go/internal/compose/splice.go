package compose

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v4"
)

// op thay một đoạn dòng [start, end) bằng repl. start == end là chèn vào trước dòng start.
type op struct {
	start, end int
	repl       string
}

func addOp(ops *[]op, o op) {
	if o.repl == "" && o.start == o.end {
		return
	}
	if o.start == o.end {
		for i := range *ops {
			if (*ops)[i].start == o.start && (*ops)[i].end == o.end {
				(*ops)[i].repl += o.repl
				return
			}
		}
	}
	*ops = append(*ops, o)
}

func splitKeep(s string) []string {
	if s == "" {
		return nil
	}
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

func trimNL(s string) string { return strings.TrimRight(s, "\r\n") }

func applyOps(lines []string, ops []op) string {
	for i := 1; i < len(ops); i++ {
		j := i
		for j > 0 && ops[j].start > ops[j-1].start {
			ops[j], ops[j-1] = ops[j-1], ops[j]
			j--
		}
	}
	for _, o := range ops {
		var mid []string
		if o.repl != "" {
			mid = splitKeep(o.repl)
		}
		next := append([]string{}, lines[:o.start]...)
		next = append(next, mid...)
		if o.end <= len(lines) {
			next = append(next, lines[o.end:]...)
		}
		lines = next
	}
	return strings.Join(lines, "")
}

func keyPair(m *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := m.Content[i]
		if k.Kind == yaml.ScalarNode && k.Value == key {
			return k, m.Content[i+1]
		}
	}
	return nil, nil
}

func nestedAfter(lines []string, from, ind int) bool {
	for j := from; j < len(lines); j++ {
		raw := trimNL(lines[j])
		t := strings.TrimSpace(raw)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		return indentOf(raw) > ind
	}
	return false
}

// blockSpan = dòng của khoá và các dòng con thụt vào hơn. Chú thích ngang hàng thuộc khoá sau.
func blockSpan(lines []string, keyLine int) (int, int) {
	start := keyLine - 1
	if start < 0 || start >= len(lines) {
		return 0, 0
	}
	ind := indentOf(trimNL(lines[start]))
	end := start + 1
	i := start + 1
	for i < len(lines) {
		raw := trimNL(lines[i])
		t := strings.TrimSpace(raw)
		if t == "" || strings.HasPrefix(t, "#") {
			if nestedAfter(lines, i+1, ind) {
				i++
				continue
			}
			break
		}
		if indentOf(raw) <= ind {
			break
		}
		end = i + 1
		i++
	}
	return start, end
}

func childIndent(lines []string, m *yaml.Node) int {
	if m != nil && len(m.Content) > 0 && m.Content[0].Line > 0 && m.Content[0].Line <= len(lines) {
		return indentOf(trimNL(lines[m.Content[0].Line-1]))
	}
	return 4
}

func insertAt(lines []string, m *yaml.Node) int {
	if m == nil || len(m.Content) == 0 || m.Content[0].Line < 1 || m.Content[0].Line > len(lines) {
		return len(lines)
	}
	first := m.Content[0]
	ind := indentOf(trimNL(lines[first.Line-1]))
	last := first.Line - 1
	for i := first.Line; i < len(lines); i++ {
		t := trimNL(lines[i])
		s := strings.TrimSpace(t)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if indentOf(t) < ind || strings.HasPrefix(s, "---") || strings.HasPrefix(s, "...") {
			break
		}
		last = i
	}
	return last + 1
}

func scalarText(v string) string {
	if s := plain(v); s != "" {
		return s
	}
	return dquote(v)
}

func joinFlags(flags string, ro bool) string {
	flags = strings.TrimSpace(flags)
	if ro {
		if flags == "" {
			return "ro"
		}
		return flags + ",ro"
	}
	return flags
}

func setScalar(lines []string, parent *yaml.Node, key, want string, wantPresent bool) []op {
	k, v := keyPair(parent, key)
	if !wantPresent {
		if k == nil || k.Line < 1 {
			return nil
		}
		s, e := blockSpan(lines, k.Line)
		return []op{{s, e, ""}}
	}
	if v != nil && v.Kind == yaml.ScalarNode && v.Tag != "!!null" && v.Value == want {
		return nil
	}
	if v != nil && v.Line > 0 && v.Kind == yaml.ScalarNode && v.Style&(yaml.LiteralStyle|yaml.FoldedStyle) == 0 && v.Anchor == "" {
		tmp := append([]string{}, lines...)
		if out, ok := replaceValue(tmp, v, want); ok {
			nl := splitKeep(out)
			li := v.Line - 1
			if li >= 0 && li < len(nl) && li < len(lines) && nl[li] != lines[li] {
				return []op{{li, li + 1, nl[li]}}
			}
			return nil
		}
	}
	if k != nil && k.Line > 0 {
		s, e := blockSpan(lines, k.Line)
		ind := indentOf(trimNL(lines[s]))
		return []op{{s, e, strings.Repeat(" ", ind) + key + ": " + scalarText(want) + "\n"}}
	}
	ind := childIndent(lines, parent)
	at := insertAt(lines, parent)
	return []op{{at, at, strings.Repeat(" ", ind) + key + ": " + scalarText(want) + "\n"}}
}

func formatSeq(key string, ind, itemInd int, items []string) string {
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", ind))
	b.WriteString(key)
	b.WriteString(":\n")
	for _, it := range items {
		b.WriteString(strings.Repeat(" ", itemInd))
		b.WriteString("- ")
		b.WriteString(scalarText(it))
		b.WriteString("\n")
	}
	return b.String()
}

func itemIndent(lines []string, seq *yaml.Node, keyInd int) int {
	if seq != nil {
		for _, n := range seq.Content {
			if n.Line > 0 && n.Line <= len(lines) {
				return indentOf(trimNL(lines[n.Line-1]))
			}
		}
	}
	return keyInd + 2
}

func replaceSeq(lines []string, parent *yaml.Node, key string, items []string) []op {
	k, v := keyPair(parent, key)
	var seq *yaml.Node
	if v != nil && v.Kind == yaml.SequenceNode {
		seq = v
	}
	if len(items) == 0 {
		if k == nil || k.Line < 1 {
			return nil
		}
		s, e := blockSpan(lines, k.Line)
		return []op{{s, e, ""}}
	}
	if k != nil && k.Line > 0 {
		s, e := blockSpan(lines, k.Line)
		ind := indentOf(trimNL(lines[s]))
		return []op{{s, e, formatSeq(key, ind, itemIndent(lines, seq, ind), items)}}
	}
	ind := childIndent(lines, parent)
	at := insertAt(lines, parent)
	return []op{{at, at, formatSeq(key, ind, ind+2, items)}}
}

func patchScalarItems(lines []string, seq *yaml.Node, rendered []string) ([]op, bool) {
	if seq == nil || seq.Kind != yaml.SequenceNode || seq.Style&yaml.FlowStyle != 0 {
		return nil, false
	}
	if len(seq.Content) != len(rendered) {
		return nil, false
	}
	var ops []op
	for i, n := range seq.Content {
		if n.Kind != yaml.ScalarNode || n.Line < 1 || n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
			return nil, false
		}
		if n.Value == rendered[i] {
			continue
		}
		tmp := append([]string{}, lines...)
		out, ok := replaceValue(tmp, n, rendered[i])
		if !ok {
			return nil, false
		}
		nl := splitKeep(out)
		li := n.Line - 1
		if li < 0 || li >= len(nl) || li >= len(lines) {
			return nil, false
		}
		if nl[li] != lines[li] {
			ops = append(ops, op{li, li + 1, nl[li]})
		}
	}
	return ops, true
}

func portCanon(p any) (string, bool) {
	c := strings.TrimSpace(strOf(uiField(p, "container")))
	if c == "" {
		return "", false
	}
	h := strings.TrimSpace(strOf(uiField(p, "host")))
	proto := strings.ToLower(strings.TrimSpace(strOf(uiField(p, "protocol"))))
	if proto == "" {
		proto = "tcp"
	}
	base := c
	if h != "" {
		base = h + ":" + c
	}
	if proto != "tcp" {
		base += "/" + proto
	}
	return base, true
}

func volCanon(v any) (string, bool) {
	dst := strings.TrimSpace(strOf(uiField(v, "target")))
	if dst == "" {
		return "", false
	}
	src := strings.TrimSpace(strOf(uiField(v, "source")))
	s := dst
	if src != "" {
		s = src + ":" + dst
	}
	mode := joinFlags(strOf(uiField(v, "flags")), truthAny(uiField(v, "read_only")))
	if mode != "" {
		s += ":" + mode
	}
	return s, true
}

type envWant struct {
	key, val string
	fromHost bool
	isBool   bool
	boolVal  bool
}

func envFromUI(e any) (envWant, bool) {
	k := strings.TrimSpace(strOf(uiField(e, "key")))
	if k == "" {
		return envWant{}, false
	}
	return envWant{
		key: k, val: strOf(uiField(e, "value")), fromHost: truthAny(uiField(e, "from_host")),
		isBool: truthAny(uiField(e, "is_bool")), boolVal: truthAny(uiField(e, "bool_val")),
	}, true
}

func (e envWant) effective() string {
	if e.isBool {
		if e.boolVal {
			return "true"
		}
		return "false"
	}
	return e.val
}

func (e envWant) render() string {
	if e.fromHost && !e.isBool && e.val == "" {
		return e.key
	}
	return e.key + "=" + e.effective()
}

func sameEnv(a, b envWant) bool {
	return a.key == b.key && a.fromHost == b.fromHost && a.isBool == b.isBool && a.boolVal == b.boolVal && a.val == b.val
}

func fileEnv(n *yaml.Node) envWant {
	if n == nil || n.Kind != yaml.ScalarNode {
		return envWant{}
	}
	s := n.Value
	w := envWant{}
	if i := strings.Index(s, "="); i >= 0 {
		w.key = strings.TrimSpace(s[:i])
		w.val = s[i+1:]
	} else {
		w.key = strings.TrimSpace(s)
		w.fromHost = true
	}
	low := strings.ToLower(strings.TrimSpace(w.val))
	w.isBool = !hasSecret(strings.ToUpper(w.key)) && (low == "true" || low == "false")
	w.boolVal = low == "true"
	return w
}

func fileEnvMap(k, v *yaml.Node) envWant {
	val := ""
	if v != nil && v.Tag != "!!null" {
		val = v.Value
	}
	w := envWant{key: k.Value, val: val}
	low := strings.ToLower(strings.TrimSpace(val))
	w.isBool = !hasSecret(strings.ToUpper(w.key)) && (low == "true" || low == "false")
	w.boolVal = low == "true"
	return w
}

func seqSame(file, want []string) bool {
	if len(file) != len(want) {
		return false
	}
	for i := range file {
		if file[i] != want[i] {
			return false
		}
	}
	return true
}

func collectPorts(seq *yaml.Node) []string {
	var out []string
	if seq == nil {
		return out
	}
	for _, n := range seq.Content {
		if s, ok := portCanon(parsePort(n)); ok {
			out = append(out, s)
		}
	}
	return out
}

func collectVols(seq *yaml.Node) []string {
	var out []string
	if seq == nil {
		return out
	}
	for _, n := range seq.Content {
		if s, ok := volCanon(parseVol(n)); ok {
			out = append(out, s)
		}
	}
	return out
}

func uiPorts(list []any) []string {
	var out []string
	for _, p := range list {
		if s, ok := portCanon(p); ok {
			out = append(out, s)
		}
	}
	return out
}

func uiVols(list []any) []string {
	var out []string
	for _, v := range list {
		if s, ok := volCanon(v); ok {
			out = append(out, s)
		}
	}
	return out
}

func uiEnvs(list []any) []envWant {
	var out []envWant
	for _, e := range list {
		if w, ok := envFromUI(e); ok {
			out = append(out, w)
		}
	}
	return out
}

func absentOr(node *yaml.Node, uiVal, def string) (present bool, same bool, val string) {
	val = strings.TrimSpace(uiVal)
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag == "!!null" {
		return false, val == "" || val == def, val
	}
	return true, node.Value == val, val
}

func mergeSplice(base string, ui any) (string, bool, error) {
	doc, root, err := loadDoc(base)
	if err != nil {
		return "", false, err
	}
	_ = doc
	svcs := yMap(root, "services")
	if svcs == nil || svcs.Kind != yaml.MappingNode || len(svcs.Content) < 2 {
		return "", false, fmt.Errorf("No 'services' section found in docker-compose.yml")
	}
	selected := strOf(uiField(ui, "selected_service"))
	if selected == "" || yChild(svcs, selected) == nil {
		selected = svcs.Content[0].Value
	}
	svc := yChild(svcs, selected)
	if svc == nil || svc.Kind != yaml.MappingNode {
		return "", false, fmt.Errorf("Cannot find service %s", selected)
	}
	if svc.Style&yaml.FlowStyle != 0 {
		return "", true, nil
	}
	lines := splitKeep(base)
	var ops []op
	sui, _ := uiField(ui, "service")

	if img := strings.TrimSpace(strOf(uiField(sui, "image"))); img != "" {
		for _, o := range setScalar(lines, svc, "image", img, true) {
			addOp(&ops, o)
		}
	}
	for _, spec := range []struct {
		key, def string
	}{
		{"container_name", ""},
		{"restart", "unless-stopped"},
		{"network_mode", ""},
	} {
		node := yGet(svc, spec.key)
		present, same, val := absentOr(node, strOf(uiField(sui, spec.key)), spec.def)
		if same {
			continue
		}
		if present && val == "" {
			for _, o := range setScalar(lines, svc, spec.key, "", false) {
				addOp(&ops, o)
			}
			continue
		}
		for _, o := range setScalar(lines, svc, spec.key, val, true) {
			addOp(&ops, o)
		}
	}
	if yBool(svc, "privileged") != truthAny(uiField(sui, "privileged")) {
		for _, o := range setScalar(lines, svc, "privileged", "true", truthAny(uiField(sui, "privileged"))) {
			addOp(&ops, o)
		}
	}

	portNode := yGet(svc, "ports")
	var portSeq *yaml.Node
	if portNode != nil && portNode.Kind == yaml.SequenceNode {
		portSeq = portNode
	}
	wantPorts := uiPorts(asList(uiField(sui, "ports")))
	if !seqSame(collectPorts(portSeq), wantPorts) {
		if patched, ok := patchPorts(lines, portSeq, asList(uiField(sui, "ports"))); ok {
			for _, o := range patched {
				addOp(&ops, o)
			}
		} else if seqHasMap(portSeq) {
			// Thêm / bớt mục dạng map: vá chữ sẽ làm mất host_ip, mode… Dump cả file (mergeByDump giữ các khoá thừa).
			return "", true, nil
		} else if patched, ok := patchScalarItems(lines, portSeq, wantPorts); ok {
			for _, o := range patched {
				addOp(&ops, o)
			}
		} else {
			for _, o := range replaceSeq(lines, svc, "ports", wantPorts) {
				addOp(&ops, o)
			}
		}
	}
	volNode := yGet(svc, "volumes")
	var volSeq *yaml.Node
	if volNode != nil && volNode.Kind == yaml.SequenceNode {
		volSeq = volNode
	}
	wantVols := uiVols(asList(uiField(sui, "volumes")))
	if !seqSame(collectVols(volSeq), wantVols) {
		if patched, ok := patchVols(lines, volSeq, asList(uiField(sui, "volumes"))); ok {
			for _, o := range patched {
				addOp(&ops, o)
			}
		} else if seqHasMap(volSeq) {
			return "", true, nil
		} else if patched, ok := patchScalarItems(lines, volSeq, wantVols); ok {
			for _, o := range patched {
				addOp(&ops, o)
			}
		} else {
			for _, o := range replaceSeq(lines, svc, "volumes", wantVols) {
				addOp(&ops, o)
			}
		}
	}
	for _, o := range envOps(lines, svc, yGet(svc, "environment"), uiEnvs(asList(uiField(sui, "environment")))) {
		addOp(&ops, o)
	}
	cops, dumpCasa := casaOps(lines, root, ui)
	if dumpCasa {
		return "", true, nil
	}
	for _, o := range cops {
		addOp(&ops, o)
	}
	if len(ops) == 0 {
		return base, false, nil
	}
	return applyOps(lines, ops), false, nil
}

func envOps(lines []string, svc, envNode *yaml.Node, wants []envWant) []op {
	if envNode != nil && envNode.Kind == yaml.MappingNode && envNode.Style&yaml.FlowStyle == 0 {
		var file []envWant
		for i := 0; i+1 < len(envNode.Content); i += 2 {
			file = append(file, fileEnvMap(envNode.Content[i], envNode.Content[i+1]))
		}
		if envListSame(file, wants) {
			return nil
		}
		if len(file) == len(wants) {
			var ops []op
			okAll := true
			for i, w := range wants {
				if file[i].key != w.key {
					okAll = false
					break
				}
				if file[i].val == w.effective() {
					continue
				}
				_, v := keyPair(envNode, w.key)
				if v == nil || v.Kind != yaml.ScalarNode {
					okAll = false
					break
				}
				tmp := append([]string{}, lines...)
				out, ok := replaceValue(tmp, v, w.effective())
				if !ok {
					okAll = false
					break
				}
				nl := splitKeep(out)
				li := v.Line - 1
				if li < 0 || li >= len(nl) {
					okAll = false
					break
				}
				if nl[li] != lines[li] {
					ops = append(ops, op{li, li + 1, nl[li]})
				}
			}
			if okAll {
				return ops
			}
		}
		return replaceMapEnv(lines, svc, envNode, wants)
	}
	var seq *yaml.Node
	if envNode != nil && envNode.Kind == yaml.SequenceNode {
		seq = envNode
	}
	var file []envWant
	if seq != nil {
		for _, n := range seq.Content {
			file = append(file, fileEnv(n))
		}
	}
	if envListSame(file, wants) {
		return nil
	}
	var rendered []string
	for _, w := range wants {
		rendered = append(rendered, w.render())
	}
	if patched, ok := patchScalarItems(lines, seq, rendered); ok {
		return patched
	}
	return replaceSeq(lines, svc, "environment", rendered)
}

func envListSame(file, wants []envWant) bool {
	if len(file) != len(wants) {
		return false
	}
	for i := range file {
		if !sameEnv(file[i], wants[i]) {
			return false
		}
	}
	return true
}

func replaceMapEnv(lines []string, svc, envNode *yaml.Node, wants []envWant) []op {
	k, _ := keyPair(svc, "environment")
	ind := childIndent(lines, svc)
	child := ind + 2
	if k != nil && k.Line > 0 && k.Line <= len(lines) {
		ind = indentOf(trimNL(lines[k.Line-1]))
		if envNode != nil {
			child = childIndent(lines, envNode)
		}
	}
	if len(wants) == 0 {
		if k == nil || k.Line < 1 {
			return nil
		}
		s, e := blockSpan(lines, k.Line)
		return []op{{s, e, ""}}
	}
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", ind))
	b.WriteString("environment:\n")
	for _, w := range wants {
		b.WriteString(strings.Repeat(" ", child))
		b.WriteString(w.key)
		b.WriteString(": ")
		b.WriteString(scalarText(w.effective()))
		b.WriteString("\n")
	}
	if k != nil && k.Line > 0 {
		s, e := blockSpan(lines, k.Line)
		return []op{{s, e, b.String()}}
	}
	at := insertAt(lines, svc)
	return []op{{at, at, b.String()}}
}

func patchPorts(lines []string, seq *yaml.Node, list []any) ([]op, bool) {
	if seq == nil || seq.Kind != yaml.SequenceNode || seq.Style&yaml.FlowStyle != 0 {
		return nil, false
	}
	var want []any
	for _, p := range list {
		if _, ok := portCanon(p); ok {
			want = append(want, p)
		}
	}
	if len(seq.Content) != len(want) {
		return nil, false
	}
	var ops []op
	for i, n := range seq.Content {
		p := want[i]
		canon, _ := portCanon(p)
		c := strings.TrimSpace(strOf(uiField(p, "container")))
		h := strings.TrimSpace(strOf(uiField(p, "host")))
		proto := strings.ToLower(strings.TrimSpace(strOf(uiField(p, "protocol"))))
		if proto == "" {
			proto = "tcp"
		}
		switch n.Kind {
		case yaml.ScalarNode:
			if n.Value == canon || oneCanon(portCanon(parsePort(n))) == canon {
				continue
			}
			one, ok := replaceScalarLine(lines, n, canon)
			if !ok {
				return nil, false
			}
			ops = append(ops, one...)
		case yaml.MappingNode:
			ops = append(ops, setScalar(lines, n, "target", c, true)...)
			if h == "" {
				if yGet(n, "published") != nil {
					ops = append(ops, setScalar(lines, n, "published", "", false)...)
				}
			} else {
				ops = append(ops, setScalar(lines, n, "published", h, true)...)
			}
			cur := yStr(n, "protocol")
			if !(cur == "" && proto == "tcp") && !strings.EqualFold(cur, proto) {
				ops = append(ops, setScalar(lines, n, "protocol", proto, true)...)
			}
		default:
			return nil, false
		}
	}
	return ops, true
}

func patchVols(lines []string, seq *yaml.Node, list []any) ([]op, bool) {
	if seq == nil || seq.Kind != yaml.SequenceNode || seq.Style&yaml.FlowStyle != 0 {
		return nil, false
	}
	var want []any
	for _, v := range list {
		if _, ok := volCanon(v); ok {
			want = append(want, v)
		}
	}
	if len(seq.Content) != len(want) {
		return nil, false
	}
	var ops []op
	for i, n := range seq.Content {
		v := want[i]
		canon, _ := volCanon(v)
		switch n.Kind {
		case yaml.ScalarNode:
			if oneCanon(volCanon(parseVol(n))) == canon {
				continue
			}
			one, ok := replaceScalarLine(lines, n, canon)
			if !ok {
				return nil, false
			}
			ops = append(ops, one...)
		case yaml.MappingNode:
			if strings.TrimSpace(strOf(uiField(v, "flags"))) != "" {
				return nil, false
			}
			src := strings.TrimSpace(strOf(uiField(v, "source")))
			dst := strings.TrimSpace(strOf(uiField(v, "target")))
			ops = append(ops, setScalar(lines, n, "source", src, src != "")...)
			ops = append(ops, setScalar(lines, n, "target", dst, true)...)
			ro := truthAny(uiField(v, "read_only"))
			if yBool(n, "read_only") != ro {
				ops = append(ops, setScalar(lines, n, "read_only", "true", ro)...)
			}
		default:
			return nil, false
		}
	}
	return ops, true
}

func seqHasMap(seq *yaml.Node) bool {
	if seq == nil {
		return false
	}
	for _, n := range seq.Content {
		if n.Kind == yaml.MappingNode {
			return true
		}
	}
	return false
}

func oneCanon(s string, ok bool) string {
	if !ok {
		return ""
	}
	return s
}

func replaceScalarLine(lines []string, n *yaml.Node, rendered string) ([]op, bool) {
	if n.Line < 1 || n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 || n.Anchor != "" {
		return nil, false
	}
	tmp := append([]string{}, lines...)
	out, ok := replaceValue(tmp, n, rendered)
	if !ok {
		return nil, false
	}
	nl := splitKeep(out)
	li := n.Line - 1
	if li < 0 || li >= len(nl) || li >= len(lines) {
		return nil, false
	}
	if nl[li] == lines[li] {
		return nil, true
	}
	return []op{{li, li + 1, nl[li]}}, true
}

func casaOps(lines []string, root *yaml.Node, ui any) ([]op, bool) {
	cui, _ := uiField(ui, "casaos")
	title := strings.TrimSpace(strOf(uiField(cui, "title")))
	icon := strings.TrimSpace(strOf(uiField(cui, "icon")))
	x := yMap(root, "x-casaos")
	if x == nil {
		if title == "" && icon == "" {
			return nil, false
		}
		var b strings.Builder
		b.WriteString("x-casaos:\n")
		if title != "" {
			b.WriteString("  title:\n    en_US: ")
			b.WriteString(scalarText(title))
			b.WriteString("\n")
		}
		if icon != "" {
			b.WriteString("  icon: ")
			b.WriteString(scalarText(icon))
			b.WriteString("\n")
		}
		return []op{{insertAt(lines, root), insertAt(lines, root), b.String()}}, false
	}
	if x.Style&yaml.FlowStyle != 0 {
		if casaDirty(x, cui, title) {
			return nil, true
		}
		return nil, false
	}
	var ops []op
	if t := yGet(x, "title"); t != nil {
		if title != "" && title != localized(t) {
			if t.Kind == yaml.ScalarNode {
				ops = append(ops, setScalar(lines, x, "title", title, true)...)
			} else if t.Kind == yaml.MappingNode {
				ops = append(ops, patchTitle(lines, t, title)...)
			}
		}
	} else if title != "" {
		ind := childIndent(lines, x)
		at := insertAt(lines, x)
		body := strings.Repeat(" ", ind) + "title:\n" + strings.Repeat(" ", ind+2) + "en_US: " + scalarText(title) + "\n"
		ops = append(ops, op{at, at, body})
	}
	for _, spec := range []struct{ key, def string }{
		{"icon", ""},
		{"port_map", ""},
		{"scheme", "http"},
		{"index", "/"},
		{"category", "Utilities"},
	} {
		raw, has := uiField(cui, spec.key)
		if !has {
			continue
		}
		val := strings.TrimSpace(strOf(raw, true))
		if spec.key == "index" && val == "" {
			val = "/"
		}
		node := yGet(x, spec.key)
		present, same, val := absentOr(node, val, spec.def)
		if same {
			continue
		}
		if present && val == "" && (spec.key == "icon" || spec.key == "port_map") {
			ops = append(ops, setScalar(lines, x, spec.key, "", true)...)
			continue
		}
		if val == "" {
			continue
		}
		ops = append(ops, setScalar(lines, x, spec.key, val, true)...)
	}
	return ops, false
}

func casaDirty(x *yaml.Node, cui any, title string) bool {
	if t := yGet(x, "title"); t != nil {
		if title != "" && title != localized(t) {
			return true
		}
	} else if title != "" {
		return true
	}
	for _, spec := range []struct{ key, def string }{
		{"icon", ""}, {"port_map", ""}, {"scheme", "http"}, {"index", "/"}, {"category", "Utilities"},
	} {
		raw, has := uiField(cui, spec.key)
		if !has {
			continue
		}
		val := strings.TrimSpace(strOf(raw, true))
		if spec.key == "index" && val == "" {
			val = "/"
		}
		_, same, _ := absentOr(yGet(x, spec.key), val, spec.def)
		if !same {
			return true
		}
	}
	return false
}

func patchTitle(lines []string, title *yaml.Node, want string) []op {
	var val *yaml.Node
	if _, v := keyPair(title, "en_US"); v != nil {
		_, val = keyPair(title, "en_US")
	} else if _, v := keyPair(title, "en_us"); v != nil {
		_, val = keyPair(title, "en_us")
	} else if len(title.Content) >= 2 {
		val = title.Content[1]
	}
	if val == nil || val.Kind != yaml.ScalarNode || val.Line < 1 {
		return nil
	}
	tmp := append([]string{}, lines...)
	out, ok := replaceValue(tmp, val, want)
	if !ok {
		return nil
	}
	nl := splitKeep(out)
	li := val.Line - 1
	if li < 0 || li >= len(nl) || li >= len(lines) || nl[li] == lines[li] {
		return nil
	}
	return []op{{li, li + 1, nl[li]}}
}

// EditComposeText = phần sửa file của edit_compose (thêm / gỡ volume, đặt env).
// Chỉ vá dòng volume và env. Chú thích, ngoặc, các khoá khác giữ nguyên (FIX-35).
func EditComposeText(text, service, container string, remove, add []string, env [][2]string) (string, []string, error) {
	_, root, err := loadDoc(text)
	if err != nil {
		return "", nil, err
	}
	svc := findComposeService(root, service, container)
	if svc == nil || svc.Kind != yaml.MappingNode {
		return "", nil, fmt.Errorf("Cannot find the AppManager service in docker-compose.yml")
	}
	lines := splitKeep(text)
	var ops []op
	var logs []string
	rm := map[string]bool{}
	for _, s := range remove {
		rm[s] = true
	}
	existing := map[string]bool{}
	if seq := ySeq(svc, "volumes"); seq != nil && seq.Style&yaml.FlowStyle == 0 {
		for _, n := range seq.Content {
			src := volSrc(n)
			existing[src] = true
			if rm[src] && n.Line > 0 {
				s, e := blockSpan(lines, n.Line)
				addOp(&ops, op{s, e, ""})
				delete(existing, src)
				logs = append(logs, "==> Removed volume "+src)
			}
		}
	}
	var addLines []string
	itemInd := childIndent(lines, svc) + 2
	if k, v := keyPair(svc, "volumes"); k != nil && k.Line > 0 && v != nil && v.Kind == yaml.SequenceNode {
		itemInd = itemIndent(lines, v, indentOf(trimNL(lines[k.Line-1])))
	}
	for _, p := range add {
		if existing[p] {
			continue
		}
		existing[p] = true
		item := p + ":" + p
		shown := item
		if strings.ContainsAny(item, " \t#{}[]&*!|>'\"") {
			shown = scalarText(item)
		}
		addLines = append(addLines, strings.Repeat(" ", itemInd)+"- "+shown+"\n")
		logs = append(logs, "==> Added volume "+p+":"+p)
	}
	if len(addLines) > 0 {
		body := strings.Join(addLines, "")
		if k, v := keyPair(svc, "volumes"); k != nil && k.Line > 0 && v != nil && v.Kind == yaml.SequenceNode && v.Style&yaml.FlowStyle == 0 {
			_, e := blockSpan(lines, k.Line)
			addOp(&ops, op{e, e, body})
		} else if _, v := keyPair(svc, "volumes"); v == nil {
			ind := childIndent(lines, svc)
			at := insertAt(lines, svc)
			addOp(&ops, op{at, at, strings.Repeat(" ", ind) + "volumes:\n" + body})
		}
	}
	if len(env) > 0 {
		envLogs, envOp := editEnv(lines, svc, env)
		logs = append(logs, envLogs...)
		for _, o := range envOp {
			addOp(&ops, o)
		}
	}
	if len(ops) == 0 {
		return text, logs, nil
	}
	return applyOps(lines, ops), logs, nil
}

func findComposeService(root *yaml.Node, service, container string) *yaml.Node {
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

func volSrc(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	if n.Kind == yaml.ScalarNode {
		return strings.Split(n.Value, ":")[0]
	}
	if n.Kind == yaml.MappingNode {
		return yStr(n, "source")
	}
	return ""
}

func editEnv(lines []string, svc *yaml.Node, env [][2]string) ([]string, []op) {
	var logs []string
	var ops []op
	node := yGet(svc, "environment")
	var fresh []string
	ind := childIndent(lines, svc)
	for _, kv := range env {
		logs = append(logs, "==> Set environment "+kv[0]+"="+kv[1])
		item := kv[0] + "=" + kv[1]
		if node == nil {
			fresh = append(fresh, strings.Repeat(" ", ind+2)+"- "+item+"\n")
			continue
		}
		if node.Kind == yaml.MappingNode {
			if _, v := keyPair(node, kv[0]); v != nil && v.Kind == yaml.ScalarNode && v.Value == kv[1] {
				continue
			}
			ops = append(ops, setScalar(lines, node, kv[0], kv[1], true)...)
			continue
		}
		if node.Kind != yaml.SequenceNode {
			continue
		}
		var found *yaml.Node
		for _, n := range node.Content {
			if n.Kind == yaml.ScalarNode && strings.SplitN(n.Value, "=", 2)[0] == kv[0] {
				found = n
				break
			}
		}
		if found != nil {
			if found.Value == item {
				continue
			}
			tmp := append([]string{}, lines...)
			if out, ok := replaceValue(tmp, found, item); ok {
				nl := splitKeep(out)
				li := found.Line - 1
				if li >= 0 && li < len(nl) && nl[li] != lines[li] {
					ops = append(ops, op{li, li + 1, nl[li]})
				}
				continue
			}
		}
		itemInd := itemIndent(lines, node, ind)
		e := insertAt(lines, node)
		if k, _ := keyPair(svc, "environment"); k != nil && k.Line > 0 {
			_, e = blockSpan(lines, k.Line)
		}
		ops = append(ops, op{e, e, strings.Repeat(" ", itemInd) + "- " + item + "\n"})
	}
	if len(fresh) > 0 {
		at := insertAt(lines, svc)
		body := strings.Repeat(" ", ind) + "environment:\n" + strings.Join(fresh, "")
		ops = append(ops, op{at, at, body})
	}
	return logs, ops
}
