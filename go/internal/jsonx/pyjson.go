// Package jsonx viết JSON giống json.dumps của Python từng byte (cho chỗ cần trùng khớp với bản Python:
// bộ lọc tojson của Jinja, dữ liệu ký / mã hoá…). Kiểu hỗ trợ: nil, bool, chuỗi, số nguyên, float64, []any,
// []string, map[string]any (sắp khoá khi SortKeys) và Ordered (giữ thứ tự chèn như dict Python).
package jsonx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Options tương ứng tham số json.dumps.
type Options struct {
	EnsureASCII bool   // mặc định Python: True
	SortKeys    bool   // sort_keys
	ItemSep     string // ", " (mặc định) hoặc ","
	KeySep      string // ": " (mặc định) hoặc ":"
}

// PyDefault = json.dumps(x) mặc định của Python.
var PyDefault = Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "}

// KV là một cặp khoá / giá trị trong Ordered.
type KV struct {
	Key string
	Val any
}

// Ordered là dict giữ thứ tự chèn.
type Ordered []KV

// Dumps viết v thành JSON theo opt.
func Dumps(v any, opt Options) (string, error) {
	var b strings.Builder
	if err := write(&b, v, opt); err != nil {
		return "", err
	}
	return b.String(), nil
}

func write(b *strings.Builder, v any, opt Options) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		writeString(b, x, opt.EnsureASCII)
	case int:
		b.WriteString(strconv.Itoa(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case json.Number: // số đọc từ JSON: viết lại đúng như cũ
		b.WriteString(x.String())
	case PyFloat:
		return write(b, float64(x), opt)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return fmt.Errorf("float %v not JSON compliant", x)
		}
		b.WriteString(PyFloatRepr(x))
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteString(opt.ItemSep)
			}
			if err := write(b, e, opt); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case []string:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteString(opt.ItemSep)
			}
			writeString(b, e, opt.EnsureASCII)
		}
		b.WriteByte(']')
	case []map[string]any:
		arr := make([]any, len(x))
		for i, m := range x {
			arr[i] = m
		}
		return write(b, arr, opt)
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys) // map Go không có thứ tự: luôn sắp (dùng Ordered khi cần giữ thứ tự)
		o := make(Ordered, len(keys))
		for i, k := range keys {
			o[i] = KV{k, x[k]}
		}
		return write(b, o, opt)
	case Ordered:
		items := x
		if opt.SortKeys {
			items = append(Ordered(nil), x...)
			sort.SliceStable(items, func(i, j int) bool { return pyLess(items[i].Key, items[j].Key) })
		}
		b.WriteByte('{')
		for i, kv := range items {
			if i > 0 {
				b.WriteString(opt.ItemSep)
			}
			writeString(b, kv.Key, opt.EnsureASCII)
			b.WriteString(opt.KeySep)
			if err := write(b, kv.Val, opt); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		return fmt.Errorf("object of type %T is not JSON serializable", v)
	}
	return nil
}

// pyLess so chuỗi theo điểm mã Unicode (như Python), khác thứ tự byte UTF-8 ở vài ký tự ngoài BMP — vẫn giữ cho chắc.
func pyLess(a, b string) bool {
	ra, rb := []rune(a), []rune(b)
	for i := 0; i < len(ra) && i < len(rb); i++ {
		if ra[i] != rb[i] {
			return ra[i] < rb[i]
		}
	}
	return len(ra) < len(rb)
}

const hexdigits = "0123456789abcdef"

func writeU(b *strings.Builder, r rune) {
	b.WriteString(`\u`)
	b.WriteByte(hexdigits[(r>>12)&0xf])
	b.WriteByte(hexdigits[(r>>8)&0xf])
	b.WriteByte(hexdigits[(r>>4)&0xf])
	b.WriteByte(hexdigits[r&0xf])
}

func writeString(b *strings.Builder, s string, ascii bool) {
	b.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			switch {
			case r < 0x20:
				writeU(b, r)
			case ascii && r > 0x7e:
				if r > 0xffff {
					r -= 0x10000
					writeU(b, 0xd800|(r>>10))
					writeU(b, 0xdc00|(r&0x3ff))
				} else {
					writeU(b, r)
				}
			default:
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

// PyFloatRepr = repr(float) của Python (số ngắn nhất đọc lại được, có ".0", mũ dạng 1e+16).
func PyFloatRepr(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e16 {
		return strconv.FormatFloat(f, 'f', 1, 64)
	}
	abs := math.Abs(f)
	if abs >= 1e16 || abs < 1e-4 {
		s := strconv.FormatFloat(f, 'e', -1, 64) // 1e+16, 1.5e-05
		mant, exp, _ := strings.Cut(s, "e")
		sign := exp[0]
		digits := strings.TrimLeft(exp[1:], "0")
		if len(digits) < 2 {
			digits = fmt.Sprintf("%02s", digits)
		}
		return mant + "e" + string(sign) + digits
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// HTMLSafe giống jinja2.utils.htmlsafe_json_dumps: thay < > & ' bằng \u003c \u003e \u0026 \u0027.
func HTMLSafe(s string) string {
	r := strings.NewReplacer("<", `\u003c`, ">", `\u003e`, "&", `\u0026`, "'", `\u0027`)
	return r.Replace(s)
}

// MarshalJSON cho encoding/json: giữ thứ tự khoá (như dict Python), không escape HTML (như JSONResponse của Starlette).
func (o Ordered) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, kv := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		for k, v := range []any{kv.Key, kv.Val} {
			if k == 1 {
				buf.WriteByte(':')
			}
			var one bytes.Buffer
			enc := json.NewEncoder(&one)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(v); err != nil {
				return nil, err
			}
			buf.Write(bytes.TrimRight(one.Bytes(), "\n"))
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}
