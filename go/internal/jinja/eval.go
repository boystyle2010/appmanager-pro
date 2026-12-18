package jinja

import (
	"fmt"
	"math"
	"strings"
)

// ---- Tính biểu thức ----

func (e *litExpr) eval(*scope) (any, error)     { return e.v, nil }
func (e *nameExpr) eval(sc *scope) (any, error) { return sc.lookup(e.name), nil }
func (e *attrExpr) eval(sc *scope) (any, error) {
	v, err := e.x.eval(sc)
	if err != nil {
		return nil, err
	}
	return getAttr(v, e.name), nil
}
func (e *itemExpr) eval(sc *scope) (any, error) {
	v, err := e.x.eval(sc)
	if err != nil {
		return nil, err
	}
	k, err := e.key.eval(sc)
	if err != nil {
		return nil, err
	}
	return getItem(v, k), nil
}

func evalArgs(sc *scope, args []expr, kws []kwarg) ([]any, map[string]any, error) {
	out := make([]any, len(args))
	for i, a := range args {
		v, err := a.eval(sc)
		if err != nil {
			return nil, nil, err
		}
		out[i] = v
	}
	kw := map[string]any{}
	for _, k := range kws {
		v, err := k.val.eval(sc)
		if err != nil {
			return nil, nil, err
		}
		kw[k.name] = v
	}
	return out, kw, nil
}

func (e *callExpr) eval(sc *scope) (any, error) {
	fn, err := e.fn.eval(sc)
	if err != nil {
		return nil, err
	}
	args, kw, err := evalArgs(sc, e.args, e.kwargs)
	if err != nil {
		return nil, err
	}
	switch f := fn.(type) {
	case Func:
		return f(args, kw)
	case func(args []any, kwargs map[string]any) (any, error):
		return f(args, kw)
	case *Macro:
		return f.call(args, kw)
	}
	return nil, fmt.Errorf("%s is not callable", toStr(fn))
}

func (e *filterExpr) eval(sc *scope) (any, error) {
	v, err := e.x.eval(sc)
	if err != nil {
		return nil, err
	}
	args, kw, err := evalArgs(sc, e.args, e.kwargs)
	if err != nil {
		return nil, err
	}
	f, ok := filters[e.name]
	if !ok {
		return nil, fmt.Errorf("unknown filter %q", e.name)
	}
	return f(v, args, kw)
}

func (e *condExpr) eval(sc *scope) (any, error) {
	c, err := e.cond.eval(sc)
	if err != nil {
		return nil, err
	}
	if truthy(c) {
		return e.then.eval(sc)
	}
	if e.els == nil {
		return Undefined{}, nil
	}
	return e.els.eval(sc)
}

func (e *notExpr) eval(sc *scope) (any, error) {
	v, err := e.x.eval(sc)
	return !truthy(v), err
}

func (e *negExpr) eval(sc *scope) (any, error) {
	v, err := e.x.eval(sc)
	if err != nil {
		return nil, err
	}
	f, isInt, ok := toNumber(v)
	if !ok {
		return nil, fmt.Errorf("bad operand for unary -")
	}
	if isInt {
		return int64(-f), nil
	}
	return -f, nil
}

func (e *listExpr) eval(sc *scope) (any, error) {
	out := make([]any, len(e.items))
	for i, x := range e.items {
		v, err := x.eval(sc)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func (e *dictExpr) eval(sc *scope) (any, error) {
	out := map[string]any{}
	for i := range e.keys {
		k, err := e.keys[i].eval(sc)
		if err != nil {
			return nil, err
		}
		v, err := e.vals[i].eval(sc)
		if err != nil {
			return nil, err
		}
		out[toStr(k)] = v
	}
	return out, nil
}

func (e *binExpr) eval(sc *scope) (any, error) {
	l, err := e.l.eval(sc)
	if err != nil {
		return nil, err
	}
	switch e.op { // and / or trả nguyên giá trị như Python
	case "and":
		if !truthy(l) {
			return l, nil
		}
		return e.r.eval(sc)
	case "or":
		if truthy(l) {
			return l, nil
		}
		return e.r.eval(sc)
	}
	r, err := e.r.eval(sc)
	if err != nil {
		return nil, err
	}
	switch e.op {
	case "==":
		return equal(l, r), nil
	case "!=":
		return !equal(l, r), nil
	case "in", "not in":
		found := false
		if s, ok := r.(string); ok {
			found = strings.Contains(s, toStr(l))
		} else if m, ok := r.(map[string]any); ok {
			_, found = m[toStr(l)]
		} else {
			items, err := iterate(r)
			if err != nil {
				return nil, err
			}
			for _, it := range items {
				if equal(l, it) {
					found = true
					break
				}
			}
		}
		return found == (e.op == "in"), nil
	case "~":
		s := toStr(l) + toStr(r)
		_, lm := l.(Markup)
		_, rm := r.(Markup)
		if lm || rm { // Markup + chuỗi: chuỗi được escape
			ls, rs := toStr(l), toStr(r)
			if !lm {
				ls = Escape(ls)
			}
			if !rm {
				rs = Escape(rs)
			}
			return Markup(ls + rs), nil
		}
		return s, nil
	case "+":
		if ls, ok := l.(string); ok {
			if rs, ok := r.(string); ok {
				return ls + rs, nil
			}
		}
	}
	lf, li, lok := toNumber(l)
	rf, ri, rok := toNumber(r)
	if !lok || !rok {
		return nil, fmt.Errorf("unsupported operand types for %s", e.op)
	}
	both := li && ri
	switch e.op {
	case "<":
		return lf < rf, nil
	case ">":
		return lf > rf, nil
	case "<=":
		return lf <= rf, nil
	case ">=":
		return lf >= rf, nil
	case "+":
		return num(lf+rf, both), nil
	case "-":
		return num(lf-rf, both), nil
	case "*":
		return num(lf*rf, both), nil
	case "/":
		if rf == 0 {
			return nil, fmt.Errorf("division by zero")
		}
		return lf / rf, nil
	case "//":
		if rf == 0 {
			return nil, fmt.Errorf("division by zero")
		}
		return num(math.Floor(lf/rf), both), nil
	case "%":
		if rf == 0 {
			return nil, fmt.Errorf("modulo by zero")
		}
		return num(lf-rf*math.Floor(lf/rf), both), nil
	}
	return nil, fmt.Errorf("unsupported operator %s", e.op)
}

func num(f float64, isInt bool) any {
	if isInt {
		return int64(f)
	}
	return f
}
