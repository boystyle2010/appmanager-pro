package compose

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/yamlx"
	"go.yaml.in/yaml/v4"
)

// SetServiceImage = phần sửa của _set_compose_image (app_backup): đặt image của một service.
// Trả (nội dung mới, có đổi không). Không đổi khi: không đọc được YAML / không có services / service không phải map /
// image hiện tại đã đúng hoặc có biến ($).
//
// Khác bản Python (ruamel dump lại CẢ file → có thể đổi thụt lề danh sách / dấu ngoặc): bản Go chỉ thay đúng giá trị
// image trên dòng của nó (giữ kiểu ngoặc cũ) hoặc thêm 1 dòng "image: …" cuối service; chỉ khi giá trị cũ là chuỗi
// nhiều dòng / service dạng { … } mới dựng lại cả file bằng yaml.v4.
func SetServiceImage(text, service, ref string) (string, bool) {
	var doc yaml.Node
	if err := yamlx.Unmarshal([]byte(text), &doc); err != nil || len(doc.Content) == 0 {
		return text, false
	}
	root := res(doc.Content[0])
	services, ok := get(root, "services")
	if !ok || !isMap(services) {
		return text, false
	}
	svc, ok := get(services, service)
	if !ok || !isMap(svc) {
		return text, false
	}
	svc = res(svc)
	var own *yaml.Node // giá trị image của chính service (không tính khoá gộp từ <<)
	for i := 0; i+1 < len(svc.Content); i += 2 {
		k := svc.Content[i]
		if k.Kind == yaml.ScalarNode && k.ShortTag() == "!!str" && k.Value == "image" {
			own = svc.Content[i+1]
		}
	}
	cur := ""
	if v, ok := get(svc, "image"); ok {
		cur = pyStr(v)
	}
	if strings.TrimSpace(cur) == ref || strings.Contains(cur, "$") {
		return text, false
	}
	lines := strings.SplitAfter(text, "\n")
	if own != nil {
		if out, ok := replaceValue(lines, own, ref); ok {
			return out, true
		}
	} else if svc.Style&yaml.FlowStyle == 0 && len(svc.Content) > 0 {
		if out, ok := insertImage(lines, svc, ref); ok {
			return out, true
		}
	}
	return remarshal(&doc, svc, own, ref)
}

// plain = cách viết giá trị ở kiểu thường (yaml.v3 tự thêm ngoặc khi cần); "" nếu phải viết nhiều dòng.
func plain(ref string) string {
	b, err := yaml.Marshal(ref)
	if err != nil {
		return ""
	}
	s := strings.TrimSuffix(string(b), "\n")
	if strings.Contains(s, "\n") {
		return ""
	}
	return s
}

func dquote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// byteCol: cột (gốc 1, tính theo ký tự) → vị trí byte trong dòng.
func byteCol(line string, col int) int {
	i := 0
	for c := 1; c < col && i < len(line); c++ {
		_, n := utf8.DecodeRuneInString(line[i:])
		i += n
	}
	return i
}

// replaceValue thay giá trị một dòng (thường / 'đơn' / "kép" / *alias) ngay tại chỗ.
func replaceValue(lines []string, v *yaml.Node, ref string) (string, bool) {
	if v.Line < 1 || v.Line > len(lines) || v.Anchor != "" { // giá trị có anchor: chỗ khác còn dùng → không sửa tại chỗ
		return "", false
	}
	line := lines[v.Line-1]
	start := byteCol(line, v.Column)
	end := -1
	var repl string
	switch {
	case v.Kind == yaml.AliasNode:
		tok := "*" + v.Value
		if strings.HasPrefix(line[start:], tok) {
			end = start + len(tok)
		}
		repl = plain(ref)
	case v.Kind != yaml.ScalarNode:
		return "", false
	case v.Style&yaml.DoubleQuotedStyle != 0:
		for i := start + 1; i < len(line); i++ {
			if line[i] == '\\' {
				i++
				continue
			}
			if line[i] == '"' {
				end = i + 1
				break
			}
		}
		repl = dquote(ref)
	case v.Style&yaml.SingleQuotedStyle != 0:
		for i := start + 1; i < len(line); i++ {
			if line[i] == '\'' {
				if i+1 < len(line) && line[i+1] == '\'' {
					i++
					continue
				}
				end = i + 1
				break
			}
		}
		repl = "'" + strings.ReplaceAll(ref, "'", "''") + "'"
	case v.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
		return "", false
	default:
		if v.Value != "" && strings.HasPrefix(line[start:], v.Value) {
			end = start + len(v.Value)
		}
		repl = plain(ref)
	}
	if end < 0 || repl == "" {
		return "", false
	}
	lines[v.Line-1] = line[:start] + repl + line[end:]
	return strings.Join(lines, ""), true
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }

// insertImage thêm "image: …" sau dòng nội dung cuối của service (map dạng khối).
func insertImage(lines []string, svc *yaml.Node, ref string) (string, bool) {
	first := svc.Content[0]
	if first.Line < 1 || first.Line > len(lines) {
		return "", false
	}
	indent := byteCol(lines[first.Line-1], first.Column)
	if strings.TrimSpace(lines[first.Line-1][:indent]) != "" {
		return "", false // khoá đầu không đứng đầu dòng (vd "- web: …"): để yaml.v3 dựng lại
	}
	last := first.Line - 1
	for i := first.Line; i < len(lines); i++ {
		t := strings.TrimRight(lines[i], "\r\n")
		s := strings.TrimSpace(t)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if indentOf(t) < indent || strings.HasPrefix(t, "---") || strings.HasPrefix(t, "...") {
			break
		}
		last = i
	}
	val := plain(ref)
	if val == "" {
		val = dquote(ref)
	}
	if !strings.HasSuffix(lines[last], "\n") {
		lines[last] += "\n"
	}
	add := strings.Repeat(" ", indent) + "image: " + val + "\n"
	out := append(append(append([]string{}, lines[:last+1]...), add), lines[last+1:]...)
	return strings.Join(out, ""), true
}

// remarshal: đường lùi — sửa cây rồi viết lại cả file bằng yaml.v4 (thụt lề 2, cùng dạng v3).
func remarshal(doc *yaml.Node, svc, own *yaml.Node, ref string) (string, bool) {
	val := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: ref}
	if own != nil { // khoá image của chính service trỏ sang giá trị mới (node cũ có thể có anchor dùng chỗ khác)
		for i := 1; i < len(svc.Content); i += 2 {
			if svc.Content[i] == own {
				svc.Content[i] = val
			}
		}
		if own.Anchor != "" { // chỗ khác còn dùng *anchor: chỗ dùng đầu tiên mang lại giá trị cũ + anchor (như ruamel)
			moveAnchor(doc, own)
		}
	} else {
		svc.Content = append(svc.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "image"}, val)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", false
	}
	enc.Close()
	return buf.String(), true
}

func moveAnchor(n, own *yaml.Node) bool {
	for _, c := range n.Content {
		if c.Kind == yaml.AliasNode && c.Alias == own {
			*c = *own
			return true
		}
		if moveAnchor(c, own) {
			return true
		}
	}
	return false
}
