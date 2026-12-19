// Package pyx: hành vi kiểu Python cho dữ liệu JSON (jsonx.Ordered / []any / json.Number) dùng ở nhiều gói —
// str(), repr(), bool(), str.strip(), urllib.parse.urlparse / quote, base64 dễ dãi như Python.
package pyx

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// IsSpace = str.isspace() (thêm \x1c–\x1f).
func IsSpace(r rune) bool { return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) }

// Strip = str.strip().
func Strip(s string) string { return strings.TrimFunc(s, IsSpace) }

// Cut = s[:n] theo ký tự.
func Cut(s string, n int) string {
	i := 0
	for p := range s {
		if i == n {
			return s[:p]
		}
		i++
	}
	return s
}

// Truthy = bool().
func Truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, err := x.Float64()
		return err != nil || f != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case float64:
		return x != 0
	case []any:
		return len(x) > 0
	case jsonx.Ordered:
		return len(x) > 0
	}
	return true
}

// Str = str(v).
func Str(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case json.Number:
		s := x.String()
		if strings.ContainsAny(s, ".eE") {
			f, err := x.Float64()
			if err != nil {
				return s
			}
			return jsonx.PyFloatRepr(f)
		}
		if i, err := x.Int64(); err == nil {
			return strconv.FormatInt(i, 10)
		}
		return strings.TrimLeft(s, "+")
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return jsonx.PyFloatRepr(x)
	}
	return Repr(v)
}

// Repr = repr(v).
func Repr(v any) string {
	switch x := v.(type) {
	case string:
		return reprStr(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = Repr(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case jsonx.Ordered:
		parts := make([]string, len(x))
		for i, kv := range x {
			parts[i] = reprStr(kv.Key) + ": " + Repr(kv.Val)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case nil, bool, json.Number, int, int64, float64:
		return Str(v)
	}
	return "?"
}

func reprStr(x string) string {
	q := "'"
	if strings.Contains(x, "'") && !strings.Contains(x, `"`) {
		q = `"`
	}
	var b strings.Builder
	b.WriteString(q)
	for _, r := range x {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case string(r) == q:
			b.WriteString(`\` + q)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			b.WriteString(`\x` + hexN(int(r), 2))
		case !unicode.IsPrint(r) && r != ' ':
			switch {
			case r < 0x100:
				b.WriteString(`\x` + hexN(int(r), 2))
			case r < 0x10000:
				b.WriteString(`\u` + hexN(int(r), 4))
			default:
				b.WriteString(`\U` + hexN(int(r), 8))
			}
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(q)
	return b.String()
}

func hexN(n, width int) string {
	const d = "0123456789abcdef"
	b := make([]byte, width)
	for i := width - 1; i >= 0; i-- {
		b[i] = d[n&15]
		n >>= 4
	}
	return string(b)
}

// Quote = urllib.parse.quote(s, safe=safe) (UTF-8; chữ / số / _.-~ luôn giữ). plus = quote_plus (dấu cách → +).
func Quote(s, safe string, plus bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '.', c == '-', c == '~':
			b.WriteByte(c)
		case c == ' ' && plus:
			b.WriteByte('+')
		case c < 0x80 && strings.IndexByte(safe, c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteString("%" + strings.ToUpper(hexN(int(c), 2)))
		}
	}
	return b.String()
}

// URLEncode = urllib.parse.urlencode(pairs) (quote_plus, giữ thứ tự).
func URLEncode(pairs [][2]string) string {
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = Quote(p[0], "", true) + "=" + Quote(p[1], "", true)
	}
	return strings.Join(parts, "&")
}

// URL = kết quả urllib.parse.urlparse (chỉ các phần cần dùng).
type URL struct {
	Scheme, Netloc, Path, Query, Fragment string
	Hostname                              string // chữ thường, bỏ cổng / [ ] của IPv6; "" = None
	Username                              string // p.username ("" = None hoặc rỗng)
	Err                                   string // ValueError của urlsplit ("Invalid IPv6 URL")
}

// URLParse = urllib.parse.urlparse (urlsplit + params gộp vào Path — đủ cho việc kiểm tra địa chỉ).
func URLParse(raw string) URL {
	var u URL
	rest := strings.TrimLeftFunc(raw, func(r rune) bool { return r <= ' ' })
	for _, ch := range "\t\r\n" { // Python bỏ các ký tự này khỏi URL (WHATWG)
		rest = strings.ReplaceAll(rest, string(ch), "")
	}
	if i := strings.IndexByte(rest, ':'); i > 0 && validScheme(rest[:i]) {
		u.Scheme = strings.ToLower(rest[:i])
		rest = rest[i+1:]
	}
	if strings.HasPrefix(rest, "//") {
		rest = rest[2:]
		end := strings.IndexAny(rest, "/?#")
		if end < 0 {
			end = len(rest)
		}
		u.Netloc, rest = rest[:end], rest[end:]
		if strings.Contains(u.Netloc, "[") != strings.Contains(u.Netloc, "]") {
			u.Err = "Invalid IPv6 URL"
		}
	}
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		u.Fragment, rest = rest[i+1:], rest[:i]
	}
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		u.Query, rest = rest[i+1:], rest[:i]
	}
	u.Path = rest
	host := u.Netloc
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		u.Username, _, _ = strings.Cut(host[:i], ":")
		host = host[i+1:]
	}
	if strings.HasPrefix(host, "[") {
		if j := strings.IndexByte(host, ']'); j >= 0 {
			host = host[1:j]
		}
	} else if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	u.Hostname = strings.ToLower(host)
	return u
}

func validScheme(s string) bool {
	for i, c := range s {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.')
		if !ok {
			return false
		}
	}
	return true
}

// B64URLDecode = base64.urlsafe_b64decode(s + "=" * (-len(s) % 4)): bỏ ký tự ngoài bảng chữ (như Python không
// validate), báo lỗi khi số ký tự còn lại không hợp lệ.
func B64URLDecode(s string) ([]byte, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 0x80:
			return nil, base64.CorruptInputError(i) // Python: chuỗi phải toàn ASCII
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteByte(c)
		case c == '-':
			b.WriteByte('+')
		case c == '_':
			b.WriteByte('/')
		case c == '=':
			goto done // Python dừng ở dấu = đầu tiên đủ khối
		}
	}
done:
	t := b.String()
	if len(t)%4 == 1 {
		return nil, base64.CorruptInputError(len(t))
	}
	return base64.RawStdEncoding.DecodeString(t) // không Strict: bit thừa ở ký tự cuối được bỏ qua như Python
}

// B64URL = base64.urlsafe_b64encode(b).rstrip("=").
func B64URL(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

var intLit = regexp.MustCompile(`^[+-]?[0-9]+(_[0-9]+)*$`)

// Int = int(v) cho giá trị JSON: số thực cắt phần lẻ, chuỗi số nguyên (cho phép dấu cách quanh, dấu _ giữa chữ số), bool.
// ok = false khi Python báo ValueError / TypeError / OverflowError.
func Int(v any) (int64, bool) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		t := Strip(x)
		if !intLit.MatchString(t) {
			return 0, false
		}
		n, err := strconv.ParseInt(strings.ReplaceAll(t, "_", ""), 10, 64)
		return n, err == nil
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, true
		}
		f, err := x.Float64()
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) || math.Abs(f) >= 9.2e18 {
			return 0, false
		}
		return int64(math.Trunc(f)), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) || math.Abs(x) >= 9.2e18 {
			return 0, false
		}
		return int64(math.Trunc(x)), true
	}
	return 0, false
}

// B64Decode = base64.b64decode(s) (validate=False): bỏ ký tự ngoài bảng chữ, dừng khi đủ dấu = của khối, thiếu dấu =
// thì lỗi "Incorrect padding" như binascii; chuỗi có ký tự ngoài ASCII → lỗi.
func B64Decode(s string) ([]byte, error) {
	var b strings.Builder
	quad, pads := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 0x80:
			return nil, base64.CorruptInputError(i)
		case c == '=':
			if quad >= 2 {
				pads++
				if quad+pads >= 4 {
					return base64.RawStdEncoding.DecodeString(b.String())
				}
			}
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
			b.WriteByte(c)
			quad = (quad + 1) % 4
			pads = 0
		}
	}
	if quad != 0 {
		return nil, base64.CorruptInputError(len(s))
	}
	return base64.RawStdEncoding.DecodeString(b.String())
}
