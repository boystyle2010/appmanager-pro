package jinja

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// ---- Nút của template ----

type node interface {
	render(sc *scope, w *strings.Builder) error
}

type textNode struct{ s string }
type outNode struct {
	e    expr
	line int
}
type ifNode struct {
	conds  []expr
	bodies [][]node
	els    []node
}
type forNode struct {
	vars []string
	iter expr
	body []node
	els  []node
}
type setNode struct {
	name string
	e    expr
}
type macroNode struct{ m *Macro }
type includeNode struct{ name string }
type fromImportNode struct {
	name        string
	names       [][2]string // tên trong file, tên dùng ở đây
	withContext bool
}

// Macro là {% macro %} đã nạp.
type Macro struct {
	name     string
	params   []string
	defaults map[string]expr
	body     []node
	env      *Env
	defScope *scope // phạm vi lúc định nghĩa (macro thấy biến của template chứa nó)
}

// Template là một file đã phân tích.
type Template struct {
	name  string
	nodes []node
}

// Env nạp template từ thư mục (như jinja2.FileSystemLoader) và giữ biến toàn cục (build, languages…).
type Env struct {
	dir     string
	Globals map[string]any
	mu      sync.Mutex
	cache   map[string]*Template
}

// NewEnv tạo môi trường đọc template trong dir.
func NewEnv(dir string) *Env {
	return &Env{dir: dir, Globals: map[string]any{}, cache: map[string]*Template{}}
}

// Get nạp (và nhớ) một template theo tên file.
func (e *Env) Get(name string) (*Template, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.cache[name]; ok {
		return t, nil
	}
	clean := filepath.Clean("/" + name)[1:]
	b, err := os.ReadFile(filepath.Join(e.dir, clean))
	if err != nil {
		return nil, err
	}
	t, err := Parse(name, string(b))
	if err != nil {
		return nil, err
	}
	e.cache[name] = t
	return t, nil
}

// Render dựng template với biến ctx (cộng biến toàn cục).
func (e *Env) Render(name string, ctx map[string]any) (string, error) {
	t, err := e.Get(name)
	if err != nil {
		return "", err
	}
	root := &scope{vars: map[string]any{}, env: e}
	for k, v := range e.Globals {
		root.vars[k] = v
	}
	sc := root.child()
	for k, v := range ctx {
		sc.vars[k] = v
	}
	var w strings.Builder
	if err := renderNodes(t.nodes, sc, &w); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return w.String(), nil
}

type scope struct {
	vars   map[string]any
	parent *scope
	env    *Env
}

func (s *scope) child() *scope { return &scope{vars: map[string]any{}, parent: s, env: s.env} }

func (s *scope) lookup(name string) any {
	for c := s; c != nil; c = c.parent {
		if v, ok := c.vars[name]; ok {
			return v
		}
	}
	return Undefined{}
}

func (s *scope) globals() *scope {
	c := s
	for c.parent != nil {
		c = c.parent
	}
	return c
}

// ---- Phân tích câu lệnh ----

var (
	reFor     = regexp.MustCompile(`^for\s+([A-Za-z_][A-Za-z0-9_]*(?:\s*,\s*[A-Za-z_][A-Za-z0-9_]*)*)\s+in\s+(.+)$`)
	reSet     = regexp.MustCompile(`^set\s+([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.+)$`)
	reMacro   = regexp.MustCompile(`^macro\s+([A-Za-z_][A-Za-z0-9_]*)\s*\((.*)\)$`)
	reInclude = regexp.MustCompile(`^include\s+(?:"([^"]+)"|'([^']+)')$`)
	reFrom    = regexp.MustCompile(`^from\s+(?:"([^"]+)"|'([^']+)')\s+import\s+(.+?)(\s+with\s+context|\s+without\s+context)?$`)
)

// Parse phân tích nội dung template.
func Parse(name, src string) (*Template, error) {
	toks, err := lex(name, src)
	if err != nil {
		return nil, err
	}
	p := &tparser{name: name, toks: toks}
	nodes, end, err := p.parseUntil()
	if err != nil {
		return nil, err
	}
	if end != "" {
		return nil, fmt.Errorf("%s: unexpected {%% %s %%}", name, end)
	}
	return &Template{name: name, nodes: nodes}, nil
}

type tparser struct {
	name string
	toks []token
	pos  int
}

func (p *tparser) errf(line int, f string, a ...any) error {
	return fmt.Errorf("%s:%d: %s", p.name, line, fmt.Sprintf(f, a...))
}

// parseUntil đọc tới khi gặp một câu lệnh kết thúc khối (endif / else / elif / endfor / endmacro) và trả câu đó.
func (p *tparser) parseUntil() ([]node, string, error) {
	var out []node
	for p.pos < len(p.toks) {
		t := p.toks[p.pos]
		p.pos++
		switch t.kind {
		case tokText:
			out = append(out, &textNode{t.src})
		case tokVar:
			e, err := parseExpr(t.src)
			if err != nil {
				return nil, "", p.errf(t.line, "%v", err)
			}
			out = append(out, &outNode{e, t.line})
		case tokBlock:
			word := t.src
			if i := strings.IndexAny(word, " \t\n("); i >= 0 {
				word = word[:i]
			}
			switch word {
			case "endif", "else", "elif", "endfor", "endmacro":
				return out, t.src, nil
			case "if":
				n, err := p.parseIf(t)
				if err != nil {
					return nil, "", err
				}
				out = append(out, n)
			case "for":
				m := reFor.FindStringSubmatch(t.src)
				if m == nil {
					return nil, "", p.errf(t.line, "bad for: %s", t.src)
				}
				it, err := parseExpr(m[2])
				if err != nil {
					return nil, "", p.errf(t.line, "%v", err)
				}
				n := &forNode{iter: it}
				for _, v := range strings.Split(m[1], ",") {
					n.vars = append(n.vars, strings.TrimSpace(v))
				}
				body, end, err := p.parseUntil()
				if err != nil {
					return nil, "", err
				}
				n.body = body
				if end == "else" {
					if n.els, end, err = p.parseUntil(); err != nil {
						return nil, "", err
					}
				}
				if end != "endfor" {
					return nil, "", p.errf(t.line, "for without endfor")
				}
				out = append(out, n)
			case "set":
				m := reSet.FindStringSubmatch(t.src)
				if m == nil {
					return nil, "", p.errf(t.line, "unsupported set: %s", t.src)
				}
				e, err := parseExpr(m[2])
				if err != nil {
					return nil, "", p.errf(t.line, "%v", err)
				}
				out = append(out, &setNode{m[1], e})
			case "macro":
				n, err := p.parseMacro(t)
				if err != nil {
					return nil, "", err
				}
				out = append(out, n)
			case "include":
				m := reInclude.FindStringSubmatch(t.src)
				if m == nil {
					return nil, "", p.errf(t.line, "unsupported include: %s", t.src)
				}
				out = append(out, &includeNode{m[1] + m[2]})
			case "from":
				m := reFrom.FindStringSubmatch(t.src)
				if m == nil {
					return nil, "", p.errf(t.line, "unsupported from-import: %s", t.src)
				}
				n := &fromImportNode{name: m[1] + m[2], withContext: strings.Contains(m[4], "with context")}
				for _, part := range strings.Split(m[3], ",") {
					f := strings.Fields(part)
					switch {
					case len(f) == 1:
						n.names = append(n.names, [2]string{f[0], f[0]})
					case len(f) == 3 && f[1] == "as":
						n.names = append(n.names, [2]string{f[0], f[2]})
					default:
						return nil, "", p.errf(t.line, "bad import list: %s", m[3])
					}
				}
				out = append(out, n)
			default:
				return nil, "", p.errf(t.line, "unsupported tag {%% %s %%}", word)
			}
		}
	}
	return out, "", nil
}

func (p *tparser) parseIf(t token) (node, error) {
	n := &ifNode{}
	cond := strings.TrimSpace(t.src[2:])
	for {
		e, err := parseExpr(cond)
		if err != nil {
			return nil, p.errf(t.line, "%v", err)
		}
		body, end, err := p.parseUntil()
		if err != nil {
			return nil, err
		}
		n.conds = append(n.conds, e)
		n.bodies = append(n.bodies, body)
		switch {
		case end == "endif":
			return n, nil
		case end == "else":
			els, end2, err := p.parseUntil()
			if err != nil {
				return nil, err
			}
			if end2 != "endif" {
				return nil, p.errf(t.line, "if without endif")
			}
			n.els = els
			return n, nil
		case strings.HasPrefix(end, "elif"):
			cond = strings.TrimSpace(end[4:])
		default:
			return nil, p.errf(t.line, "if without endif")
		}
	}
}

func (p *tparser) parseMacro(t token) (node, error) {
	m := reMacro.FindStringSubmatch(t.src)
	if m == nil {
		return nil, p.errf(t.line, "bad macro: %s", t.src)
	}
	mac := &Macro{name: m[1], defaults: map[string]expr{}}
	if strings.TrimSpace(m[2]) != "" {
		// tách tham số theo dấu phẩy ngoài chuỗi
		for _, part := range splitTopLevel(m[2]) {
			part = strings.TrimSpace(part)
			if i := strings.Index(part, "="); i > 0 {
				name := strings.TrimSpace(part[:i])
				e, err := parseExpr(part[i+1:])
				if err != nil {
					return nil, p.errf(t.line, "%v", err)
				}
				mac.params = append(mac.params, name)
				mac.defaults[name] = e
			} else {
				mac.params = append(mac.params, part)
			}
		}
	}
	body, end, err := p.parseUntil()
	if err != nil {
		return nil, err
	}
	if end != "endmacro" {
		return nil, p.errf(t.line, "macro without endmacro")
	}
	mac.body = body
	return &macroNode{mac}, nil
}

func splitTopLevel(s string) []string {
	var out []string
	var quote byte
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// ---- Dựng ----

func renderNodes(nodes []node, sc *scope, w *strings.Builder) error {
	for _, n := range nodes {
		if err := n.render(sc, w); err != nil {
			return err
		}
	}
	return nil
}

func (n *textNode) render(_ *scope, w *strings.Builder) error { w.WriteString(n.s); return nil }

func (n *outNode) render(sc *scope, w *strings.Builder) error {
	v, err := n.e.eval(sc)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.line, err)
	}
	if m, ok := v.(Markup); ok {
		w.WriteString(string(m))
	} else {
		w.WriteString(Escape(toStr(v)))
	}
	return nil
}

func (n *ifNode) render(sc *scope, w *strings.Builder) error {
	for i, c := range n.conds {
		v, err := c.eval(sc)
		if err != nil {
			return err
		}
		if truthy(v) {
			return renderNodes(n.bodies[i], sc, w)
		}
	}
	return renderNodes(n.els, sc, w)
}

func (n *forNode) render(sc *scope, w *strings.Builder) error {
	v, err := n.iter.eval(sc)
	if err != nil {
		return err
	}
	items, err := iterate(v)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return renderNodes(n.els, sc, w)
	}
	for i, it := range items {
		inner := sc.child() // biến của vòng lặp không lọt ra ngoài (như Jinja)
		if len(n.vars) == 1 {
			inner.vars[n.vars[0]] = it
		} else {
			parts, err := iterate(it)
			if err != nil || len(parts) != len(n.vars) {
				return fmt.Errorf("cannot unpack %s into %d variables", toStr(it), len(n.vars))
			}
			for k, name := range n.vars {
				inner.vars[name] = parts[k]
			}
		}
		inner.vars["loop"] = map[string]any{
			"index": int64(i + 1), "index0": int64(i), "first": i == 0, "last": i == len(items)-1,
			"length": int64(len(items)), "revindex": int64(len(items) - i), "revindex0": int64(len(items) - i - 1),
		}
		if err := renderNodes(n.body, inner, w); err != nil {
			return err
		}
	}
	return nil
}

func (n *setNode) render(sc *scope, _ *strings.Builder) error {
	v, err := n.e.eval(sc)
	if err != nil {
		return err
	}
	sc.vars[n.name] = v
	return nil
}

func (n *macroNode) render(sc *scope, _ *strings.Builder) error {
	m := *n.m
	m.env, m.defScope = sc.env, sc
	sc.vars[m.name] = &m
	return nil
}

func (n *includeNode) render(sc *scope, w *strings.Builder) error {
	t, err := sc.env.Get(n.name)
	if err != nil {
		return err
	}
	return renderNodes(t.nodes, sc.child(), w)
}

func (n *fromImportNode) render(sc *scope, _ *strings.Builder) error {
	t, err := sc.env.Get(n.name)
	if err != nil {
		return err
	}
	parent := sc.globals()
	if n.withContext {
		parent = sc
	}
	mod := parent.child()
	var discard strings.Builder
	if err := renderNodes(t.nodes, mod, &discard); err != nil {
		return err
	}
	for _, nm := range n.names {
		v, ok := mod.vars[nm[0]]
		if !ok {
			return fmt.Errorf("%s does not export %s", n.name, nm[0])
		}
		sc.vars[nm[1]] = v
	}
	return nil
}

// call gọi macro: trả Markup (autoescape bật).
func (m *Macro) call(args []any, kwargs map[string]any) (any, error) {
	sc := m.defScope.child()
	if len(args) > len(m.params) {
		return nil, fmt.Errorf("macro %s takes %d arguments", m.name, len(m.params))
	}
	for i, name := range m.params {
		switch {
		case i < len(args):
			sc.vars[name] = args[i]
		default:
			if v, ok := kwargs[name]; ok {
				sc.vars[name] = v
			} else if d, ok := m.defaults[name]; ok {
				v, err := d.eval(sc)
				if err != nil {
					return nil, err
				}
				sc.vars[name] = v
			} else {
				sc.vars[name] = Undefined{}
			}
		}
	}
	var w strings.Builder
	if err := renderNodes(m.body, sc, &w); err != nil {
		return nil, err
	}
	return Markup(w.String()), nil
}
