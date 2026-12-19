package httpapi

import (
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"

	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

// Đọc thân JSON và kiểm tra kiểu như model Pydantic v2 của FastAPI: lỗi → 422 {"detail":[{type, loc, msg, input}]}
// cùng dạng với bản Python (thứ tự lỗi theo thứ tự trường).

type fieldKind int

const (
	kStr fieldKind = iota
	kBool
	kInt     // int của Pydantic (lax): số nguyên, số thực không phần lẻ, chuỗi số, bool
	kDict    // dict[str, Any]
	kODict   // dict[str, Any] giữ thứ tự khoá (jsonx.Ordered)
	kStrList // list[str]
)

type fieldSpec struct {
	name     string
	kind     fieldKind
	required bool
	nullable bool // Optional[...] = None
	def      any
}

// body là kết quả đã kiểm tra: giá trị theo tên trường (đã điền mặc định).
type body map[string]any

func (b body) str(k string) string {
	s, _ := b[k].(string)
	return s
}

func (b body) integer(k string) int64 {
	v, _ := b[k].(int64)
	return v
}

func (b body) boolean(k string) bool {
	v, _ := b[k].(bool)
	return v
}

const maxBody = 32 << 20

func validationError(w http.ResponseWriter, errs []any) {
	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": errs})
}

// verr = một lỗi 422 của pydantic, giữ thứ tự khoá như FastAPI (type, loc, msg, input).
func verr(typ string, loc []any, msg string, input any) jsonx.Ordered {
	return jsonx.Ordered{{Key: "type", Val: typ}, {Key: "loc", Val: loc}, {Key: "msg", Val: msg}, {Key: "input", Val: input}}
}

// readBody đọc và kiểm tra; false = đã trả 422 / 413.
func readBody(w http.ResponseWriter, r *http.Request, spec []fieldSpec) (body, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		errorJSON(w, http.StatusBadRequest, "Cannot read request body")
		return nil, false
	}
	if len(raw) > maxBody {
		errorJSON(w, http.StatusRequestEntityTooLarge, "Request body too large")
		return nil, false
	}
	if len(raw) == 0 {
		validationError(w, []any{verr("missing", []any{"body"}, "Field required", nil)})
		return nil, false
	}
	isJSON := true
	if ct := r.Header.Get("Content-Type"); ct != "" {
		mt, _, err := mime.ParseMediaType(ct)
		isJSON = err == nil && (mt == "application/json" || strings.HasSuffix(mt, "+json"))
	}
	if !isJSON {
		validationError(w, []any{verr("model_attributes_type", []any{"body"},
			"Input should be a valid dictionary or object to extract fields from", string(raw))})
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		pos := int64(0)
		var se *json.SyntaxError
		if errors.As(err, &se) {
			pos = se.Offset
		}
		// vị trí / câu lỗi của bộ đọc JSON có thể khác bản Python (tests/parity/ALLOWED_DIFF.md)
		validationError(w, []any{append(verr("json_invalid", []any{"body", pos}, "JSON decode error", map[string]any{}),
			jsonx.KV{Key: "ctx", Val: map[string]any{"error": jsonErrText(err)}})})
		return nil, false
	}
	obj, ok := v.(map[string]any)
	if !ok {
		validationError(w, []any{verr("model_attributes_type", []any{"body"},
			"Input should be a valid dictionary or object to extract fields from", plain(v))})
		return nil, false
	}
	var ordered jsonx.Ordered
	for _, f := range spec {
		if f.kind == kODict {
			if ov, err := jsonx.Loads(raw); err == nil {
				ordered, _ = ov.(jsonx.Ordered)
			}
			break
		}
	}
	out := body{}
	var errs []any
	for _, f := range spec {
		val, present := obj[f.name]
		loc := []any{"body", f.name}
		if !present {
			if f.required {
				errs = append(errs, verr("missing", loc, "Field required", plain(obj)))
			} else {
				out[f.name] = f.def
			}
			continue
		}
		if val == nil && f.nullable {
			out[f.name] = nil
			continue
		}
		switch f.kind {
		case kStr:
			s, ok := val.(string)
			if !ok {
				errs = append(errs, verr("string_type", loc, "Input should be a valid string", plain(val)))
				continue
			}
			out[f.name] = s
		case kBool:
			b, ok := laxBool(val)
			if !ok {
				t, m := "bool_parsing", "Input should be a valid boolean, unable to interpret input"
				if _, isStr := val.(string); !isStr {
					if _, isNum := val.(json.Number); !isNum {
						t, m = "bool_type", "Input should be a valid boolean"
					}
				}
				errs = append(errs, verr(t, loc, m, plain(val)))
				continue
			}
			out[f.name] = b
		case kDict:
			m, ok := val.(map[string]any)
			if !ok {
				errs = append(errs, verr("dict_type", loc, "Input should be a valid dictionary", plain(val)))
				continue
			}
			out[f.name] = m
		case kODict:
			if _, ok := val.(map[string]any); !ok {
				errs = append(errs, verr("dict_type", loc, "Input should be a valid dictionary", plain(val)))
				continue
			}
			ov, _ := ordered.Get(f.name)
			out[f.name], _ = ov.(jsonx.Ordered)
		case kStrList:
			l, ok := val.([]any)
			if !ok {
				errs = append(errs, verr("list_type", loc, "Input should be a valid list", plain(val)))
				continue
			}
			bad := false
			for i, e := range l {
				if _, isStr := e.(string); !isStr {
					errs = append(errs, verr("string_type", []any{"body", f.name, i}, "Input should be a valid string", plain(e)))
					bad = true
				}
			}
			if !bad {
				out[f.name] = l
			}
		case kInt:
			n, typ, msg := laxInt(val)
			if typ != "" {
				errs = append(errs, verr(typ, loc, msg, plain(val)))
				continue
			}
			out[f.name] = n
		}
	}
	if len(errs) > 0 {
		validationError(w, errs)
		return nil, false
	}
	return out, true
}

func jsonErrText(err error) string {
	if err == nil {
		return "Extra data"
	}
	return err.Error()
}

// laxBool = bool của Pydantic (lax): true/false, 0/1, chuỗi "true/false/yes/no/on/off/1/0/t/f/y/n".
func laxBool(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case json.Number:
		switch x.String() {
		case "0", "0.0":
			return false, true
		case "1", "1.0":
			return true, true
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "1", "on", "t", "true", "y", "yes":
			return true, true
		case "0", "off", "f", "false", "n", "no":
			return false, true
		}
	}
	return false, false
}

// laxInt = int của Pydantic v2 (lax). Số quá lớn được giữ ở ±1e18 (chỉ để so khoảng hợp lệ). typ != "" = lỗi.
func laxInt(v any) (int64, string, string) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, "", ""
		}
		return 0, "", ""
	case json.Number:
		s := x.String()
		if !strings.ContainsAny(s, ".eE") {
			n, err := pyInt(s)
			if err != nil {
				return 0, "int_type", "Input should be a valid integer"
			}
			return n, "", ""
		}
		f, err := x.Float64()
		if err != nil || f >= 9.223372036854775807e18 || f < -9.223372036854775808e18 {
			return 0, "int_parsing_size", "Unable to parse input string as an integer, exceeded maximum size"
		}
		if f != float64(int64(f)) {
			return 0, "int_from_float", "Input should be a valid integer, got a number with a fractional part"
		}
		return int64(f), "", ""
	case string:
		n, err := pyInt(x)
		if err != nil {
			return 0, "int_parsing", "Input should be a valid integer, unable to parse string as an integer"
		}
		return n, "", ""
	}
	return 0, "int_type", "Input should be a valid integer"
}

// plain đổi json.Number về số để in lại trong "input".
func plain(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		f, _ := x.Float64()
		return f
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = plain(e)
		}
		return m
	case []any:
		a := make([]any, len(x))
		for i, e := range x {
			a[i] = plain(e)
		}
		return a
	}
	return v
}
