// Package logs = app/core/logs.py (0.21): log container theo khoảng thời gian, tìm chữ, lọc mức, tải về .txt.
// File này: xử lý chữ giống hệt Python (giải mã UTF-8 "replace", splitlines, lower, isspace, \b Unicode của re).
package logs

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DecodeReplace = bytes.decode("utf-8", errors="replace"): mỗi "đoạn con hỏng dài nhất" → một U+FFFD
// (Go strings.ToValidUTF8 gộp cả dãy byte hỏng thành một ký tự nên không dùng được).
func DecodeReplace(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	sb.Grow(len(b) + 8)
	for i := 0; i < len(b); {
		c := b[i]
		if c < 0x80 {
			sb.WriteByte(c)
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		if r != utf8.RuneError || size > 1 {
			sb.WriteString(string(b[i : i+size]))
			i += size
			continue
		}
		sb.WriteRune(utf8.RuneError)
		i += invalidLen(b[i:])
	}
	return sb.String()
}

// invalidLen = số byte Python bỏ qua cho một U+FFFD (byte đầu hợp lệ + các byte tiếp theo đúng khoảng, chưa đủ ký tự).
func invalidLen(b []byte) int {
	c := b[0]
	var need int
	lo, hi := byte(0x80), byte(0xBF)
	switch {
	case c >= 0xC2 && c <= 0xDF:
		need = 2
	case c == 0xE0:
		need, lo = 3, 0xA0
	case c >= 0xE1 && c <= 0xEC, c == 0xEE, c == 0xEF:
		need = 3
	case c == 0xED:
		need, hi = 3, 0x9F
	case c == 0xF0:
		need, lo = 4, 0x90
	case c >= 0xF1 && c <= 0xF3:
		need = 4
	case c == 0xF4:
		need, hi = 4, 0x8F
	default:
		return 1
	}
	n := 1
	for n < need && n < len(b) {
		x := b[n]
		if n == 1 {
			if x < lo || x > hi {
				break
			}
		} else if x < 0x80 || x > 0xBF {
			break
		}
		n++
	}
	return n
}

// Splitlines = str.splitlines() (tách cả \r, \v, \f, \x1c–\x1e, \x85, U+2028, U+2029).
func Splitlines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch r {
		case '\n', '\r', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			out = append(out, s[start:i])
			i += size
			if r == '\r' && i < len(s) && s[i] == '\n' {
				i++
			}
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// IsSpace = str.isspace() cho một ký tự (Go unicode.IsSpace thiếu \x1c–\x1f).
func IsSpace(r rune) bool { return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) }

// Lower = str.lower(): như strings.ToLower, thêm hai chỗ Python khác — İ → "i̇", Σ cuối từ → ς.
func Lower(s string) string {
	if !strings.ContainsAny(s, "İΣ") {
		return strings.ToLower(s)
	}
	rs := []rune(s)
	var sb strings.Builder
	for i, r := range rs {
		switch r {
		case 'İ':
			sb.WriteString("i\u0307")
		case 'Σ':
			if finalSigma(rs, i) {
				sb.WriteRune('ς')
			} else {
				sb.WriteRune('σ')
			}
		default:
			sb.WriteRune(unicode.ToLower(r))
		}
	}
	return sb.String()
}

func cased(r rune) bool { return unicode.IsUpper(r) || unicode.IsLower(r) || unicode.IsTitle(r) }

func caseIgnorable(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk) || strings.ContainsRune("'.:^`\u00b7\u2018\u2019\u2024\u2027", r)
}

// finalSigma = điều kiện Final_Sigma của Python (handle_capital_sigma).
func finalSigma(rs []rune, i int) bool {
	j := i - 1
	for j >= 0 && caseIgnorable(rs[j]) {
		j--
	}
	if j < 0 || !cased(rs[j]) {
		return false
	}
	k := i + 1
	for k < len(rs) && caseIgnorable(rs[k]) {
		k++
	}
	return k >= len(rs) || !cased(rs[k])
}

// asciiForRe đổi chữ ngoài ASCII sang ký tự ASCII cùng vai trò với re (re.I + \b Unicode) của Python:
// chữ / số Unicode → "_" (là \w, không tạo thành từ khoá), còn lại → " "; riêng K (Kelvin), İ, ı, ſ khớp k / i / s khi re.I.
func asciiForRe(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	var sb strings.Builder
	for _, r := range s {
		switch {
		case r < 0x80:
			sb.WriteRune(r)
		case r == '\u212a':
			sb.WriteByte('k')
		case r == 'İ' || r == 'ı':
			sb.WriteByte('i')
		case r == 'ſ':
			sb.WriteByte('s')
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			sb.WriteByte('_')
		default:
			sb.WriteByte(' ')
		}
	}
	return sb.String()
}

var (
	errRe  = regexp.MustCompile(`(?i)\b(error|err|fatal|fail(?:ed|ure)?|crit(?:ical)?|panic|emerg|alert|exception|traceback|segfault)\b|\[(?:e|err|error|fatal|crit)\]|\blevel=(?:error|fatal|crit)`)
	warnRe = regexp.MustCompile(`(?i)\b(warn(?:ing)?|deprecated)\b|\[(?:w|warn|warning)\]|\blevel=warn`)
	tsRe   = regexp.MustCompile(`^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z?)\s?`)
	// ANSIRe = mã điều khiển terminal (màu "ESC[32m", di chuyển con trỏ, tiêu đề cửa sổ OSC…).
	ANSIRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]`)
)

// StripANSI = strip_ansi().
func StripANSI(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	return ANSIRe.ReplaceAllString(s, "")
}

// LevelOf = level_of(): "error" / "warn" / "".
func LevelOf(text string) string {
	t := asciiForRe(text)
	if errRe.MatchString(t) {
		return "error"
	}
	if warnRe.MatchString(t) {
		return "warn"
	}
	return ""
}

// ParseQuery = parse_query(): từ cần có / từ cần bỏ ("-từ"), đã viết thường; tối đa 200 ký tự.
func ParseQuery(q string) (inc, exc []string) {
	q = strings.TrimFunc(q, IsSpace)
	if rs := []rune(q); len(rs) > 200 {
		q = string(rs[:200])
	}
	for _, w := range strings.FieldsFunc(q, IsSpace) {
		if strings.HasPrefix(w, "-") && len(w) > 1 {
			exc = append(exc, Lower(w[1:]))
		} else {
			inc = append(inc, Lower(w))
		}
	}
	return inc, exc
}
