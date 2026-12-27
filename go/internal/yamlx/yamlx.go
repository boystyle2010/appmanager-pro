// Package yamlx đọc YAML thành cây Node an toàn: alias trỏ vào chính khối chứa nó (`&a {x: *a}`) hoặc alias lồng
// nhau phình ra quá lớn bị từ chối như lỗi cú pháp. Mọi nơi đi trên cây Node đều đệ quy qua alias, và tràn ngăn xếp
// trong Go là lỗi không bắt được: cả AppManager tắt (FIX-47).
package yamlx

import (
	"fmt"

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
		return err
	}
	if err := Check(doc); err != nil {
		*doc = yaml.Node{}
		return err
	}
	return nil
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
