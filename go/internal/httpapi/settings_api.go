package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// settingsWithNext = {**get_public_settings(), "auto_prune_next_run": get_auto_prune_next_run()}.
func (s *Server) settingsWithNext() (jsonx.Ordered, error) {
	set, err := s.db.PublicSettings()
	if err != nil {
		return nil, err
	}
	return append(set, jsonx.KV{Key: "auto_prune_next_run", Val: s.autoPruneNextRun()}), nil
}

// GET /api/settings — cài đặt chung + 30 dòng Lịch sử mới nhất.
func (s *Server) apiGetSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	// Bản Python đọc kết quả tự cập nhật của container phụ ở đây (collect_self_update_result) — bước 4.x.
	set, err := s.settingsWithNext()
	if err != nil {
		errorJSON(w, 500, "Internal Server Error")
		return
	}
	rows, err := s.db.UpdateHistory(30)
	if err != nil {
		errorJSON(w, 500, "Internal Server Error")
		return
	}
	hist := make([]any, len(rows))
	for i, r := range rows {
		hist[i] = rowOrdered(r, "id", "container_name", "app_title", "from_version", "to_version", "mode", "status", "message", "created_at", "has_log")
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "settings", Val: set}, {Key: "history", Val: hist}})
}

func rowOrdered(r map[string]any, keys ...string) jsonx.Ordered {
	o := make(jsonx.Ordered, 0, len(keys))
	for _, k := range keys {
		v := r[k]
		if f, ok := v.(float64); ok {
			v = jsonx.PyFloat(f)
		}
		o = append(o, jsonx.KV{Key: k, Val: v})
	}
	return o
}

// GET /api/history/{history_id}/log — nhật ký chi tiết của một dòng Lịch sử.
func (s *Server) apiUpdateLog(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	raw := r.PathValue("history_id")
	d, ok := pyIntStr(raw)
	if !ok {
		validationError(w, []any{verr("int_parsing", []any{"path", "history_id"}, "Input should be a valid integer, unable to parse string as an integer", raw)})
		return
	}
	id, err := strconv.ParseInt(d, 10, 64)
	if err != nil { // quá lớn: không có dòng nào
		errorJSON(w, 404, "Not found")
		return
	}
	row, err := s.db.UpdateLog(id)
	if err != nil {
		errorJSON(w, 500, "Internal Server Error")
		return
	}
	if row == nil {
		errorJSON(w, 404, "Not found")
		return
	}
	writeJSON(w, 200, rowOrdered(row, "id", "app_title", "status", "message", "created_at", "log"))
}

var settingsSpec = []fieldSpec{
	{name: "check_interval_hours", kind: kInt, def: int64(6)},
	{name: "auto_update_enabled", kind: kBool, def: false},
	{name: "auto_update_time", kind: kStr, def: "03:30"},
	{name: "prune_old_images", kind: kBool, def: true},
	{name: "auto_rollback", kind: kBool, def: true},
	{name: "health_wait_seconds", kind: kInt, def: int64(25)},
	{name: "auto_prune_enabled", kind: kBool, def: false},
	{name: "auto_prune_freq", kind: kStr, def: "weekly"},
	{name: "auto_prune_weekday", kind: kInt, def: int64(6)},
	{name: "auto_prune_time", kind: kStr, def: "04:00"},
	{name: "auto_prune_images", kind: kStr, def: "dangling"},
	{name: "auto_prune_cache", kind: kBool, def: true},
	{name: "backup_before_update", kind: kBool, def: true},
	{name: "backup_max_mb", kind: kInt, def: int64(2048)},
	{name: "backup_file_max_mb", kind: kInt, def: int64(50)},
	{name: "backup_keep", kind: kInt, def: int64(3)},
	{name: "github_token", kind: kStr, nullable: true},
}

// validHHMM = _valid_hhmm(): "H:M" hợp lệ → "HH:MM", sai → mặc định.
func validHHMM(v, def string) string {
	parts := strings.SplitN(v, ":", 2)
	if len(parts) != 2 {
		return def
	}
	h, ok1 := pyIntPart(parts[0])
	m, ok2 := pyIntPart(parts[1])
	if ok1 && ok2 && h >= 0 && h < 24 && m >= 0 && m < 60 {
		return fmt.Sprintf("%02d:%02d", h, m)
	}
	return def
}

func tf(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func clampStr(n, lo, hi int64) string { return strconv.FormatInt(max(lo, min(hi, n)), 10) }

func oneOf(v, def string, allowed ...string) string {
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return def
}

// POST /api/settings — lưu cài đặt chung (giá trị ngoài giới hạn bị kẹp như bản Python), đặt lại lịch.
func (s *Server) apiSaveSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, settingsSpec)
	if !ok {
		return
	}
	kv := [][2]string{
		{"check_interval_hours", clampStr(b.integer("check_interval_hours"), 1, 168)},
		{"auto_update_enabled", tf(b.boolean("auto_update_enabled"))},
		{"auto_update_time", validHHMM(b.str("auto_update_time"), "03:30")},
		{"prune_old_images", tf(b.boolean("prune_old_images"))},
		{"auto_rollback", tf(b.boolean("auto_rollback"))},
		{"health_wait_seconds", clampStr(b.integer("health_wait_seconds"), 10, 120)},
		{"auto_prune_enabled", tf(b.boolean("auto_prune_enabled"))},
		{"auto_prune_freq", oneOf(b.str("auto_prune_freq"), "weekly", "daily", "weekly", "monthly")},
		{"auto_prune_weekday", clampStr(b.integer("auto_prune_weekday"), 0, 6)},
		{"auto_prune_time", validHHMM(b.str("auto_prune_time"), "04:00")},
		{"auto_prune_images", oneOf(b.str("auto_prune_images"), "dangling", "off", "dangling", "all")},
		{"auto_prune_cache", tf(b.boolean("auto_prune_cache"))},
		{"backup_before_update", tf(b.boolean("backup_before_update"))},
		{"backup_max_mb", clampStr(b.integer("backup_max_mb"), 50, 102400)},
		{"backup_file_max_mb", clampStr(b.integer("backup_file_max_mb"), 1, 10240)},
		{"backup_keep", clampStr(b.integer("backup_keep"), 1, 20)},
	}
	if tok, isStr := b["github_token"].(string); isStr {
		kv = append(kv, [2]string{"github_token", strings.TrimFunc(tok, pyIsSpace)})
	}
	for _, p := range kv {
		if err := s.db.SetSetting(p[0], p[1]); err != nil {
			errorJSON(w, 500, "Internal Server Error")
			return
		}
	}
	s.configureJobs()
	s.audit(r, user.Str("username"), "settings_saved", "", "", true)
	set, err := s.settingsWithNext()
	if err != nil {
		errorJSON(w, 500, "Internal Server Error")
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "settings", Val: set}})
}
