package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

// LogOptions = tham số container.logs() của docker-py (stdout + stderr luôn bật).
type LogOptions struct {
	Follow     bool
	Timestamps bool
	Tail       int   // < 0 = tất cả
	Since      int64 // 0 = không giới hạn
}

// LogStream đọc log của container: không TTY → mỗi lần Next() là 1 khung (frame) như docker-py;
// TTY → một đoạn byte thô (docker-py đọc từng byte; ở đây đọc theo khối và không cắt giữa ký tự UTF-8 — FIX-12).
type LogStream struct {
	body io.ReadCloser
	rd   *bufio.Reader
	tty  bool
	rest []byte // byte cuối chưa đủ 1 ký tự UTF-8
	left uint32 // phần còn lại của khung đang đọc dở
}

// Logs = GET /containers/{id}/logs. tty lấy từ Config.Tty của inspect (docker-py làm vậy để biết có tách khung hay không).
func (c *Client) Logs(ctx context.Context, id string, tty bool, o LogOptions) (*LogStream, error) {
	q := url.Values{}
	q.Set("stdout", "1")
	q.Set("stderr", "1")
	q.Set("timestamps", b01(o.Timestamps))
	q.Set("follow", b01(o.Follow))
	if o.Tail >= 0 {
		q.Set("tail", strconv.Itoa(o.Tail))
	} else {
		q.Set("tail", "all")
	}
	if o.Since > 0 {
		q.Set("since", strconv.FormatInt(o.Since, 10))
	}
	resp, err := c.Do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs", q, nil)
	if err != nil {
		return nil, err
	}
	return &LogStream{body: resp.Body, rd: bufio.NewReaderSize(resp.Body, 32<<10), tty: tty}, nil
}

func b01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// maxPiece: khung lớn hơn được trả thành nhiều đoạn (độ dài khung do luồng dữ liệu khai, tới 4 GB — FIX-50).
const maxPiece = 64 << 10

// Next trả khung / đoạn tiếp theo; io.EOF khi hết.
func (s *LogStream) Next() ([]byte, error) {
	if s.tty {
		buf := make([]byte, 16<<10)
		n, err := s.rd.Read(buf)
		if n > 0 {
			data := append(s.rest, buf[:n]...)
			cut := utf8Complete(data)
			s.rest = append([]byte(nil), data[cut:]...)
			if cut > 0 {
				return data[:cut], nil
			}
			if err == nil {
				return s.Next()
			}
		}
		if err != nil && len(s.rest) > 0 {
			out := s.rest
			s.rest = nil
			return out, nil
		}
		return nil, err
	}
	for {
		if s.left == 0 {
			var hdr [8]byte
			if _, err := io.ReadFull(s.rd, hdr[:]); err != nil {
				if err == io.ErrUnexpectedEOF {
					err = io.EOF
				}
				return nil, err
			}
			if s.left = binary.BigEndian.Uint32(hdr[4:]); s.left == 0 {
				continue
			}
		}
		k := len(s.rest)
		data := make([]byte, k+int(min(s.left, maxPiece)))
		copy(data, s.rest)
		s.rest = nil
		m, err := io.ReadFull(s.rd, data[k:])
		s.left -= uint32(m)
		if k+m == 0 {
			if err == nil || err == io.ErrUnexpectedEOF {
				err = io.EOF
			}
			return nil, err
		}
		data = data[:k+m]
		if s.left > 0 && err == nil { // còn tiếp: không cắt giữa ký tự UTF-8
			cut := utf8Complete(data)
			s.rest = append([]byte(nil), data[cut:]...)
			data = data[:cut]
		}
		return data, nil
	}
}

// All đọc hết (= container.logs(stream=False): nối các khung), chỉ giữ tối đa limit byte MỚI NHẤT (FIX-50). dropped =
// có phần cũ bị bỏ; khi đó kết quả bắt đầu ở đầu một dòng.
func (s *LogStream) All(limit int) (out []byte, dropped bool, err error) {
	for {
		var b []byte
		b, err = s.Next()
		out = append(out, b...)
		if len(out) > 2*limit { // dồn lại từng đợt, không phải mỗi khung một lần
			out = append([]byte(nil), out[len(out)-limit:]...)
			dropped = true
		}
		if err != nil {
			break
		}
	}
	if err == io.EOF {
		err = nil
	}
	if len(out) > limit {
		out, dropped = out[len(out)-limit:], true
	}
	if dropped {
		if i := bytes.IndexByte(out, '\n'); i >= 0 && i < len(out)-1 { // cả đoạn giữ lại là một dòng quá dài: giữ phần cuối
			out = out[i+1:]
		}
	}
	return out, dropped, err
}

// Close đóng kết nối tới Docker (luồng follow thoát ra).
func (s *LogStream) Close() error { return s.body.Close() }

// utf8Complete = độ dài phần đầu không kết thúc giữa một ký tự UTF-8 (tối đa giữ lại 3 byte cuối).
func utf8Complete(b []byte) int {
	n := len(b)
	for i := n - 1; i >= 0 && i >= n-3; i-- {
		c := b[i]
		if c < 0x80 {
			return n
		}
		if c >= 0xC0 { // byte đầu của ký tự
			need := 2
			switch {
			case c >= 0xF0:
				need = 4
			case c >= 0xE0:
				need = 3
			}
			if n-i < need {
				return i
			}
			return n
		}
	}
	return n
}

// Stats = container.stats(stream=False) (daemon chờ ~1 giây để có precpu).
func (c *Client) Stats(ctx context.Context, id string) (Obj, error) {
	var o Obj
	err := c.getJSONNum(ctx, "/containers/"+url.PathEscape(id)+"/stats", url.Values{"stream": {"0"}}, &o)
	return o, err
}

// Info = client.info().
func (c *Client) Info(ctx context.Context) (Obj, error) {
	var o Obj
	err := c.getJSONNum(ctx, "/info", nil, &o)
	return o, err
}

// DiskUsage = client.df() (GET /system/df).
func (c *Client) DiskUsage(ctx context.Context) (Obj, error) {
	var o Obj
	err := c.getJSONNum(ctx, "/system/df", nil, &o)
	return o, err
}

// getJSONNum giữ số nguyên lớn chính xác (json.Number) — số byte / ns CPU có thể vượt 2^53.
func (c *Client) getJSONNum(ctx context.Context, path string, q url.Values, out any) error {
	resp, err := c.Do(ctx, http.MethodGet, path, q, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	return dec.Decode(out)
}

// Num đọc số (json.Number / float64) thành (int64, float64, ok). Số thực → int64 cắt phần lẻ.
func Num(v any) (int64, float64, bool) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i, float64(i), true
		}
		f, err := x.Float64()
		return int64(f), f, err == nil
	case float64:
		return int64(x), x, true
	case int64:
		return x, float64(x), true
	case int:
		return int64(x), float64(x), true
	}
	return 0, 0, false
}

// Int = int(v or 0) của Python (không phải số → 0).
func Int(v any) int64 {
	i, _, _ := Num(v)
	return i
}
