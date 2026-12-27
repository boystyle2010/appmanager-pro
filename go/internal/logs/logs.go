package logs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// Ranges = RANGES (giây; 0 = tất cả).
var Ranges = map[string]int64{"15m": 900, "1h": 3600, "6h": 6 * 3600, "24h": 86400, "7d": 7 * 86400, "all": 0}

const (
	MaxScan     = 50_000
	MaxLimit    = 5_000
	MaxDownload = 50 * 1024 * 1024
	MaxBytes    = 16 << 20 // log giữ trong RAM mỗi lần xem (phần mới nhất)
	MaxText     = 4 << 20  // chữ trả về trình duyệt mỗi lần xem
	MaxLine     = 1 << 20  // dòng dài hơn (không có xuống dòng) bị ngắt khi tải về
)

// nameRe = NAME_RE; "\n?" vì `$` của Python khớp cả trước một "\n" cuối chuỗi.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}\n?$`)

// Error = LogError (mã HTTP + câu lỗi).
type Error struct {
	Status int
	Detail string
}

func (e *Error) Error() string { return e.Detail }

// Now cho test.
var Now = time.Now

func since(rng string) (int64, error) {
	sec, ok := Ranges[rng]
	if !ok {
		return 0, &Error{400, "Invalid time range"}
	}
	if sec == 0 {
		return 0, nil
	}
	return Now().Unix() - sec, nil
}

// Filter = _Filter: nhớ mức dòng trước để dòng tiếp nối (thụt lề) của khối lỗi đi cùng nó.
type Filter struct {
	inc, exc  []string
	level     string
	prevLevel string
}

// NewFilter kiểm tra mức ("", "warn", "error").
func NewFilter(q, level string) (*Filter, error) {
	if level != "" && level != "warn" && level != "error" {
		return nil, &Error{400, "Invalid level"}
	}
	inc, exc := ParseQuery(q)
	return &Filter{inc: inc, exc: exc, level: level}, nil
}

// Match = _Filter.match (tìm / lọc trên chữ đã bỏ mã màu, bỏ dấu thời gian đầu dòng).
func (f *Filter) Match(line string) bool {
	line = StripANSI(line)
	text := line
	if m := tsRe.FindStringIndex(line); m != nil {
		text = line[m[1]:]
	}
	lv := LevelOf(text)
	if lv == "" && (strings.HasPrefix(text, " ") || strings.HasPrefix(text, "\t")) && f.prevLevel != "" {
		lv = f.prevLevel
	}
	f.prevLevel = lv
	if f.level == "error" && lv != "error" {
		return false
	}
	if f.level == "warn" && lv != "warn" && lv != "error" {
		return false
	}
	if len(f.inc) == 0 && len(f.exc) == 0 {
		return true
	}
	low := Lower(text)
	for _, w := range f.inc {
		if !strings.Contains(low, w) {
			return false
		}
	}
	for _, w := range f.exc {
		if strings.Contains(low, w) {
			return false
		}
	}
	return true
}

// container = _container(): kiểm tên rồi inspect (Config.Tty để đọc log đúng kiểu).
func container(ctx context.Context, dc *docker.Client, name string) (bool, error) {
	if !nameRe.MatchString(name) {
		return false, &Error{400, "Invalid container name"}
	}
	c, err := dc.InspectContainer(ctx, name)
	if errors.Is(err, docker.ErrNotFound) {
		return false, &Error{404, "App not found"}
	}
	if err != nil {
		return false, &Error{502, "Docker error: " + err.Error()}
	}
	tty, _ := docker.M(c, "Config")["Tty"].(bool)
	return tty, nil
}

// Fetch = fetch(): dòng log khớp (mới nhất ở cuối); scanned = số dòng đã xem; capped = còn dòng cũ hơn chưa xem.
func Fetch(ctx context.Context, dc *docker.Client, name, rng, q, level string, limit int64) (jsonx.Ordered, error) {
	sinceTS, err := since(rng)
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = 2000
	}
	limit = max(50, min(limit, MaxLimit))
	flt, err := NewFilter(q, level)
	if err != nil {
		return nil, err
	}
	tty, err := container(ctx, dc, name)
	if err != nil {
		return nil, err
	}
	st, err := dc.Logs(ctx, name, tty, docker.LogOptions{Timestamps: true, Tail: MaxScan, Since: sinceTS})
	if err != nil {
		return nil, &Error{502, "Docker error: " + err.Error()}
	}
	raw, dropped, err := st.All(MaxBytes)
	st.Close()
	if err != nil {
		return nil, &Error{502, "Docker error: " + err.Error()}
	}
	lines := Splitlines(DecodeReplace(raw))
	var matched []string
	for _, ln := range lines {
		if flt.Match(ln) {
			matched = append(matched, ln)
		}
	}
	text := ""
	from := max(0, len(matched)-int(limit))
	size := 0
	for i := len(matched) - 1; i >= from; i-- {
		if size += len(matched[i]) + 1; size > MaxText {
			from = i + 1
			break
		}
	}
	cutLine := false
	if len(matched) > 0 && from == len(matched) { // riêng dòng mới nhất đã quá dài: giữ phần cuối của nó
		from--
		last := matched[from]
		last = last[len(last)-(MaxText-1):]
		for len(last) > 0 && !utf8.RuneStart(last[0]) {
			last = last[1:]
		}
		matched[from], cutLine = last, true
	}
	if len(matched) > 0 {
		text = strings.Join(matched[from:], "\n") + "\n"
	}
	return jsonx.Ordered{
		{Key: "name", Val: name}, {Key: "range", Val: rng}, {Key: "q", Val: q}, {Key: "level", Val: level},
		{Key: "scanned", Val: len(lines)}, {Key: "capped", Val: dropped || len(lines) >= MaxScan},
		{Key: "matched", Val: len(matched)}, {Key: "truncated", Val: from > 0 || cutLine},
		{Key: "text", Val: text},
	}, nil
}

// Download = download(): tên file + hàm ghi luồng (đọc dần từ Docker, không giữ cả log trong RAM; tối đa 50 MB).
// Hàm ghi trả lỗi khi Docker / người nhận ngắt giữa chừng.
func Download(ctx context.Context, dc *docker.Client, name, rng, q, level string) (string, func(w io.Writer, flush func()) error, error) {
	sinceTS, err := since(rng)
	if err != nil {
		return "", nil, err
	}
	flt, err := NewFilter(q, level)
	if err != nil {
		return "", nil, err
	}
	tty, err := container(ctx, dc, name)
	if err != nil {
		return "", nil, err
	}
	st, err := dc.Logs(ctx, name, tty, docker.LogOptions{Timestamps: true, Tail: -1, Since: sinceTS})
	if err != nil {
		return "", nil, &Error{502, "Docker error: " + err.Error()}
	}
	fname := fmt.Sprintf("%s-logs-%s-%s.txt", name, rng, Now().Format("20060102-1504"))
	write := func(w io.Writer, flush func()) error {
		defer st.Close()
		head := "# AppManager Pro — logs of " + name + " · range: " + rng
		if q != "" {
			head += " · search: " + q
		}
		if level != "" {
			head += " · level: " + level
		}
		if _, err := io.WriteString(w, head+"\n"); err != nil {
			return err
		}
		flush()
		sent := 0
		var buf []byte
		for {
			chunk, err := st.Next()
			if len(chunk) > 0 {
				buf = append(buf, chunk...)
				parts := bytes.Split(buf, []byte("\n"))
				buf = append([]byte(nil), parts[len(parts)-1]...)
				if len(buf) > MaxLine { // dòng không có xuống dòng: ngắt ra để không gom mãi trong RAM
					parts[len(parts)-1] = buf
					parts = append(parts, nil)
					buf = nil
				}
				var out []string
				for _, p := range parts[:len(parts)-1] {
					t := DecodeReplace(p)
					if flt.Match(t) {
						out = append(out, StripANSI(t))
					}
				}
				if len(out) > 0 {
					data := strings.Join(out, "\n") + "\n"
					if sent+len(data) > MaxDownload {
						_, err := io.WriteString(w, "\n# ... stopped: the file reached 50 MB. Choose a shorter range or a search.\n")
						return err
					}
					sent += len(data)
					if _, err := io.WriteString(w, data); err != nil {
						return err
					}
					flush()
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
		}
		if tail := DecodeReplace(buf); tail != "" && flt.Match(tail) {
			_, err := io.WriteString(w, StripANSI(tail)+"\n")
			return err
		}
		return nil
	}
	return fname, write, nil
}

// Stream = luồng log trực tiếp cho /ws/logs.
type Stream = docker.LogStream

// Follow = containers.get(id) + logs(stream, follow, tail=150, timestamps) của /ws/logs.
// Câu lỗi (dòng "Stream closed: …") là của client Go, không giống hệt docker-py (ALLOWED_DIFF).
func Follow(ctx context.Context, dc *docker.Client, id string) (*Stream, error) {
	c, err := dc.InspectContainer(ctx, id)
	if err != nil {
		return nil, err
	}
	tty, _ := docker.M(c, "Config")["Tty"].(bool)
	return dc.Logs(ctx, id, tty, docker.LogOptions{Follow: true, Timestamps: true, Tail: 150})
}
