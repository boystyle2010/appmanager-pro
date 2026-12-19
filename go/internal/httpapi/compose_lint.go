package httpapi

import (
	"net/http"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/compose"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// POST /api/compose/lint — kiểm tra khi gõ trong trình soạn compose (không gọi Docker). > 512 K ký tự: không kiểm tra.
func (s *Server) apiComposeLint(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "raw_yaml", kind: kStr, required: true}})
	if !ok {
		return
	}
	text := b.str("raw_yaml")
	problems := []any{}
	if utf8.RuneCountInString(text) <= 512*1024 {
		for _, p := range compose.Lint(text) {
			problems = append(problems, p)
		}
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "problems", Val: problems}})
}
