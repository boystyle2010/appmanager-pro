package notify

import (
	"encoding/json"
	"strings"
	"unicode"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// ---- tiện ích kiểu Python cho dữ liệu JSON (Ordered / []any / json.Number)

// isSpace = str.isspace() của Python (thêm \x1c–\x1f).
func isSpace(r rune) bool { return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) }

// strip = str.strip().
func strip(s string) string { return strings.TrimFunc(s, isSpace) }

// cut = s[:n] theo ký tự.
func cut(s string, n int) string {
	i := 0
	for p := range s {
		if i == n {
			return s[:p]
		}
		i++
	}
	return s
}

// isWord = ký tự khớp \w của re Python với chuỗi str (chữ / số Unicode hoặc _).
func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }

// truthy = bool() của Python.
func truthy(v any) bool {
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
	case jsonx.PyFloat:
		return x != 0
	case []any:
		return len(x) > 0
	case jsonx.Ordered:
		return len(x) > 0
	}
	return true
}

// pyStr = str(v) của Python cho giá trị đọc từ JSON.
func pyStr(v any) string {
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
			return itoa(i) // int("-0") = 0
		}
		return strings.TrimLeft(s, "+")
	case int:
		return itoa(int64(x))
	case int64:
		return itoa(x)
	case float64:
		return jsonx.PyFloatRepr(x)
	case jsonx.PyFloat:
		return jsonx.PyFloatRepr(float64(x))
	}
	return pyRepr(v)
}

// pyRepr = repr() cho list / dict / chuỗi lồng bên trong.
func pyRepr(v any) string {
	switch x := v.(type) {
	case string:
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
				b.WriteString(`\x` + string("0123456789abcdef"[r>>4]) + string("0123456789abcdef"[r&15]))
			case !unicode.IsPrint(r) && r != ' ':
				switch {
				case r < 0x100:
					b.WriteString(`\x` + hex2(int(r), 2))
				case r < 0x10000:
					b.WriteString(`\u` + hex2(int(r), 4))
				default:
					b.WriteString(`\U` + hex2(int(r), 8))
				}
			default:
				b.WriteRune(r)
			}
		}
		b.WriteString(q)
		return b.String()
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = pyRepr(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case jsonx.Ordered:
		parts := make([]string, len(x))
		for i, kv := range x {
			parts[i] = pyRepr(kv.Key) + ": " + pyRepr(kv.Val)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return pyStr(v)
}

func hex2(n, width int) string {
	const d = "0123456789abcdef"
	b := make([]byte, width)
	for i := width - 1; i >= 0; i-- {
		b[i] = d[n&15]
		n >>= 4
	}
	return string(b)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	var b [24]byte
	i := len(b)
	for n != 0 {
		d := n % 10
		if d < 0 {
			d = -d
		}
		i--
		b[i] = byte('0' + d)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// pyFormat = str.format(**kw) cho câu có {tên}: chỗ trống lạ / ngoặc lẻ → lỗi (như KeyError / ValueError của Python).
func pyFormat(s string, kw map[string]string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '{' && i+1 < len(s) && s[i+1] == '{':
			b.WriteByte('{')
			i++
		case c == '}' && i+1 < len(s) && s[i+1] == '}':
			b.WriteByte('}')
			i++
		case c == '{':
			j := strings.IndexByte(s[i:], '}')
			if j < 0 {
				return "", false
			}
			v, ok := kw[s[i+1:i+j]]
			if !ok {
				return "", false
			}
			b.WriteString(v)
			i += j
		case c == '}':
			return "", false
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), true
}

// ---- câu theo ngôn ngữ

// Lang = _lang(): ngôn ngữ tin nhắn.
func (n *Notifier) Lang() string {
	v := n.DB.GetSetting("notify_lang", "en")
	if v == "" {
		v = "en"
	}
	if _, ok := texts[v]; ok || n.codes()[v] {
		return v
	}
	return "en"
}

func (n *Notifier) codes() map[string]bool {
	if n.Langs == nil {
		return map[string]bool{}
	}
	return n.Langs.Codes()
}

// text = _table(lang).get(key, key).
func (n *Notifier) text(lang, key string) string {
	if t, ok := texts[lang]; ok {
		if v, ok := t[key]; ok {
			return v
		}
	} else if n.Langs != nil {
		if v := n.Langs.NotifyText(lang, key); v != "" {
			return v
		}
	}
	if v, ok := texts["en"][key]; ok {
		return v
	}
	return key
}

// Tr = tr(key).
func (n *Notifier) Tr(key string) string { return n.text(n.Lang(), key) }

// Trf = trf(key, **kw): thay lần lượt theo thứ tự kw (giữ nguyên chỗ trống lạ).
func (n *Notifier) Trf(key string, kw ...[2]string) string {
	s := n.Tr(key)
	for _, p := range kw {
		s = strings.ReplaceAll(s, "{"+p[0]+"}", p[1])
	}
	return s
}

// ---- tin kiểu app điện thoại

// plain = _plain(title): bỏ emoji / ký hiệu đầu tiêu đề.
func plain(title string) string {
	i := strings.IndexFunc(title, func(r rune) bool { return isWord(r) || strings.ContainsRune("([\"'", r) })
	if i < 0 {
		title = ""
	} else {
		title = title[i:]
	}
	if t := strip(title); t != "" {
		return t
	}
	return "AppManager Pro"
}

func startsDigitV(v string) bool {
	r := []rune(v)
	return len(r) >= 2 && (r[0] == 'v' || r[0] == 'V') && unicode.IsDigit(r[1])
}

// ver = _ver(v): 'v0.148.8' → '0.148.8'.
func ver(v any) string {
	s := ""
	if truthy(v) {
		s = pyStr(v)
	}
	s = strip(s)
	if startsDigitV(s) {
		return s[1:]
	}
	return s
}

func get(o jsonx.Ordered, k string) any {
	v, _ := o.Get(k)
	return v
}

// orName = str(a.get("title") or a.get("name")).
func orName(a jsonx.Ordered) string {
	if v := get(a, "title"); truthy(v) {
		return pyStr(v)
	}
	return pyStr(get(a, "name"))
}

func listOf(v any) []any {
	l, _ := v.([]any)
	return l
}

// Native = native(event, title, body, data): tiêu đề ngắn là TÊN APP, nội dung MỘT dòng.
func (n *Notifier) Native(event, title, body string, data jsonx.Ordered) (string, string) {
	lang := n.Lang()
	L := func(k string) string { return n.text(lang, k) }
	fmtL := func(k string, kw map[string]string) (string, bool) { return pyFormat(L(k), kw) }
	if t, b, ok := n.nativeKnown(event, body, data, L, fmtL); ok {
		return t, b
	}
	var lines []string
	for _, x := range strings.Split(body, "\n") {
		x = strip(stripBullet(x))
		if x != "" {
			lines = append(lines, x)
		}
	}
	return plain(title), strings.Join(lines, " · ")
}

// stripBullet = re.sub(r"^[•\-]\s+", "", x).
func stripBullet(x string) string {
	r := []rune(x)
	if len(r) < 2 || (r[0] != '•' && r[0] != '-') || !isSpace(r[1]) {
		return x
	}
	i := 1
	for i < len(r) && isSpace(r[i]) {
		i++
	}
	return string(r[i:])
}

// stripLabel = re.sub(r"^[^:]+:\s*", "", x).
func stripLabel(x string) string {
	i := strings.IndexByte(x, ':')
	if i <= 0 {
		return x
	}
	rest := x[i+1:]
	return strings.TrimLeftFunc(rest, isSpace)
}

func hasDigit(s string) bool { return strings.IndexFunc(s, unicode.IsDigit) >= 0 }

func (n *Notifier) nativeKnown(event, body string, data jsonx.Ordered, L func(string) string,
	fmtL func(string, map[string]string) (string, bool)) (string, string, bool) {
	if event == "test" {
		return L("n_test"), L("n_test_body"), true
	}
	if apps := listOf(get(data, "apps")); event == "update_available" && truthy(get(data, "apps")) {
		if apps == nil {
			return "", "", false
		}
		if len(apps) == 1 {
			a, _ := apps[0].(jsonx.Ordered)
			if a == nil {
				return "", "", false
			}
			v := ver(get(a, "to"))
			if truthy(get(a, "from")) {
				v = ver(get(a, "from")) + " → " + ver(get(a, "to"))
			}
			s, ok := fmtL("n_avail", map[string]string{"v": v})
			return orName(a), s, ok
		}
		names := make([]string, len(apps))
		for i, x := range apps {
			a, _ := x.(jsonx.Ordered)
			if a == nil {
				return "", "", false
			}
			names[i] = orName(a)
		}
		listed := strings.Join(names[:min(3, len(names))], ", ")
		head, ok := fmtL("n_update_many", map[string]string{"n": itoa(int64(len(apps)))})
		if !ok {
			return "", "", false
		}
		if len(names) > 3 {
			s, ok := fmtL("n_and_more", map[string]string{"names": listed, "n": itoa(int64(len(names) - 3))})
			return head, s, ok
		}
		return head, listed, true
	}
	if event == "vuln_found" && truthy(get(data, "vulns")) {
		v := listOf(get(data, "vulns"))
		if v == nil {
			return "", "", false
		}
		var head string
		var ok bool
		if len(v) == 1 {
			a, _ := v[0].(jsonx.Ordered)
			t, has := a.Get("title")
			if !has {
				return "", "", false
			}
			head, ok = fmtL("n_vuln_one", map[string]string{"app": pyStr(t)})
		} else {
			head, ok = fmtL("n_vuln_many", map[string]string{"n": itoa(int64(len(v)))})
		}
		if !ok {
			return "", "", false
		}
		var lines []string
		for _, x := range strings.Split(body, "\n") {
			if x == "" {
				continue
			}
			if len(v) == 1 {
				x = stripLabel(x)
			}
			lines = append(lines, x)
		}
		return head, strings.Join(lines[:min(4, len(lines))], " · "), true
	}
	_, hasApp := data.Get("app")
	if (event == "update_success" || event == "self_update" || event == "update_failed") && truthy(get(data, "status")) &&
		hasApp && get(data, "app") != nil {
		app := "AppManager Pro"
		if v := get(data, "title"); truthy(v) {
			app = pyStr(v)
		} else if v := get(data, "app"); truthy(v) {
			app = pyStr(v)
		}
		status := get(data, "status")
		mode := get(data, "mode")
		switch {
		case status == "success":
			if truthy(get(data, "to")) && mode != "config" && mode != "recovery" {
				to := ver(get(data, "to"))
				if !hasDigit(to) {
					s, ok := fmtL("n_updated_ch", map[string]string{"ch": to})
					return app, s, ok
				}
				s, ok := fmtL("n_updated", map[string]string{"v": to})
				return app, s, ok
			}
			return app, strip(strings.SplitN(body, "\n", 2)[0]), true
		case status == "rolled_back" && truthy(get(data, "from")):
			s, ok := fmtL("n_rolled", map[string]string{"v": ver(get(data, "from"))})
			return app, s, ok
		}
		msg := ""
		if v := get(data, "message"); truthy(v) {
			msg = pyStr(v)
		}
		msg = cut(strings.SplitN(strip(msg), "\n", 2)[0], 90)
		if msg != "" {
			return app, L("n_failed") + ": " + msg, true
		}
		return app, L("n_failed"), true
	}
	return "", "", false
}
