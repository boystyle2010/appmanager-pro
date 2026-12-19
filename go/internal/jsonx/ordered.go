package jsonx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// PyFloat là số thực của Python: viết theo repr (0.0, 1766112000.5) cả khi trả qua encoding/json (JSONResponse).
type PyFloat float64

// MarshalJSON viết như json.dumps của Python.
func (f PyFloat) MarshalJSON() ([]byte, error) { return []byte(PyFloatRepr(float64(f))), nil }

// Loads đọc JSON giữ thứ tự khoá như json.loads của Python: object → Ordered, array → []any, số → json.Number
// (viết lại bằng Dumps / encoding/json ra đúng chữ số cũ), chuỗi, bool, nil.
func Loads(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("jsonx: extra data")
	}
	if _, err := dec.Token(); err == nil {
		return nil, errors.New("jsonx: extra data")
	}
	return v, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := Ordered{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, ok := kt.(string)
				if !ok {
					return nil, fmt.Errorf("jsonx: bad key %v", kt)
				}
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				o = o.Set(k, v) // khoá trùng: giá trị sau thắng, giữ vị trí đầu (như dict Python)
			}
			_, err := dec.Token()
			return o, err
		case '[':
			a := []any{}
			for dec.More() {
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
			_, err := dec.Token()
			return a, err
		}
		return nil, fmt.Errorf("jsonx: unexpected %v", t)
	default:
		return t, nil
	}
}

// Get trả giá trị của khoá k (ok = có khoá).
func (o Ordered) Get(k string) (any, bool) {
	for _, kv := range o {
		if kv.Key == k {
			return kv.Val, true
		}
	}
	return nil, false
}

// Set đặt giá trị (thay tại chỗ nếu đã có, không thì thêm cuối). Trả slice mới.
func (o Ordered) Set(k string, v any) Ordered {
	for i := range o {
		if o[i].Key == k {
			o[i].Val = v
			return o
		}
	}
	return append(o, KV{k, v})
}

// Str = str(o.get(k) or "") cho giá trị chuỗi.
func (o Ordered) Str(k string) string {
	v, _ := o.Get(k)
	s, _ := v.(string)
	return s
}

// Float = float(o.get(k) or 0).
func (o Ordered) Float(k string) float64 {
	v, _ := o.Get(k)
	switch x := v.(type) {
	case json.Number:
		f, _ := x.Float64()
		return f
	case float64:
		return x
	case PyFloat:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	}
	return 0
}
