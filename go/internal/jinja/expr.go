package jinja

import (
	"fmt"
	"strconv"
	"strings"
)

// ---- Bộ tách từ của biểu thức ----

type etokKind int

const (
	eName etokKind = iota
	eString
	eInt
	eFloat
	eOp
	eEOF
)

type etok struct {
	kind etokKind
	s    string
}

func lexExpr(src string) ([]etok, error) {
	var out []etok
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '\'' || c == '"':
			s, n, err := readString(src[i:])
			if err != nil {
				return nil, err
			}
			out = append(out, etok{eString, s})
			i += n
		case c >= '0' && c <= '9':
			j := i
			isFloat := false
			for j < len(src) && (src[j] >= '0' && src[j] <= '9' || src[j] == '_' || (src[j] == '.' && !isFloat && j+1 < len(src) && src[j+1] >= '0' && src[j+1] <= '9')) {
				if src[j] == '.' {
					isFloat = true
				}
				j++
			}
			k := eInt
			if isFloat {
				k = eFloat
			}
			out = append(out, etok{k, strings.ReplaceAll(src[i:j], "_", "")})
			i = j
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(src) && (src[j] == '_' || src[j] >= 'a' && src[j] <= 'z' || src[j] >= 'A' && src[j] <= 'Z' || src[j] >= '0' && src[j] <= '9') {
				j++
			}
			out = append(out, etok{eName, src[i:j]})
			i = j
		default:
			two := ""
			if i+1 < len(src) {
				two = src[i : i+2]
			}
			switch two {
			case "==", "!=", "<=", ">=", "//", "**":
				out = append(out, etok{eOp, two})
				i += 2
				continue
			}
			if strings.ContainsRune("()[]{}.,:|~+-*/%<>=", rune(c)) {
				out = append(out, etok{eOp, string(c)})
				i++
				continue
			}
			return nil, fmt.Errorf("unexpected character %q in expression %q", c, src)
		}
	}
	out = append(out, etok{eEOF, ""})
	return out, nil
}

// readString đọc chuỗi Python '…' / "…" (đủ các escape thường gặp).
func readString(s string) (string, int, error) {
	q := s[0]
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == q {
			return b.String(), i + 1, nil
		}
		if c == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '\\', '\'', '"':
				b.WriteByte(s[i])
			case '\n':
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(c)
	}
	return "", 0, fmt.Errorf("unterminated string in %q", s)
}

// ---- Cây biểu thức ----

type expr interface {
	eval(sc *scope) (any, error)
}

type (
	litExpr  struct{ v any }
	nameExpr struct{ name string }
	attrExpr struct {
		x    expr
		name string
	}
	itemExpr struct{ x, key expr }
	callExpr struct {
		fn     expr
		args   []expr
		kwargs []kwarg
	}
	filterExpr struct {
		x      expr
		name   string
		args   []expr
		kwargs []kwarg
	}
	condExpr struct {
		then, cond, els expr // els == nil -> Undefined
	}
	binExpr struct {
		op   string
		l, r expr
	}
	notExpr  struct{ x expr }
	negExpr  struct{ x expr }
	listExpr struct{ items []expr }
	dictExpr struct{ keys, vals []expr }
)

type kwarg struct {
	name string
	val  expr
}

// ---- Bộ phân tích (thứ tự ưu tiên như Jinja2) ----

type eparser struct {
	toks []etok
	pos  int
}

func parseExpr(src string) (expr, error) {
	toks, err := lexExpr(src)
	if err != nil {
		return nil, err
	}
	p := &eparser{toks: toks}
	e, err := p.expression()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != eEOF {
		return nil, fmt.Errorf("unexpected %q in expression %q", p.peek().s, src)
	}
	return e, nil
}

func (p *eparser) peek() etok { return p.toks[p.pos] }
func (p *eparser) next() etok {
	t := p.toks[p.pos]
	if t.kind != eEOF {
		p.pos++
	}
	return t
}
func (p *eparser) isOp(s string) bool   { t := p.peek(); return t.kind == eOp && t.s == s }
func (p *eparser) isName(s string) bool { t := p.peek(); return t.kind == eName && t.s == s }
func (p *eparser) expectOp(s string) error {
	if !p.isOp(s) {
		return fmt.Errorf("expected %q, got %q", s, p.peek().s)
	}
	p.next()
	return nil
}

func (p *eparser) expression() (expr, error) {
	e, err := p.orExpr()
	if err != nil {
		return nil, err
	}
	for p.isName("if") {
		p.next()
		cond, err := p.orExpr()
		if err != nil {
			return nil, err
		}
		var els expr
		if p.isName("else") {
			p.next()
			if els, err = p.expression(); err != nil {
				return nil, err
			}
		}
		e = &condExpr{then: e, cond: cond, els: els}
	}
	return e, nil
}

func (p *eparser) orExpr() (expr, error) {
	l, err := p.andExpr()
	for err == nil && p.isName("or") {
		p.next()
		var r expr
		r, err = p.andExpr()
		l = &binExpr{"or", l, r}
	}
	return l, err
}

func (p *eparser) andExpr() (expr, error) {
	l, err := p.notExprP()
	for err == nil && p.isName("and") {
		p.next()
		var r expr
		r, err = p.notExprP()
		l = &binExpr{"and", l, r}
	}
	return l, err
}

func (p *eparser) notExprP() (expr, error) {
	if p.isName("not") {
		p.next()
		x, err := p.notExprP()
		return &notExpr{x}, err
	}
	return p.compare()
}

func (p *eparser) compare() (expr, error) {
	l, err := p.concat()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		op := ""
		switch {
		case t.kind == eOp && (t.s == "==" || t.s == "!=" || t.s == "<" || t.s == ">" || t.s == "<=" || t.s == ">="):
			op = t.s
			p.next()
		case p.isName("in"):
			op = "in"
			p.next()
		case p.isName("not") && p.toks[p.pos+1].kind == eName && p.toks[p.pos+1].s == "in":
			op = "not in"
			p.pos += 2
		default:
			return l, nil
		}
		r, err := p.concat()
		if err != nil {
			return nil, err
		}
		l = &binExpr{op, l, r}
	}
}

func (p *eparser) concat() (expr, error) {
	l, err := p.additive()
	for err == nil && p.isOp("~") {
		p.next()
		var r expr
		r, err = p.additive()
		l = &binExpr{"~", l, r}
	}
	return l, err
}

func (p *eparser) additive() (expr, error) {
	l, err := p.multiplicative()
	for err == nil && (p.isOp("+") || p.isOp("-")) {
		op := p.next().s
		var r expr
		r, err = p.multiplicative()
		l = &binExpr{op, l, r}
	}
	return l, err
}

func (p *eparser) multiplicative() (expr, error) {
	l, err := p.unary()
	for err == nil && (p.isOp("*") || p.isOp("/") || p.isOp("//") || p.isOp("%")) {
		op := p.next().s
		var r expr
		r, err = p.unary()
		l = &binExpr{op, l, r}
	}
	return l, err
}

func (p *eparser) unary() (expr, error) {
	if p.isOp("-") {
		p.next()
		x, err := p.unary()
		return &negExpr{x}, err
	}
	if p.isOp("+") {
		p.next()
		return p.unary()
	}
	return p.postfix()
}

func (p *eparser) postfix() (expr, error) {
	e, err := p.primary()
	if err != nil {
		return nil, err
	}
	for {
		switch {
		case p.isOp("."):
			p.next()
			t := p.next()
			if t.kind != eName && t.kind != eInt {
				return nil, fmt.Errorf("expected attribute name after '.'")
			}
			e = &attrExpr{e, t.s}
		case p.isOp("["):
			p.next()
			k, err := p.expression()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp("]"); err != nil {
				return nil, err
			}
			e = &itemExpr{e, k}
		case p.isOp("("):
			args, kw, err := p.callArgs()
			if err != nil {
				return nil, err
			}
			e = &callExpr{e, args, kw}
		case p.isOp("|"):
			p.next()
			t := p.next()
			if t.kind != eName {
				return nil, fmt.Errorf("expected filter name")
			}
			f := &filterExpr{x: e, name: t.s}
			if p.isOp("(") {
				if f.args, f.kwargs, err = p.callArgs(); err != nil {
					return nil, err
				}
			}
			e = f
		default:
			return e, nil
		}
	}
}

func (p *eparser) callArgs() ([]expr, []kwarg, error) {
	if err := p.expectOp("("); err != nil {
		return nil, nil, err
	}
	var args []expr
	var kws []kwarg
	for !p.isOp(")") {
		if p.peek().kind == eName && p.toks[p.pos+1].kind == eOp && p.toks[p.pos+1].s == "=" {
			name := p.next().s
			p.next()
			v, err := p.expression()
			if err != nil {
				return nil, nil, err
			}
			kws = append(kws, kwarg{name, v})
		} else {
			v, err := p.expression()
			if err != nil {
				return nil, nil, err
			}
			args = append(args, v)
		}
		if p.isOp(",") {
			p.next()
		} else if !p.isOp(")") {
			return nil, nil, fmt.Errorf("expected ',' or ')' in call")
		}
	}
	p.next()
	return args, kws, nil
}

func (p *eparser) primary() (expr, error) {
	t := p.next()
	switch t.kind {
	case eString:
		s := t.s
		for p.peek().kind == eString { // "a" "b" nối liền như Python
			s += p.next().s
		}
		return &litExpr{s}, nil
	case eInt:
		n, err := strconv.ParseInt(t.s, 10, 64)
		return &litExpr{n}, err
	case eFloat:
		f, err := strconv.ParseFloat(t.s, 64)
		return &litExpr{f}, err
	case eName:
		switch t.s {
		case "true", "True":
			return &litExpr{true}, nil
		case "false", "False":
			return &litExpr{false}, nil
		case "none", "None":
			return &litExpr{nil}, nil
		}
		return &nameExpr{t.s}, nil
	case eOp:
		switch t.s {
		case "(":
			e, err := p.expression()
			if err != nil {
				return nil, err
			}
			if p.isOp(",") { // tuple -> danh sách
				items := []expr{e}
				for p.isOp(",") {
					p.next()
					if p.isOp(")") {
						break
					}
					x, err := p.expression()
					if err != nil {
						return nil, err
					}
					items = append(items, x)
				}
				e = &listExpr{items}
			}
			return e, p.expectOp(")")
		case "[":
			var items []expr
			for !p.isOp("]") {
				x, err := p.expression()
				if err != nil {
					return nil, err
				}
				items = append(items, x)
				if p.isOp(",") {
					p.next()
				} else if !p.isOp("]") {
					return nil, fmt.Errorf("expected ',' or ']'")
				}
			}
			p.next()
			return &listExpr{items}, nil
		case "{":
			d := &dictExpr{}
			for !p.isOp("}") {
				k, err := p.expression()
				if err != nil {
					return nil, err
				}
				if err := p.expectOp(":"); err != nil {
					return nil, err
				}
				v, err := p.expression()
				if err != nil {
					return nil, err
				}
				d.keys, d.vals = append(d.keys, k), append(d.vals, v)
				if p.isOp(",") {
					p.next()
				} else if !p.isOp("}") {
					return nil, fmt.Errorf("expected ',' or '}'")
				}
			}
			p.next()
			return d, nil
		}
	}
	return nil, fmt.Errorf("unexpected %q", t.s)
}
