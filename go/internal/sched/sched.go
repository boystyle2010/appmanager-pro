// Package sched = phần APScheduler mà scheduler.py dùng: việc lặp theo khoảng (IntervalTrigger, có thể đặt lần chạy
// đầu) và theo giờ trong ngày / thứ / ngày 1 hằng tháng (CronTrigger, giờ máy chủ). Như mặc định của APScheduler 3:
// mỗi việc chỉ 1 lần chạy cùng lúc (max_instances=1), trễ quá 1 giây thì bỏ lần đó (misfire_grace_time=1, coalesce).
package sched

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// Trigger tính lần chạy kế tiếp sau `prev` (lần vừa đến hạn; zero = chưa chạy lần nào, tính từ `now`).
type Trigger interface {
	Next(prev, now time.Time) time.Time
}

// Interval = IntervalTrigger(d): lần đầu = lúc thêm + d, sau đó cách đều d tính từ lần trước.
type Interval struct{ D time.Duration }

func (t Interval) Next(prev, now time.Time) time.Time {
	if prev.IsZero() {
		return now.Add(t.D)
	}
	n := prev.Add(t.D)
	for !n.After(now) { // bỏ các lần đã lỡ (coalesce)
		n = n.Add(t.D)
	}
	return n
}

// Cron = CronTrigger(hour, minute[, day_of_week | day=1]) theo giờ địa phương.
// Weekday: -1 = mọi ngày, 0 = Thứ Hai … 6 = Chủ nhật (như APScheduler). Monthly: ngày 1 hằng tháng.
type Cron struct {
	Hour, Minute int
	Weekday      int
	Monthly      bool
}

// Next = CronTrigger.get_next_fire_time: lần đầu tính cả đúng lúc `now`; sau một lần chạy thì lần kế tiếp phải sau
// cả lần đó lẫn `now`. Giờ không có (đổi sang giờ mùa hè) → cùng thời điểm như APScheduler (02:30 → 03:30 giờ mới);
// giờ lặp lại (đổi về giờ mùa đông) → lần đầu tiên.
func (t Cron) Next(prev, now time.Time) time.Time {
	from := now
	if !prev.IsZero() {
		if prev.After(from) {
			from = prev
		}
		from = from.Add(time.Microsecond)
	}
	loc := now.Location()
	y, m, d := from.Date()
	for i := 0; i < 400; i++ {
		c := time.Date(y, m, d+i, t.Hour, t.Minute, 0, 0, loc)
		if e := c.Add(-time.Hour); e.Hour() == c.Hour() && e.Minute() == c.Minute() && e.Day() == c.Day() {
			c = e
		}
		if c.Before(from) {
			continue
		}
		if t.Monthly && c.Day() != 1 {
			continue
		}
		if t.Weekday >= 0 && (int(c.Weekday())+6)%7 != t.Weekday {
			continue
		}
		return c
	}
	return time.Time{}
}

// MisfireGrace = misfire_grace_time mặc định của APScheduler.
const MisfireGrace = time.Second

type job struct {
	id   string
	trig Trigger
	fn   func(ctx context.Context)
	next time.Time
}

// Scheduler chạy các việc trong goroutine riêng.
type Scheduler struct {
	mu   sync.Mutex
	jobs map[string]*job
	// running theo id, tách khỏi job: Lưu cài đặt gỡ rồi thêm lại việc trong lúc nó đang chạy (FIX-48)
	running map[string]bool
	wake    chan struct{}
	Now     func() time.Time
	ctx     context.Context
	stop    context.CancelFunc
	wg      sync.WaitGroup
}

// New tạo bộ lập lịch (chưa chạy).
func New() *Scheduler {
	return &Scheduler{jobs: map[string]*job{}, running: map[string]bool{}, wake: make(chan struct{}, 1), Now: time.Now}
}

// Add = add_job(replace_existing=True): thay việc cùng id (lịch tính lại từ bây giờ). first ≠ zero = next_run_time.
func (s *Scheduler) Add(id string, trig Trigger, first time.Time, fn func(ctx context.Context)) {
	s.mu.Lock()
	j := &job{id: id, trig: trig, fn: fn}
	if first.IsZero() {
		j.next = trig.Next(time.Time{}, s.Now())
	} else {
		j.next = first
	}
	s.jobs[id] = j
	s.mu.Unlock()
	s.poke()
}

// Remove = remove_job (không có thì thôi).
func (s *Scheduler) Remove(id string) {
	s.mu.Lock()
	delete(s.jobs, id)
	s.mu.Unlock()
	s.poke()
}

// Has = get_job(id) is not None.
func (s *Scheduler) Has(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobs[id] != nil
}

// NextRun = job.next_run_time (zero nếu không có việc).
func (s *Scheduler) NextRun(id string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		return j.next
	}
	return time.Time{}
}

// IDs: danh sách việc (sắp theo tên) — cho test / chẩn đoán.
func (s *Scheduler) IDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.jobs))
	for id := range s.jobs {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (s *Scheduler) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Start chạy vòng lặp tới khi ctx kết thúc / Stop.
func (s *Scheduler) Start(ctx context.Context) {
	s.ctx, s.stop = context.WithCancel(ctx)
	s.wg.Add(1)
	go s.loop()
}

// Stop dừng vòng lặp (việc đang chạy nhận ctx bị huỷ).
func (s *Scheduler) Stop() {
	if s.stop != nil {
		s.stop()
		s.wg.Wait()
	}
}

func (s *Scheduler) loop() {
	defer s.wg.Done()
	for {
		now := s.Now()
		wait := time.Hour
		s.mu.Lock()
		for _, j := range s.jobs {
			if j.next.IsZero() {
				continue
			}
			if !j.next.After(now) {
				s.fire(j, now)
			}
			if d := j.next.Sub(now); !j.next.IsZero() && d < wait {
				wait = d
			}
		}
		s.mu.Unlock()
		t := time.NewTimer(max(wait, 5*time.Millisecond))
		select {
		case <-s.ctx.Done():
			t.Stop()
			return
		case <-s.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// fire (đang giữ mu): chạy nếu chưa trễ quá MisfireGrace và chưa có lần nào đang chạy; luôn tính lần kế tiếp.
func (s *Scheduler) fire(j *job, now time.Time) {
	due := j.next
	j.next = j.trig.Next(due, now)
	switch {
	case now.Sub(due) > MisfireGrace:
		slog.Warn("scheduled job missed its time, skipped", "job", j.id, "late", now.Sub(due).Round(time.Second))
	case s.running[j.id]:
		slog.Warn("scheduled job still running, skipped", "job", j.id)
	default:
		s.running[j.id] = true
		fn := j.fn
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() {
				if r := recover(); r != nil {
					slog.Error("scheduled job crashed", "job", j.id, "err", r)
				}
				s.mu.Lock()
				delete(s.running, j.id)
				s.mu.Unlock()
			}()
			fn(s.ctx)
		}()
	}
}
