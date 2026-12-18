// Package i18n = app/core/i18n.py: danh sách ngôn ngữ (en / vi có sẵn + mỗi file static/i18n/<mã>.json) và
// câu thông báo của ngôn ngữ ngoài EN / VI.
package i18n

import (
	"encoding/json"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var sections = []string{"ui", "login", "notify"}

var codeRe = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)

// Lang là một dòng của languages() (khoá JSON giống bản Python).
type Lang struct {
	Code     string
	Name     string
	English  string
	Locale   string
	Coverage int
	Draft    bool
}

// Map trả dict như bản Python (cho template / API).
func (l Lang) Map() map[string]any {
	return map[string]any{"code": l.Code, "name": l.Name, "english": l.English, "locale": l.Locale,
		"coverage": int64(l.Coverage), "draft": l.Draft}
}

// Store đọc và nhớ các file ngôn ngữ (file không đổi khi đang chạy — như lru_cache của bản Python).
type Store struct {
	dir   string
	mu    sync.Mutex
	packs map[string]map[string]any
	langs []Lang
}

// New tạo Store đọc thư mục static/i18n.
func New(dir string) *Store { return &Store{dir: dir, packs: map[string]map[string]any{}} }

// Pack = nội dung file <mã>.json ({} nếu không có / hỏng — file dịch hỏng không được làm sập AppManager).
func (s *Store) Pack(code string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pack(code)
}

func (s *Store) pack(code string) map[string]any {
	if !codeRe.MatchString(code) {
		return map[string]any{}
	}
	if p, ok := s.packs[code]; ok {
		return p
	}
	p := map[string]any{}
	b, err := os.ReadFile(filepath.Join(s.dir, code+".json"))
	if err == nil {
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			slog.Warn("cannot read translation", "file", code+".json", "err", err)
		} else if m, ok := v.(map[string]any); ok {
			p = m
		}
	}
	s.packs[code] = p
	return p
}

func section(d map[string]any, s string) map[string]any {
	m, _ := d[s].(map[string]any)
	return m
}

// Languages = i18n.languages(): mã, tên gốc, tên tiếng Anh, locale, % đã dịch, bản nháp máy dịch?
func (s *Store) Languages() []Lang {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.langs != nil {
		return s.langs
	}
	src := s.pack("en")
	total := 0
	srcKeys := map[string]map[string]bool{}
	for _, sec := range sections {
		srcKeys[sec] = map[string]bool{}
		for k := range section(src, sec) {
			srcKeys[sec][k] = true
		}
		total += len(section(src, sec))
	}
	if total == 0 {
		total = 1
	}
	out := []Lang{
		{"en", "English", "English", "en-US", 100, false},
		{"vi", "Tiếng Việt", "Vietnamese", "vi-VN", 100, false},
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, "*.json"))
	sort.Strings(files)
	for _, f := range files {
		code := strings.TrimSuffix(filepath.Base(f), ".json")
		if code == "en" || code == "vi" || !codeRe.MatchString(code) {
			continue
		}
		d := s.pack(code)
		meta, _ := d["_meta"].(map[string]any)
		name, _ := meta["name"].(string)
		if name == "" {
			continue
		}
		done := 0
		for _, sec := range sections {
			for k := range section(d, sec) {
				if srcKeys[sec][k] {
					done++
				}
			}
		}
		l := Lang{Code: code, Name: name, English: strOr(meta["english"], code), Locale: strOr(meta["locale"], code)}
		// round() của Python làm tròn kiểu ngân hàng (x.5 về số chẵn)
		l.Coverage = int(math.Min(100, math.RoundToEven(float64(done)*100/float64(total))))
		l.Draft = truthy(meta["machine_draft"])
		out = append(out, l)
	}
	s.langs = out
	return out
}

func strOr(v any, def string) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return def
	}
	return def
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

// Codes = tập mã ngôn ngữ có.
func (s *Store) Codes() map[string]bool {
	out := map[string]bool{}
	for _, l := range s.Languages() {
		out[l.Code] = true
	}
	return out
}

// NotifyText = câu thông báo của ngôn ngữ ngoài EN / VI ("" = chưa dịch → dùng tiếng Anh).
func (s *Store) NotifyText(code, key string) string {
	v, _ := section(s.Pack(code), "notify")[key].(string)
	return v
}

// LanguagesValue = languages() dạng []any cho template (`languages()|tojson`).
func (s *Store) LanguagesValue() []any {
	ls := s.Languages()
	out := make([]any, len(ls))
	for i, l := range ls {
		out[i] = l.Map()
	}
	return out
}
