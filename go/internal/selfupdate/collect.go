package selfupdate

import (
	"encoding/json"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// Collector = collect_self_update_result (đổi tên file kết quả cho nguyên tử).
type Collector struct {
	DataDir string
	Now     func() time.Time
	// History ghi một dòng Lịch sử. before = id lớn nhất trước khi ghi.
	History func(container, title, from, to, mode, status, message string) (before int64, err error)
	Attach  func(container string, before int64, log string) error
	// HelperAlive: container phụ còn tồn tại (kể cả đang chạy). Lỗi = không thấy.
	HelperAlive func() bool
	// RemoveFinished = _remove_finished_helper(): chỉ khi đã có file kết quả.
	RemoveFinished func()
	mu             sync.Mutex
}

// Collect = _collect_self_update_result_locked. Lỗi đọc file chỉ nuốt (như logger.exception).
func (c *Collector) Collect() {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer func() { _ = recover() }()
	c.collect()
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Collector) collect() {
	res := ResultPath(c.DataDir)
	if st, err := os.Stat(res); err == nil && !st.IsDir() {
		claimed := res + "." + strconv.Itoa(os.Getpid()) + ".claimed"
		if err := os.Rename(res, claimed); err != nil {
			return
		}
		raw, err := os.ReadFile(claimed)
		if err != nil {
			_ = os.Remove(claimed)
			return
		}
		obj, err := jsonx.Loads(raw)
		if err != nil {
			_ = os.Remove(claimed)
			return
		}
		o, _ := obj.(jsonx.Ordered)
		container := or(o.Str("container"), "appmanager-pro")
		title := or(o.Str("title"), "AppManager Pro")
		mode := or(o.Str("history_mode"), "manual")
		status := or(o.Str("status"), "failed")
		msg := pyx.Cut(o.Str("message"), 300)
		var before int64
		if c.History != nil {
			var herr error
			before, herr = c.History(container, title, o.Str("from_version"), o.Str("to_version"), mode, status, msg)
			if herr != nil {
				// FIX-29: bản Python xoá file kết quả trước khi ghi Lịch sử. Ghi lỗi thì kết quả mất hẳn.
				_ = os.Rename(claimed, res)
				return
			}
		}
		if c.Attach != nil {
			_ = c.Attach(container, before, o.Str("log"))
		}
		_ = os.Remove(claimed)
		if c.RemoveFinished != nil {
			c.RemoveFinished()
		}
		return
	}
	jobPath := JobPath(c.DataDir)
	raw, err := os.ReadFile(jobPath)
	if err != nil {
		return
	}
	var job map[string]any
	if json.Unmarshal(raw, &job) != nil {
		return
	}
	started := num(job["started"])
	if c.now().Unix()-int64(started) < 20*60 {
		return
	}
	if c.HelperAlive != nil && c.HelperAlive() {
		return
	}
	container, _ := job["container"].(string)
	if container == "" {
		container = "appmanager-pro"
	}
	title, _ := job["title"].(string)
	if title == "" {
		title = "AppManager Pro"
	}
	from, _ := job["from_version"].(string)
	to, _ := job["to_version"].(string)
	mode, _ := job["history_mode"].(string)
	if mode == "" {
		mode = "manual"
	}
	if c.History != nil {
		_, _ = c.History(container, title, from, to, mode, "failed", "Self-update helper stopped without reporting a result")
	}
	_ = os.Remove(jobPath)
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func num(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	default:
		return 0
	}
}
