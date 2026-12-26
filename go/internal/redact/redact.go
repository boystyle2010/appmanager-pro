// Package redact = app/core/redact.py: lọc bí mật khỏi câu lỗi trước khi lưu / trả về.
//
// Lỗi của net/http chứa nguyên URL (Telegram: Token nằm trong đường dẫn), máy chủ nhận cũng có thể lặp lại thứ vừa nhận.
// Hai bản phải cho cùng kết quả — sửa một bên thì sửa cả hai.
package redact

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Mask thay cho mọi bí mật.
const Mask = "***"

var (
	reURL     = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*)://([^\x00-\x20"'<>\\]+)`)
	reFullURL = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.\-]*)://([^\x00-\x20"'<>\\]+)$`)
	reSplit   = regexp.MustCompile(`[,;\s]+`)
	reSegment = regexp.MustCompile(`[/?&=#@: ]`)
)

func isHTTP(scheme string) bool {
	s := strings.ToLower(scheme)
	return s == "http" || s == "https"
}

// hostTail tách phần máy chủ (có thể kèm user:pass@) và phần còn lại.
func hostTail(rest string) (string, string) {
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		return rest[:i], rest[i:]
	}
	return rest, ""
}

// shortURL: http(s) chỉ giữ máy chủ + cổng; kiểu khác (tgram://<token>/…) thì phần sau :// có thể là bí mật.
func shortURL(u string) string {
	m := reFullURL.FindStringSubmatch(u)
	if m == nil {
		return Mask
	}
	if !isHTTP(m[1]) {
		return m[1] + "://" + Mask
	}
	host, tail := hostTail(m[2])
	out := m[1] + "://" + host[strings.LastIndex(host, "@")+1:]
	if tail != "" && tail != "/" {
		out += "/" + Mask
	}
	return out
}

// quote = urllib.parse.quote(s, safe="").
func quote(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_.-~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func parts(values []string) []string {
	set := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		for _, v := range append(reSplit.Split(value, -1), value) {
			if utf8.RuneCountInString(v) >= 3 {
				set[v] = true
			}
			m := reFullURL.FindStringSubmatch(v)
			if m == nil {
				continue
			}
			host, path := hostTail(m[2])
			if utf8.RuneCountInString(path) >= 5 {
				set[path] = true
			}
			secret := m[2]
			if isHTTP(m[1]) { // tên máy chủ http(s) không phải bí mật
				secret = host[:max(strings.LastIndex(host, "@"), 0)] + " " + path
			}
			for _, x := range reSegment.Split(secret, -1) {
				if utf8.RuneCountInString(x) >= 8 {
					set[x] = true
				}
			}
		}
	}
	out := make([]string, 0, 2*len(set))
	for v := range set {
		out = append(out, v)
		if q := quote(v); !set[q] {
			out = append(out, q)
		}
	}
	sort.Slice(out, func(i, j int) bool { // dài trước, để đoạn ngắn không phá đoạn dài
		if a, b := utf8.RuneCountInString(out[i]), utf8.RuneCountInString(out[j]); a != b {
			return a > b
		}
		return out[i] < out[j]
	})
	return out
}

// Text bỏ đường dẫn / tham số của mọi URL và mọi giá trị trong values khỏi text. Gọi TRƯỚC khi cắt ngắn.
func Text(text string, values ...string) string {
	text = reURL.ReplaceAllStringFunc(text, shortURL)
	for _, v := range parts(values) {
		text = strings.ReplaceAll(text, v, Mask)
	}
	return text
}
