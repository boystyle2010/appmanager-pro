// Package jobs = app/core/jobs.py: việc chạy nền cho API HTTP (cập nhật 1 app / cập nhật tất cả).
//
// Script / Home Assistant / Home OS gọi HTTP nên cần "bắt đầu việc -> trả mã việc ngay -> hỏi lại trạng thái".
// Việc chỉ giữ trong bộ nhớ (50 việc gần nhất); kết quả lâu dài vẫn nằm trong Lịch sử cập nhật.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

const (
	MaxJobs = 50
	MaxLog  = 200_000 // ký tự (Python cắt chuỗi theo ký tự)
)

// Job là một việc. Trường giữ đúng thứ tự JSON của bản Python.
type Job struct {
	ID       string
	Kind     string
	Target   string
	User     string
	Status   string // running | success | failed
	Started  float64
	Finished float64 // 0 = chưa xong (JSON ra số nguyên 0 như Python)
	Result   jsonx.Ordered
	Log      string

	healthAt float64 // _health_at
	pct      int     // _pct
}

// Runner chạy việc: append(text) ghi log; trả kết quả (ok, …). Lỗi = việc thất bại.
type Runner func(ctx context.Context, appendLog func(string)) (jsonx.Ordered, error)

// Store giữ các việc trong bộ nhớ.
type Store struct {
	mu   sync.Mutex
	jobs map[string]*Job
	Now  func() time.Time
	wg   sync.WaitGroup
}

// New tạo kho việc rỗng.
func New() *Store { return &Store{jobs: map[string]*Job{}, Now: time.Now} }

func (s *Store) now() float64 { return float64(s.Now().UnixNano()) / 1e9 }

var (
	windowRe = regexp.MustCompile(`Checking the new container[^\n]*? for ([0-9]+)s`)
	layerKw  = []string{"Pull complete", "Pulled", "Already exists", "Download complete"}
)

// rfind = str.rfind (vị trí theo byte là đủ: chỉ dùng để so sánh với nhau).
func rfindAny(s string, keys ...string) int {
	best := -1
	for _, k := range keys {
		if i := strings.LastIndex(s, k); i > best {
			best = i
		}
	}
	return best
}

// progress = _progress(): bước + phần trăm của việc cập nhật (đọc từ log). Gọi khi đang giữ khoá.
func (s *Store) progress(j *Job) jsonx.Ordered {
	if j.Kind != "update" {
		return nil
	}
	if j.Status == "success" {
		return jsonx.Ordered{{Key: "stage", Val: "done"}, {Key: "percent", Val: 100}}
	}
	log := j.Log
	stage, pct := "start", 4
	if i := strings.LastIndex(log, "Backing up"); i >= 0 {
		stage, pct = "backup", 10
		if strings.Contains(log[i:], "archive") {
			pct = 18
		}
	}
	pull := rfindAny(log, "$ docker compose pull", "$ docker pull", "Pulling ")
	if pull >= 0 {
		layers := 0
		for _, k := range layerKw {
			layers += strings.Count(log[pull:], k)
		}
		stage, pct = "pull", 22+min(33, layers*3)
	}
	if rfindAny(log, "$ docker compose up", "==> Creating ", "==> Stopping ") > pull {
		stage, pct = "recreate", 60
	}
	if h := strings.LastIndex(log, "Checking the new container"); h >= 0 {
		window := 30
		if m := windowRe.FindStringSubmatch(log[h:]); m != nil {
			window = 1 << 30
			if n, err := strconv.Atoi(m[1]); err == nil && n < window {
				window = n
			}
		}
		if j.healthAt == 0 {
			j.healthAt = s.now()
		}
		frac := (s.now() - j.healthAt) / float64(max(1, window))
		stage, pct = "health", 70+int(min(1.0, frac)*24)
	}
	if strings.Contains(log, "Helper launched") {
		stage, pct = "self", 55
	}
	if strings.Contains(log, "Rolling back") || strings.Contains(log, "Rolled back") {
		stage, pct = "rollback", max(pct, 85)
	} else if strings.Contains(log, "Refreshing update status") {
		stage, pct = "finish", 97
	}
	if j.Status == "failed" && stage != "rollback" {
		stage = "failed"
	}
	pct = max(pct, j.pct)
	j.pct = pct
	return jsonx.Ordered{{Key: "stage", Val: stage}, {Key: "percent", Val: pct}}
}

func num(f float64) any {
	if f == 0 {
		return 0
	}
	return jsonx.PyFloat(f)
}

// public = _public(): bỏ log và trường nội bộ; thêm progress (việc cập nhật).
func (s *Store) public(j *Job, withLog bool) jsonx.Ordered {
	res := j.Result
	if res == nil {
		res = jsonx.Ordered{}
	}
	out := jsonx.Ordered{
		{Key: "id", Val: j.ID}, {Key: "kind", Val: j.Kind}, {Key: "target", Val: j.Target}, {Key: "user", Val: j.User},
		{Key: "status", Val: j.Status}, {Key: "started", Val: num(j.Started)}, {Key: "finished", Val: num(j.Finished)},
		{Key: "result", Val: res},
	}
	if p := s.progress(j); p != nil {
		out = append(out, jsonx.KV{Key: "progress", Val: p})
	}
	if withLog {
		out = append(out, jsonx.KV{Key: "log", Val: j.Log})
	}
	return out
}

// Get = jobs.get(id, log=True); nil = không có.
func (s *Store) Get(id string, withLog bool) jsonx.Ordered {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		return s.public(j, withLog)
	}
	return nil
}

func (s *Store) sorted() []*Job {
	all := make([]*Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		all = append(all, j)
	}
	sort.SliceStable(all, func(a, b int) bool { return all[a].Started > all[b].Started })
	return all
}

// Recent = jobs.recent(limit): mới nhất trước.
func (s *Store) Recent(limit int) []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []any{}
	for i, j := range s.sorted() {
		if i >= limit {
			break
		}
		out = append(out, s.public(j, false))
	}
	return out
}

// Running = jobs.running(kind, target): việc cùng loại đang chạy (nil = không có).
func (s *Store) Running(kind, target string) jsonx.Ordered {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.Status == "running" && j.Kind == kind && j.Target == target {
			return s.public(j, false)
		}
	}
	return nil
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func cutTail(s string, n int) string {
	count := 0
	for i := len(s); i > 0; {
		_, size := lastRune(s[:i])
		i -= size
		count++
		if count == n {
			return s[i:]
		}
	}
	return s
}

func lastRune(s string) (rune, int) {
	for k := 1; k <= 4 && k <= len(s); k++ {
		if b := s[len(s)-k]; b&0xC0 != 0x80 {
			return rune(b), k
		}
	}
	return 0, 1
}

// scalarResult = {k: v for k, v in res.items() if isinstance(v, (str, int, float, bool, NoneType))}.
func scalarResult(res jsonx.Ordered) jsonx.Ordered {
	out := jsonx.Ordered{}
	for _, kv := range res {
		switch kv.Val.(type) {
		case nil, string, bool, int, int64, float64, jsonx.PyFloat:
			out = append(out, kv)
		default:
			if _, ok := kv.Val.(interface{ String() string }); ok { // json.Number
				out = append(out, kv)
			}
		}
	}
	return out
}

// Start = jobs.start(kind, target, user, runner): chạy runner trong goroutine, trả việc (chưa có log).
func (s *Store) Start(kind, target, user string, run Runner) jsonx.Ordered {
	s.mu.Lock()
	if len(s.jobs) >= MaxJobs {
		var done []*Job
		for _, j := range s.jobs {
			if j.Status != "running" {
				done = append(done, j)
			}
		}
		sort.SliceStable(done, func(a, b int) bool { return done[a].Started < done[b].Started })
		drop := len(s.jobs) - MaxJobs + 1
		for i := 0; i < drop && i < len(done); i++ {
			delete(s.jobs, done[i].ID)
		}
	}
	j := &Job{ID: newID(), Kind: kind, Target: target, User: user, Status: "running", Started: s.now(), Result: jsonx.Ordered{}}
	s.jobs[j.ID] = j
	pub := s.public(j, false)
	s.mu.Unlock()

	appendLog := func(text string) {
		if strings.Contains(text, "__SELF_UPDATE_RELOAD__") {
			return
		}
		s.mu.Lock()
		j.Log = cutTail(j.Log+text, MaxLog)
		s.mu.Unlock()
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		var res jsonx.Ordered
		var err error
		func() {
			defer func() {
				if r := recover(); r != nil { // việc nền không được làm sập máy chủ
					err = fmt.Errorf("%v", r)
				}
			}()
			res, err = run(context.Background(), appendLog)
		}()
		if err != nil {
			appendLog("\n[ERROR] " + err.Error() + "\n")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil {
			j.Status = "failed"
			j.Result = jsonx.Ordered{{Key: "error", Val: pyx.Cut(err.Error(), 300)}}
		} else {
			j.Result = scalarResult(res)
			ok, _ := res.Get("ok")
			j.Status = "failed"
			if pyx.Truthy(ok) {
				j.Status = "success"
			}
		}
		j.Finished = s.now()
	}()
	return pub
}

// Wait chờ mọi việc đang chạy (dùng trong test).
func (s *Store) Wait() { s.wg.Wait() }
