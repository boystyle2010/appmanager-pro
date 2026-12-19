package httpapi

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
)

// pyIntStr = cách pydantic (chế độ lax) đọc chuỗi thành int: bỏ khoảng trắng 2 đầu, dấu +/-, chữ số có "_" xen giữa,
// có thể kèm ".000". Trả dạng chuẩn ("-5", "1000") và ok.
func pyIntStr(s string) (string, bool) {
	s = strings.TrimFunc(s, pyIsSpace)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	if i := strings.IndexByte(s, '.'); i >= 0 {
		frac := s[i+1:]
		if frac == "" || strings.Trim(frac, "0") != "" {
			return "", false
		}
		s = s[:i]
	}
	if s == "" || s[0] == '_' || s[len(s)-1] == '_' || strings.Contains(s, "__") {
		return "", false
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			b.WriteByte(c)
		case c == '_':
		default:
			return "", false
		}
	}
	d := strings.TrimLeft(b.String(), "0")
	if d == "" {
		return "0", true
	}
	if neg {
		d = "-" + d
	}
	return d, true
}

// queryInt = tham số query kiểu int của FastAPI (thiếu → def; sai → 422 int_parsing).
// Trả số (số quá lớn thì giữ ở MinInt64 / MaxInt64) và dạng chuẩn để trả lại nguyên giá trị người gửi (raw JSON).
func queryInt(w http.ResponseWriter, r *http.Request, name string, def int64) (int64, json.RawMessage, bool) {
	vals, ok := r.URL.Query()[name]
	if !ok {
		return def, json.RawMessage(strconv.FormatInt(def, 10)), true
	}
	v := vals[len(vals)-1]
	d, ok := pyIntStr(v)
	if !ok {
		validationError(w, []any{verr("int_parsing", []any{"query", name}, "Input should be a valid integer, unable to parse string as an integer", v)})
		return 0, nil, false
	}
	n, err := strconv.ParseInt(d, 10, 64)
	if err != nil {
		n = math.MaxInt64
		if strings.HasPrefix(d, "-") {
			n = math.MinInt64
		}
	}
	return n, json.RawMessage(d), true
}
