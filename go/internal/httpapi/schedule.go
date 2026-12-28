package httpapi

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/monitor"
	"github.com/boystyle2010/appmanager-pro/go/internal/policy"
	"github.com/boystyle2010/appmanager-pro/go/internal/sched"
)

// ResourceSampleEvery = RESOURCE_SAMPLE_MINUTES.
const ResourceSampleEvery = 5 * time.Minute

// StartupCheckDelay = chờ trước khi kiểm tra bản mới lúc khởi động (_startup_check_if_stale).
var StartupCheckDelay = 4 * time.Second

// Start = start_scheduler(): phục hồi cập nhật bị cắt ngang, rồi đặt lịch + chạy vòng lặp.
func (s *Server) Start(ctx context.Context) {
	s.collectSelfUpdate()
	s.recoverInterrupted(ctx)
	s.configureJobs()
	s.notifyJobs()
	s.sched.Add("run_recover", sched.Interval{D: time.Minute}, time.Time{}, s.recoverInterrupted)
	s.sched.Start(ctx)
	go s.startupCheckIfStale(ctx)
}

// Stop dừng lịch (chờ việc đang chạy nhận ctx huỷ).
func (s *Server) Stop() { s.sched.Stop() }

func setInt(set jsonx.Ordered, k string) int {
	v, _ := set.Get(k)
	n, _ := v.(int)
	return n
}

func setStr(set jsonx.Ordered, k string) string {
	v, _ := set.Get(k)
	str, _ := v.(string)
	return str
}

func setBool(set jsonx.Ordered, k string) bool {
	v, _ := set.Get(k)
	b, _ := v.(bool)
	return b
}

// pyIntPart = int(x) của Python cho một phần "HH" / "MM" (khoảng trắng 2 đầu, dấu, "_" giữa các chữ số).
func pyIntPart(x string) (int, bool) {
	d, ok := pyIntStr(x)
	if !ok || strings.Contains(strings.TrimFunc(x, pyIsSpace), ".") {
		return 0, false
	}
	n, err := strconv.Atoi(d)
	return n, err == nil
}

// configureJobs = configure_jobs(): gọi lúc khởi động và sau mỗi lần lưu Cài đặt (lịch tính lại từ lúc đó).
// Việc của các bước sau (tự cập nhật xong, compose chạy tốt, thông báo, máy phụ, quét lỗ hổng) gắn khi chuyển tới.
func (s *Server) configureJobs() {
	set, err := s.db.PublicSettings()
	if err != nil {
		slog.Error("configure jobs: settings", "err", err)
		return
	}
	hours := max(1, min(168, setInt(set, "check_interval_hours")))
	s.sched.Add("periodic_check", sched.Interval{D: time.Duration(hours) * time.Hour}, time.Time{}, func(ctx context.Context) {
		s.checker.CheckAll(ctx)
	})
	s.sched.Remove("auto_update_job")
	if setBool(set, "auto_update_enabled") {
		// Mỗi 5 phút xem app nào tới giờ (giờ chung hoặc giờ / ngày riêng theo quy tắc của từng app)
		s.sched.Add("auto_update_job", sched.Interval{D: 5 * time.Minute}, time.Time{}, s.runAutoUpdate)
	}
	s.sched.Add("resource_sampler", sched.Interval{D: ResourceSampleEvery}, time.Time{}, s.runResourceSampler)

	s.sched.Remove("auto_prune_job")
	if setBool(set, "auto_prune_enabled") && (setStr(set, "auto_prune_images") != "off" || setBool(set, "auto_prune_cache")) {
		ph, pm := 4, 0
		if parts := strings.SplitN(setStr(set, "auto_prune_time"), ":", 2); len(parts) == 2 {
			h, ok1 := pyIntPart(parts[0])
			m, ok2 := pyIntPart(parts[1])
			if ok1 && ok2 {
				ph, pm = h, m
			}
		}
		trig := sched.Cron{Hour: ph, Minute: pm, Weekday: -1}
		switch setStr(set, "auto_prune_freq") {
		case "weekly":
			trig.Weekday = max(0, min(6, setInt(set, "auto_prune_weekday")))
		case "monthly":
			trig.Monthly = true
		}
		if ph < 0 || ph > 23 || pm < 0 || pm > 59 { // CronTrigger báo ValueError → 04:00 hằng ngày
			trig = sched.Cron{Hour: 4, Minute: 0, Weekday: -1}
		}
		s.sched.Add("auto_prune_job", trig, time.Time{}, s.runAutoPrune)
	}
	// Compose chạy tốt gần nhất của app đang chạy ổn (30 phút, lần đầu sau 3 phút)
	s.sched.Add("compose_snapshot", sched.Interval{D: 30 * time.Minute}, composeSnapshotFirst(), s.runComposeSnapshot)
	s.sched.Add("self_update_result", sched.Interval{D: time.Minute}, time.Time{}, func(context.Context) { s.collectSelfUpdate() })
	if s.vuln != nil { // Quét lỗ hổng (0.26): theo lịch trong Cài đặt → Quét lỗ hổng
		s.vulnJob()
	}
}

// autoPruneNextRun = get_auto_prune_next_run() ("2006-01-02 15:04" giờ máy chủ, "" nếu không có lịch).
func (s *Server) autoPruneNextRun() string {
	t := s.sched.NextRun("auto_prune_job")
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

// runAutoUpdate = run_auto_update_job(): app nào tới giờ hôm nay → kiểm tra bản mới → cập nhật nếu đúng quy tắc.
// Máy tắt lúc tới giờ → chạy bù khi bật lại trong ngày. Mỗi app tối đa 1 lần / ngày (last_auto).
func (s *Server) runAutoUpdate(ctx context.Context) {
	set, err := s.db.PublicSettings()
	if err != nil || !setBool(set, "auto_update_enabled") {
		return
	}
	now := time.Now()
	today := now.Format("2006-01-02")
	prefs, err := s.db.QueryRows("SELECT * FROM app_prefs")
	if err != nil {
		slog.Warn("auto-update: read app_prefs", "err", err)
		return
	}
	for _, pref := range prefs {
		name := pref.Str("container_name")
		if !truthyRow(pref["auto_update"]) {
			continue
		}
		// FIX-13: quy tắc hỏng (sửa tay trong database) → quy tắc mặc định, không dừng cả vòng như bản Python
		p := policy.Of(pref.Str("policy"))
		if !policy.DueToday(p, setStr(set, "auto_update_time"), pref.Str("last_auto"), now) {
			continue
		}
		if _, err := s.db.Exec("UPDATE app_prefs SET last_auto = ? WHERE container_name = ?", today, name); err != nil {
			slog.Warn("auto-update: save last_auto", "app", name, "err", err)
		}
		s.checker.CheckOne(ctx, name)
		a, err := s.apps.ByName(ctx, name)
		if err != nil {
			slog.Error("auto-update check failed", "app", name, "err", err)
			continue
		}
		if a == nil || !a.HasUpdate || !appBool(a.Ordered, "can_update") || appBool(a.Ordered, "is_self") {
			continue
		}
		if hold, _ := a.Get("auto_hold"); hold != nil {
			slog.Info("auto-update held back by its rule", "app", name, "hold", hold)
			continue
		}
		ver, _ := a.Get("version")
		remote, _ := a.Get("remote_version")
		slog.Info("auto-updating", "app", name, "from", ver, "to", remote)
		if s.UpdateApp == nil {
			slog.Warn("auto-update: updating apps is not available in this build yet", "app", name)
			continue
		}
		s.UpdateApp(ctx, name, "auto")
	}
}

func truthyRow(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case int64:
		return x != 0
	case float64:
		return x != 0
	case string:
		return x != ""
	case bool:
		return x
	}
	return true
}

func appBool(o jsonx.Ordered, k string) bool {
	v, _ := o.Get(k)
	b, _ := v.(bool)
	return b
}

// runResourceSampler = run_resource_sampler(): CPU / RAM của container đang chạy, 5 phút / lần, giữ 7 ngày.
func (s *Server) runResourceSampler(ctx context.Context) {
	snap, err := monitor.Snapshot(ctx, s.docker, s.apps)
	if err != nil {
		slog.Debug("resource sampling skipped", "err", err)
		return
	}
	ts := time.Now().Unix()
	tasks, _ := snap.Get("tasks")
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	n := 0
	for _, t := range tasks.([]any) {
		row := t.(jsonx.Ordered)
		if setStr(row, "status") != "running" {
			continue
		}
		cpu, _ := row.Get("cpu_pct")
		mem, _ := row.Get("mem_bytes")
		if _, err := tx.Exec("INSERT INTO resource_samples (ts, container, cpu_pct, mem_bytes) VALUES (?, ?, ?, ?)",
			ts, setStr(row, "name"), float64(cpu.(jsonx.PyFloat)), monitorInt(mem)); err != nil {
			slog.Warn("resource sample", "err", err)
			return
		}
		n++
	}
	if n == 0 {
		return
	}
	if _, err := tx.Exec("DELETE FROM resource_samples WHERE ts < ?", ts-7*86400); err != nil {
		return
	}
	_ = tx.Commit()
}

func monitorInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case jsonx.PyFloat:
		return int64(x)
	}
	return 0
}

// runAutoPrune = run_auto_prune_job() — dọn SSD theo lịch (chỉ image + build cache). Phần dọn ở system_prune.go.
func (s *Server) runAutoPrune(ctx context.Context) {
	if s.AutoPrune != nil { // test thay được
		s.AutoPrune(ctx)
		return
	}
	s.autoPrune(ctx)
}

// startupCheckIfStale = _startup_check_if_stale(): làm mới AppManager Pro, rồi kiểm tra tất cả nếu bộ đệm trống / cũ
// hơn 1 giờ / giờ không đọc được.
func (s *Server) startupCheckIfStale(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(StartupCheckDelay):
	}
	s.checker.CheckOne(ctx, "appmanager-pro")
	rows, err := s.db.QueryRows("SELECT checked_at FROM update_cache")
	if err != nil || len(rows) == 0 {
		s.checker.CheckAll(ctx)
		return
	}
	latest := ""
	for _, r := range rows {
		if v := r.Str("checked_at"); v > latest {
			latest = v
		}
	}
	t, ok := parseAwareISO(latest)
	if !ok || time.Since(t) > time.Hour {
		s.checker.CheckAll(ctx)
	}
}

// parseAwareISO = datetime.fromisoformat() + phép trừ với giờ UTC: thiếu múi giờ (Python báo TypeError) → false.
func parseAwareISO(v string) (time.Time, bool) {
	if v == "" {
		return time.Time{}, false
	}
	v = strings.Replace(v, "Z", "+00:00", 1)
	for _, l := range []string{"2006-01-02T15:04:05.999999999-07:00", "2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02T15:04-07:00", "2006-01-02 15:04-07:00"} {
		if t, err := time.Parse(l, v); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
