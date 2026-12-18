// Package jinja dựng các template Jinja2 hiện có của AppManager (app/templates/*.html) bằng Go — dùng CHUNG file với
// bản Python tới khi bỏ hẳn Python (đợt 5), nên kết quả phải giống Jinja2 từng byte (test so với Jinja2 thật).
//
// Chỉ hỗ trợ phần cú pháp các template đang dùng: {{ biểu thức }}, {% if/elif/else %}, {% for %}, {% set %},
// {% macro %}, {% include %}, {% from … import … [with context] %}, {# chú thích #}, dấu "-" bỏ khoảng trắng,
// bộ lọc join / length / tojson / e / safe / default. Tự động escape HTML như Jinja2Templates của Starlette (autoescape=True).
// Cú pháp chưa hỗ trợ → lỗi lúc nạp template (không lặng lẽ sai).
package jinja

import (
	"fmt"
	"strings"
	"unicode"
)

type tokKind int

const (
	tokText tokKind = iota
	tokVar
	tokBlock
)

type token struct {
	kind tokKind
	src  string // nội dung (đã bỏ dấu ngoặc và "-")
	line int
}

// lex cắt template thành chữ / {{ }} / {% %} và áp dụng "-" (bỏ khoảng trắng hai bên) giống Jinja2
// (trim_blocks=False, lstrip_blocks=False, keep_trailing_newline=False).
func lex(name, src string) ([]token, error) {
	// keep_trailing_newline=False: Jinja bỏ đúng 1 dấu xuống dòng cuối file
	if strings.HasSuffix(src, "\r\n") {
		src = src[:len(src)-2]
	} else if strings.HasSuffix(src, "\n") {
		src = src[:len(src)-1]
	}
	var toks []token
	line := 1
	pos := 0
	stripNext := false
	for pos < len(src) {
		i := indexOpen(src, pos)
		if i < 0 {
			text := src[pos:]
			if stripNext {
				text = strings.TrimLeftFunc(text, unicode.IsSpace)
			}
			toks = append(toks, token{tokText, text, line})
			break
		}
		text := src[pos:i]
		open := src[i : i+2]
		close := map[string]string{"{{": "}}", "{%": "%}", "{#": "#}"}[open]
		j := i + 2
		stripBefore := j < len(src) && src[j] == '-'
		if stripBefore {
			j++
		}
		end := findClose(src, j, close, open == "{#")
		if end < 0 {
			return nil, fmt.Errorf("%s:%d: unclosed %s", name, line+strings.Count(text, "\n"), open)
		}
		inner := src[j:end]
		stripAfter := false
		if strings.HasSuffix(inner, "-") && open != "{#" {
			stripAfter = true
			inner = inner[:len(inner)-1]
		} else if open == "{#" && strings.HasSuffix(inner, "-") {
			stripAfter = true
		}
		if stripNext {
			text = strings.TrimLeftFunc(text, unicode.IsSpace)
		}
		if stripBefore {
			text = strings.TrimRightFunc(text, unicode.IsSpace)
		}
		if text != "" {
			toks = append(toks, token{tokText, text, line})
		}
		line += strings.Count(src[pos:i], "\n")
		switch open {
		case "{{":
			toks = append(toks, token{tokVar, strings.TrimSpace(inner), line})
		case "{%":
			toks = append(toks, token{tokBlock, strings.TrimSpace(inner), line})
		}
		line += strings.Count(src[i:end+2], "\n")
		pos = end + 2
		stripNext = stripAfter
	}
	return toks, nil
}

func indexOpen(s string, from int) int {
	for i := from; i+1 < len(s); i++ {
		if s[i] == '{' && (s[i+1] == '{' || s[i+1] == '%' || s[i+1] == '#') {
			return i
		}
	}
	return -1
}

// findClose tìm dấu đóng, bỏ qua dấu nằm trong chuỗi '…' / "…" của biểu thức (Jinja cũng vậy).
func findClose(s string, from int, close string, comment bool) int {
	if comment {
		k := strings.Index(s[from:], close)
		if k < 0 {
			return -1
		}
		return from + k
	}
	var quote byte
	for i := from; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if strings.HasPrefix(s[i:], close) {
			return i
		}
		if c == '-' && strings.HasPrefix(s[i+1:], close) {
			return i + 1
		}
	}
	return -1
}
