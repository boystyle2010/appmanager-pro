// Package netx = app/core/net.py: lớp kết nối chung cho mọi lời gọi ra ngoài (Docker Hub, GitHub, GHCR, registry khác).
//
//   - Bộ nhớ tạm (bảng http_cache, CÙNG khoá / cột với bản Python nên hai bản đọc được của nhau): blob theo digest lưu
//     lâu, danh sách tag / release vừa phải, API GitHub dùng ETag (304 không tính vào giới hạn).
//   - Gặp 429 / hết lượt (GitHub 403 + X-RateLimit-Remaining: 0) → tạm dừng đúng nguồn đó tới giờ được phép
//     (Retry-After / X-RateLimit-Reset), nhớ qua khởi động lại (setting net_blocks), trong lúc đó trả RateLimited ngay.
//   - Đếm lượt gọi / lượt dùng bộ đệm theo nguồn; giới hạn kết nối song song mỗi nguồn.
//   - Tài khoản registry (setting registry_logins) tự gắn vào yêu cầu lấy token registry và API Docker Hub.
package netx

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// SourceLabels = SOURCE_LABELS.
var SourceLabels = map[string]string{"dockerhub": "Docker Hub", "github": "GitHub", "ghcr": "GitHub Container Registry", "quay": "Quay.io"}

var concurrency = map[string]int{"dockerhub": 4, "github": 4}

const (
	defaultBlock = 15 * 60
	maxBody      = 1024 * 1024
)

// RateLimited = net.RateLimited.
type RateLimited struct {
	Source string
	Until  float64
}

func (e *RateLimited) Error() string {
	label := SourceLabels[e.Source]
	if label == "" {
		label = e.Source
	}
	when := time.Unix(int64(e.Until), 0).In(time.Local).Format("15:04")
	return fmt.Sprintf("%s rate limit reached — paused until %s", label, when)
}

// SourceOf = source_of().
func SourceOf(host string) string {
	host = strings.ToLower(host)
	switch host {
	case "hub.docker.com", "registry-1.docker.io", "auth.docker.io", "index.docker.io", "registry.hub.docker.com":
		return "dockerhub"
	case "api.github.com", "github.com", "raw.githubusercontent.com", "codeload.github.com":
		return "github"
	case "ghcr.io":
		return "ghcr"
	case "quay.io":
		return "quay"
	}
	return host
}

type srcState struct {
	requests, cacheHits []float64
	remaining, limit    *int
	reset               float64
	blockedUntil        float64
	lastError           string
	last429             float64
}

func (s *srcState) push(list *[]float64, t float64) {
	*list = append(*list, t)
	if len(*list) > 5000 {
		*list = (*list)[len(*list)-5000:]
	}
}

// Net giữ trạng thái các nguồn (một bản cho cả tiến trình, như module net của Python).
type Net struct {
	DB      *db.DB
	DataDir string
	Now     func() time.Time

	mu         sync.Mutex
	state      map[string]*srcState
	order      []string
	sems       map[string]chan struct{}
	tableReady bool
	hubJWT     struct {
		token, user string
		exp         float64
	}
}

// New tạo Net.
func New(d *db.DB, dataDir string) *Net {
	return &Net{DB: d, DataDir: dataDir, Now: time.Now, state: map[string]*srcState{}, sems: map[string]chan struct{}{}}
}

func (n *Net) now() float64 { return float64(n.Now().UnixNano()) / 1e9 }

// st = _st(): tạo trạng thái lần đầu, đọc mốc tạm dừng đã lưu. Gọi khi đã giữ n.mu.
func (n *Net) st(source string) *srcState {
	if s, ok := n.state[source]; ok {
		return s
	}
	s := &srcState{}
	if v, err := jsonx.Loads([]byte(n.DB.GetSetting("net_blocks", "{}"))); err == nil {
		if o, ok := v.(jsonx.Ordered); ok {
			s.blockedUntil = o.Float(source)
		}
	}
	n.state[source] = s
	n.order = append(n.order, source)
	return s
}

func (n *Net) persistBlocks() {
	now := n.now()
	var o jsonx.Ordered
	for _, k := range n.order {
		if b := n.state[k].blockedUntil; b > now {
			o = append(o, jsonx.KV{Key: k, Val: jsonx.PyFloat(b)})
		}
	}
	s, _ := jsonx.Dumps(o, jsonx.PyDefault)
	if o == nil {
		s = "{}"
	}
	_ = n.DB.SetSetting("net_blocks", s)
}

// BlockedUntil = blocked_until().
func (n *Net) BlockedUntil(source string) float64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.blockedLocked(source)
}

func (n *Net) blockedLocked(source string) float64 {
	if b := n.st(source).blockedUntil; b > n.now() {
		return b
	}
	return 0
}

// Block = block().
func (n *Net) Block(source string, until float64, reason string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.st(source)
	if until > s.blockedUntil {
		s.blockedUntil = until
	}
	s.last429 = n.now()
	s.lastError = pyCut(reason, 200)
	n.persistBlocks()
}

// ClearBlock = clear_block().
func (n *Net) ClearBlock(source string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.st(source).blockedUntil = 0
	n.persistBlocks()
}

// ---- theo dõi các lần bị giới hạn trong một tác vụ (begin_track / end_track của Python)

type trackKey struct{}

// Track ghi lại (nguồn, mốc) mỗi lần bị giới hạn trong một tác vụ.
type Track struct {
	mu   sync.Mutex
	Hits []RateLimited
}

// Mu khoá danh sách Hits.
func (t *Track) Mu() *sync.Mutex { return &t.mu }

// BeginTrack trả context có Track mới.
func BeginTrack(ctx context.Context) (context.Context, *Track) {
	t := &Track{}
	return context.WithValue(ctx, trackKey{}, t), t
}

func noteLimited(ctx context.Context, source string, until float64) {
	if t, ok := ctx.Value(trackKey{}).(*Track); ok {
		t.mu.Lock()
		t.Hits = append(t.Hits, RateLimited{source, until})
		t.mu.Unlock()
	}
}

// ---- đọc header giới hạn

func parseReset(h headerGetter, now float64) (float64, bool) {
	if ra := h.Get("Retry-After"); ra != "" {
		t := strings.TrimSpace(ra)
		if isDigits(t) {
			v, _ := strconv.Atoi(t)
			return now + float64(v), true
		}
		if tm, err := parseHTTPDate(ra); err == nil {
			return float64(tm.Unix()), true
		}
	}
	for _, key := range []string{"X-Ratelimit-Reset", "Ratelimit-Reset"} {
		v := strings.TrimSpace(strings.SplitN(h.Get(key), ";", 2)[0])
		if isDigits(v) {
			x, _ := strconv.ParseFloat(v, 64)
			if x > 1e9 {
				return x, true
			}
			return now + x, true
		}
	}
	return 0, false
}

func numPrefix(v string) *int {
	v = strings.TrimLeft(v, " \t\n\r\f\v")
	i := 0
	for i < len(v) && v[i] >= '0' && v[i] <= '9' {
		i++
	}
	if i == 0 {
		return nil
	}
	x, err := strconv.Atoi(v[:i])
	if err != nil {
		return nil
	}
	return &x
}

func (n *Net) observe(ctx context.Context, source string, r *Response) {
	n.mu.Lock()
	s := n.st(source)
	now := n.now()
	rem := numPrefix(firstNonEmpty(r.Header.Get("X-Ratelimit-Remaining"), r.Header.Get("Ratelimit-Remaining")))
	lim := numPrefix(firstNonEmpty(r.Header.Get("X-Ratelimit-Limit"), r.Header.Get("Ratelimit-Limit")))
	if rem != nil {
		s.remaining, s.limit = rem, lim
		s.reset, _ = parseReset(r.Header, now)
	}
	n.mu.Unlock()
	hint := ""
	if r.Status == 403 {
		b := r.Body
		if len(b) > 2000 {
			b = b[:2000]
		}
		hint = strings.ToLower(pyCut(string(b), 500))
	}
	if r.Status == 429 || (r.Status == 403 && ((rem != nil && *rem == 0) || strings.Contains(hint, "rate limit"))) {
		until, ok := parseReset(r.Header, now)
		if !ok {
			until = now + defaultBlock
		}
		if until > now+24*3600 {
			until = now + 24*3600
		}
		n.Block(source, until, fmt.Sprintf("HTTP %d", r.Status))
		noteLimited(ctx, source, until)
	}
}

func (n *Net) countRequest(source string) {
	n.mu.Lock()
	s := n.st(source)
	s.push(&s.requests, n.now())
	n.mu.Unlock()
}

func (n *Net) countHit(source string) {
	n.mu.Lock()
	s := n.st(source)
	s.push(&s.cacheHits, n.now())
	n.mu.Unlock()
}

func (n *Net) sem(source string) chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	if c, ok := n.sems[source]; ok {
		return c
	}
	size := concurrency[source]
	if size == 0 {
		size = 6
	}
	c := make(chan struct{}, size)
	n.sems[source] = c
	return c
}

// ---- tình trạng (Cài đặt → Giới hạn API)

// Status = status().
func (n *Net) Status() []jsonx.Ordered {
	n.mu.Lock()
	names := map[string]bool{"dockerhub": true, "github": true}
	for k := range n.state {
		names[k] = true
	}
	n.mu.Unlock()
	for _, h := range n.serverHosts() {
		delete(names, h)
	}
	list := make([]string, 0, len(names))
	for k := range names {
		list = append(list, k)
	}
	rank := func(x string) int {
		if x == "dockerhub" || x == "github" || x == "ghcr" {
			return 0
		}
		return 1
	}
	sortStrings(list, func(a, b string) bool {
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		return a < b
	})
	now := n.now()
	out := []jsonx.Ordered{}
	for _, src := range list {
		n.mu.Lock()
		s := n.st(src)
		req, hits := 0, 0
		for _, t := range s.requests {
			if t > now-3600 {
				req++
			}
		}
		for _, t := range s.cacheHits {
			if t > now-3600 {
				hits++
			}
		}
		blocked := n.blockedLocked(src)
		var rem, lim any
		if s.remaining != nil {
			rem = *s.remaining
		}
		if s.limit != nil {
			lim = *s.limit
		}
		reset, lastErr := int64(s.reset), s.lastError
		n.mu.Unlock()
		label := SourceLabels[src]
		if label == "" {
			label = src
		}
		var authed bool
		if src == "github" {
			authed = strings.TrimSpace(n.DB.GetSetting("github_token", "")) != ""
		} else {
			reg := src
			if src == "dockerhub" {
				reg = "docker.io"
			} else if src == "ghcr" {
				reg = "ghcr.io"
			}
			authed = n.LoginFor(reg) != nil
		}
		out = append(out, jsonx.Ordered{{Key: "source", Val: src}, {Key: "label", Val: label}, {Key: "requests_1h", Val: req},
			{Key: "cache_hits_1h", Val: hits}, {Key: "blocked_until", Val: int64(blocked)}, {Key: "remaining", Val: rem},
			{Key: "limit", Val: lim}, {Key: "reset", Val: reset}, {Key: "last_error", Val: lastErr}, {Key: "authenticated", Val: authed}})
	}
	return out
}

// serverHosts: tên máy của các máy chủ AppManager khác (setting remote_servers) — không phải nguồn cập nhật.
func (n *Net) serverHosts() []string {
	var items []map[string]any
	if json.Unmarshal([]byte(n.DB.GetSetting("remote_servers", "[]")), &items) != nil {
		return nil
	}
	var out []string
	for _, it := range items {
		if u, ok := it["url"].(string); ok {
			out = append(out, hostnameOf(u))
		}
	}
	return out
}
