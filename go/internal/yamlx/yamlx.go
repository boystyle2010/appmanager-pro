// Package yamlx đọc YAML thành cây Node an toàn: alias trỏ vào chính khối chứa nó (`&a {x: *a}`) hoặc alias lồng
// nhau phình ra quá lớn bị từ chối như lỗi cú pháp. Mọi nơi đi trên cây Node đều đệ quy qua alias, và tràn ngăn xếp
// trong Go là lỗi không bắt được: cả AppManager tắt (FIX-47).
package yamlx

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v4"
)

// MaxNodes: số node tối đa sau khi bung hết alias. File compose thật chỉ vài nghìn.
const MaxNodes = 200_000

// MaxDepth: số khối lồng nhau tối đa (bản Python cũng dừng ở đây; sâu hơn thì ruamel tràn ngăn xếp).
const MaxDepth = 100

// Error có dòng / cột để trình soạn compose chỉ đúng chỗ.
type Error struct {
	Line, Col int
	Msg       string
}

func (e *Error) Error() string { return fmt.Sprintf("yaml: line %d: %s", e.Line, e.Msg) }

// Unmarshal = yaml.Unmarshal vào Node rồi Check.
func Unmarshal(b []byte, doc *yaml.Node) error {
	if err := yaml.Unmarshal(b, doc); err != nil {
		return TooDeep(string(b), err)
	}
	if err := Check(doc); err != nil {
		*doc = yaml.Node{}
		return err
	}
	return nil
}

// TooDeep: thư viện tự dừng ở 10.000 mức và báo lỗi không có số dòng → đổi thành lỗi "too many nested levels" như Check,
// chỉ vào mức thứ MaxDepth+1. Lỗi khác trả nguyên.
func TooDeep(text string, err error) error {
	if err == nil || !strings.Contains(err.Error(), "exceeded max depth") {
		return err
	}
	line, col, depth, dashes := 1, 0, 0, 0 // dashes: số "- " của dòng này
	quote, blank := rune(0), true          // blank: từ đầu dòng tới giờ chỉ có khoảng trắng và "- "
	rs := []rune(text)
	for i, c := range rs {
		col++
		switch {
		case c == '\n':
			line, col, blank, dashes = line+1, 0, true, 0
			continue
		case quote != 0:
			if c == quote {
				quote = 0
			}
			continue
		case (c == '"' || c == '\'') && (blank || strings.ContainsRune(" [{,:", rs[i-1])):
			quote = c
		case c == '-' && blank && i+1 < len(rs) && rs[i+1] == ' ':
			dashes++
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			depth--
		}
		if depth+dashes > MaxDepth {
			return &Error{line, col, "too many nested levels"}
		}
		blank = blank && (c == ' ' || c == '-')
	}
	return &Error{1, 1, "too many nested levels"}
}

// UnmarshalMap = Unmarshal rồi giải ra map (cho chỗ chỉ cần giá trị): cùng lỗi có số dòng như trình soạn compose.
func UnmarshalMap(b []byte, out *map[string]any) error {
	var doc yaml.Node
	if err := Unmarshal(b, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 {
		return nil
	}
	return doc.Decode(out)
}

// Check trả *Error khi có alias vòng hoặc bung ra quá MaxNodes.
func Check(n *yaml.Node) error {
	c := checker{size: map[*yaml.Node]int{}, open: map[*yaml.Node]bool{}}
	total := c.walk(n, 0)
	if c.err != nil {
		return c.err
	}
	if total > MaxNodes {
		return &Error{n.Line, n.Column, "too many nested aliases"}
	}
	return nil
}

type checker struct {
	size map[*yaml.Node]int
	open map[*yaml.Node]bool
	err  error
}

// walk: số node sau khi bung alias (chặn trên ở MaxNodes+1 để không tràn số).
func (c *checker) walk(n *yaml.Node, depth int) int {
	if n == nil || c.err != nil {
		return 0
	}
	if v, ok := c.size[n]; ok {
		return v
	}
	if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
		if depth++; depth > MaxDepth {
			c.err = &Error{n.Line, n.Column, "too many nested levels"}
			return 0
		}
	}
	c.open[n] = true
	total := 1
	add := func(x *yaml.Node, at *yaml.Node) {
		if x != nil && c.open[x] {
			if c.err == nil {
				c.err = &Error{at.Line, at.Column, "found an alias that contains itself"}
			}
			return
		}
		total = min(total+c.walk(x, depth), MaxNodes+1)
	}
	if n.Kind == yaml.AliasNode {
		add(n.Alias, n)
	}
	for _, x := range n.Content {
		add(x, x)
	}
	delete(c.open, n)
	c.size[n] = total
	return total
}
