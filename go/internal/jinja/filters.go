package jinja

import (
	"fmt"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

type filterFunc func(v any, args []any, kw map[string]any) (any, error)

var filters = map[string]filterFunc{
	"join": func(v any, args []any, _ map[string]any) (any, error) {
		sep := ""
		if len(args) > 0 {
			sep = toStr(args[0])
		}
		items, err := iterate(v)
		if err != nil {
			return nil, err
		}
		// Jinja (autoescape): có phần tử Markup thì escape phần còn lại và trả Markup; không thì nối chuỗi thường
		hasMarkup := false
		for _, it := range items {
			if _, ok := it.(Markup); ok {
				hasMarkup = true
			}
		}
		out := ""
		for i, it := range items {
			if i > 0 {
				if hasMarkup {
					out += Escape(sep)
				} else {
					out += sep
				}
			}
			if m, ok := it.(Markup); ok || !hasMarkup {
				out += toStr(it)
				_ = m
			} else {
				out += Escape(toStr(it))
			}
		}
		if hasMarkup {
			return Markup(out), nil
		}
		return out, nil
	},
	"length": func(v any, _ []any, _ map[string]any) (any, error) {
		n, err := length(v)
		return int64(n), err
	},
	"count": func(v any, _ []any, _ map[string]any) (any, error) {
		n, err := length(v)
		return int64(n), err
	},
	"e":      escapeFilter,
	"escape": escapeFilter,
	"safe": func(v any, _ []any, _ map[string]any) (any, error) {
		if m, ok := v.(Markup); ok {
			return m, nil
		}
		return Markup(toStr(v)), nil
	},
	"default": func(v any, args []any, _ map[string]any) (any, error) {
		def := any("")
		if len(args) > 0 {
			def = args[0]
		}
		boolean := len(args) > 1 && truthy(args[1])
		if _, undef := v.(Undefined); undef || (boolean && !truthy(v)) {
			return def, nil
		}
		return v, nil
	},
	"tojson": func(v any, _ []any, _ map[string]any) (any, error) {
		// Jinja2: htmlsafe_json_dumps(v, dumps=json.dumps, sort_keys=True)
		opt := jsonx.PyDefault
		opt.SortKeys = true
		s, err := jsonx.Dumps(v, opt)
		if err != nil {
			return nil, fmt.Errorf("tojson: %w", err)
		}
		return Markup(jsonx.HTMLSafe(s)), nil
	},
}

func escapeFilter(v any, _ []any, _ map[string]any) (any, error) {
	if m, ok := v.(Markup); ok {
		return m, nil
	}
	return Markup(Escape(toStr(v))), nil
}
