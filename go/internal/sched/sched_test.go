package sched

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

func TestCronNext(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	now := time.Date(2026, 12, 19, 10, 30, 0, 0, loc) // Thứ Bảy
	cases := []struct {
		c    Cron
		want time.Time
	}{
		{Cron{Hour: 4, Minute: 0, Weekday: -1}, time.Date(2026, 12, 20, 4, 0, 0, 0, loc)},
		{Cron{Hour: 11, Minute: 0, Weekday: -1}, time.Date(2026, 12, 19, 11, 0, 0, 0, loc)},
		{Cron{Hour: 10, Minute: 30, Weekday: -1}, time.Date(2026, 12, 19, 10, 30, 0, 0, loc)}, // đúng lúc này → chạy luôn (như APScheduler)
		{Cron{Hour: 4, Minute: 0, Weekday: 6}, time.Date(2026, 12, 20, 4, 0, 0, 0, loc)},      // Chủ nhật
		{Cron{Hour: 4, Minute: 0, Weekday: 0}, time.Date(2026, 12, 21, 4, 0, 0, 0, loc)},      // Thứ Hai
		{Cron{Hour: 23, Minute: 0, Weekday: 5}, time.Date(2026, 12, 19, 23, 0, 0, 0, loc)},    // Thứ Bảy, còn hôm nay
		{Cron{Hour: 4, Minute: 0, Weekday: -1, Monthly: true}, time.Date(2027, 1, 1, 4, 0, 0, 0, loc)},
	}
	for _, c := range cases {
		if got := c.c.Next(time.Time{}, now); !got.Equal(c.want) {
			t.Errorf("%+v: got %v want %v", c.c, got, c.want)
		}
	}
	// Đổi giờ mùa hè: 02:30 không có ngày 2026-03-29 ở Berlin → ngày sau
	ber, err := time.LoadLocation("Europe/Berlin")
	if err == nil {
		n := Cron{Hour: 2, Minute: 30, Weekday: -1}.Next(time.Time{}, time.Date(2026, 3, 28, 12, 0, 0, 0, ber))
		if n.Day() != 29 || n.Hour() != 3 || n.Minute() != 30 {
			t.Errorf("DST: %v", n)
		}
	}
}

func TestIntervalNext(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	iv := Interval{D: time.Hour}
	if got := iv.Next(time.Time{}, now); !got.Equal(now.Add(time.Hour)) {
		t.Fatal(got)
	}
	// lỡ 3 lần → chỉ chạy 1 lần, lần sau cách đều lần trước
	if got := iv.Next(now, now.Add(3*time.Hour+time.Minute)); !got.Equal(now.Add(4 * time.Hour)) {
		t.Fatal(got)
	}
}

func TestRunSingleInstanceAndReplace(t *testing.T) {
	s := New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop()
	var runs, concurrent, maxConc atomic.Int32
	s.Add("a", Interval{D: 40 * time.Millisecond}, time.Now().Add(10*time.Millisecond), func(context.Context) {
		c := concurrent.Add(1)
		if c > maxConc.Load() {
			maxConc.Store(c)
		}
		runs.Add(1)
		time.Sleep(150 * time.Millisecond) // lâu hơn khoảng lặp → các lần trùng bị bỏ
		concurrent.Add(-1)
	})
	time.Sleep(600 * time.Millisecond)
	if maxConc.Load() != 1 || runs.Load() < 2 || runs.Load() > 5 {
		t.Fatalf("runs %d max concurrent %d", runs.Load(), maxConc.Load())
	}
	// thay việc cùng id: việc cũ không chạy nữa
	var b atomic.Int32
	s.Add("a", Interval{D: time.Hour}, time.Time{}, func(context.Context) { b.Add(1) })
	before := runs.Load()
	time.Sleep(300 * time.Millisecond)
	if runs.Load() > before+1 || b.Load() != 0 {
		t.Fatalf("replaced job still running: %d → %d, new %d", before, runs.Load(), b.Load())
	}
	if !s.Has("a") || s.NextRun("a").Before(time.Now().Add(50*time.Minute)) {
		t.Fatal("next run of replaced job")
	}
	s.Remove("a")
	if s.Has("a") || !s.NextRun("a").IsZero() {
		t.Fatal("remove")
	}
}

func TestMisfireSkipped(t *testing.T) {
	s := New()
	var runs atomic.Int32
	s.Add("late", Interval{D: time.Hour}, time.Now().Add(-5*time.Second), func(context.Context) { runs.Add(1) })
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	time.Sleep(100 * time.Millisecond)
	cancel()
	s.Stop()
	if runs.Load() != 0 || s.NextRun("late").Before(time.Now().Add(50*time.Minute)) {
		t.Fatalf("late job ran %d / next %v", runs.Load(), s.NextRun("late"))
	}
}

// So giờ chạy kế tiếp của Cron với CronTrigger thật của APScheduler (múi giờ có đổi giờ mùa hè).
func TestCronMatchesAPScheduler(t *testing.T) {
	type kase struct {
		Now    string `json:"now"`
		Hour   int    `json:"hour"`
		Minute int    `json:"minute"`
		Dow    int    `json:"dow"`
		Day1   bool   `json:"day1"`
	}
	var cases []kase
	nows := []string{"2026-12-19T10:30:00", "2026-12-31T23:59:30", "2026-03-28T03:00:00", "2026-03-29T01:59:00",
		"2026-10-24T12:00:00", "2026-10-25T01:30:00", "2027-02-28T05:00:00", "2026-12-21T04:00:00"}
	for _, n := range nows {
		for _, hm := range [][2]int{{0, 0}, {2, 30}, {4, 0}, {23, 59}, {10, 30}} {
			for _, dow := range []int{-1, 0, 6, 5} {
				cases = append(cases, kase{n, hm[0], hm[1], dow, false})
			}
			cases = append(cases, kase{n, hm[0], hm[1], -1, true})
		}
	}
	var want []string
	pyref.Run(t, `from datetime import datetime
from zoneinfo import ZoneInfo
from apscheduler.triggers.cron import CronTrigger
tz = ZoneInfo("Europe/Berlin")
out = []
for c in json.load(sys.stdin):
    kw = {"hour": c["hour"], "minute": c["minute"], "timezone": tz}
    if c["dow"] >= 0: kw["day_of_week"] = c["dow"]
    if c["day1"]: kw["day"] = 1
    now = datetime.fromisoformat(c["now"]).replace(tzinfo=tz)
    out.append(CronTrigger(**kw).get_next_fire_time(None, now).isoformat())
print(json.dumps(out))`, cases, &want)
	ber, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	for i, c := range cases {
		now, _ := time.ParseInLocation("2006-01-02T15:04:05", c.Now, ber)
		got := Cron{Hour: c.Hour, Minute: c.Minute, Weekday: c.Dow, Monthly: c.Day1}.Next(time.Time{}, now)
		py, _ := time.Parse("2006-01-02T15:04:05-07:00", want[i])
		if got.Equal(py) {
			continue
		}
		// Lỗi của APScheduler 3 với zoneinfo: ngay sau lúc đổi sang giờ mùa hè, giờ trước 02:00 bị đẩy thêm 1 ngày /
		// 1 tuần / 1 tháng. Bản Go tính đúng (tests/parity/ALLOWED_DIFF.md).
		dst := time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC)
		if now.Before(dst) && got.After(dst) && py.After(got) && py.Sub(got) >= 23*time.Hour && got.Hour() < 2 {
			continue
		}
		t.Errorf("%+v: go %s py %s", c, got.Format(time.RFC3339), want[i])
	}
}

// FIX-48: Lưu cài đặt = Remove + Add trong lúc việc đang chạy → không được chạy song song lần hai.
func TestReplacedJobDoesNotOverlap(t *testing.T) {
	s := New()
	var active, peak, runs atomic.Int32
	fn := func(context.Context) {
		if n := active.Add(1); n > peak.Load() {
			peak.Store(n)
		}
		runs.Add(1)
		time.Sleep(120 * time.Millisecond)
		active.Add(-1)
	}
	s.Start(context.Background())
	for i := 0; i < 10; i++ {
		s.Remove("auto")
		s.Add("auto", Interval{20 * time.Millisecond}, time.Time{}, fn)
		time.Sleep(40 * time.Millisecond)
	}
	s.Stop()
	if peak.Load() != 1 || runs.Load() < 2 {
		t.Fatal("peak", peak.Load(), "runs", runs.Load())
	}
}
