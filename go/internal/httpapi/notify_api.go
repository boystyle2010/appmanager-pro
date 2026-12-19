package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/notify"
	"github.com/boystyle2010/appmanager-pro/go/internal/sched"
	"github.com/boystyle2010/appmanager-pro/go/internal/servers"
)

// ---- Thông báo (app/main.py mục "Thông báo"; kênh Web Push / Email gửi thật ở bước 3.3)

var notifyChannelSpec = []fieldSpec{
	{name: "ui_lang", kind: kStr, def: ""}, {name: "id", kind: kStr, def: ""}, {name: "type", kind: kStr, required: true},
	{name: "name", kind: kStr, def: ""}, {name: "enabled", kind: kBool, def: true}, {name: "private", kind: kBool, def: false},
	{name: "events", kind: kStrList, def: []any{}}, {name: "config", kind: kODict, def: jsonx.Ordered{}},
}

var notifySettingsSpec = []fieldSpec{
	{name: "quiet_enabled", kind: kBool, nullable: true}, {name: "quiet_start", kind: kStr, nullable: true},
	{name: "quiet_end", kind: kStr, nullable: true}, {name: "disk_pct", kind: kInt, nullable: true},
	{name: "lang", kind: kStr, nullable: true},
}

var notifyIDSpec = []fieldSpec{{name: "id", kind: kStr, required: true}}

func (s *Server) notifyRoutes() {
	m := s.mux
	m.HandleFunc("GET /api/notify", s.apiNotifyGet)
	m.HandleFunc("POST /api/notify/channels", s.apiNotifySave)
	m.HandleFunc("POST /api/notify/channels/delete", s.apiNotifyDelete)
	m.HandleFunc("POST /api/notify/test", s.apiNotifyTest)
	m.HandleFunc("POST /api/notify/settings", s.apiNotifySettings)
}

func anyList(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

// GET /api/notify
func (s *Server) apiNotifyGet(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "channels", Val: s.notify.Masked()}, {Key: "settings", Val: s.notify.Settings()},
		{Key: "events", Val: anyList(notify.Events)}, {Key: "critical", Val: anyList(notify.Critical)}})
}

// POST /api/notify/channels — thêm / sửa kênh (ô bí mật để trống = giữ giá trị cũ).
func (s *Server) apiNotifySave(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, notifyChannelSpec)
	if !ok {
		return
	}
	if l := b.str("ui_lang"); s.langs.Codes()[l] && s.db.GetSetting("notify_lang", "") == "" {
		_ = s.db.SetSetting("notify_lang", l)
	}
	data := jsonx.Ordered{}
	for _, f := range notifyChannelSpec {
		data = append(data, jsonx.KV{Key: f.name, Val: b[f.name]})
	}
	ch, err := s.notify.Upsert(data)
	if err != nil {
		errorJSON(w, 400, err.Error())
		return
	}
	s.audit(r, user.Str("username"), "notify_channel_save", ch.Str("type"), ch.Str("name"), true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "id", Val: ch.Str("id")}})
}

// POST /api/notify/channels/delete
func (s *Server) apiNotifyDelete(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, notifyIDSpec)
	if !ok {
		return
	}
	s.notify.Delete(b.str("id"))
	s.audit(r, user.Str("username"), "notify_channel_delete", b.str("id"), "", true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}})
}

// POST /api/notify/test — gửi tin thử và đợi kết quả.
func (s *Server) apiNotifyTest(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, notifyIDSpec)
	if !ok {
		return
	}
	ch := s.notify.ByID(b.str("id"))
	if ch == nil {
		errorJSON(w, 404, "Channel not found")
		return
	}
	sent, detail := s.notify.SendTest(ch)
	s.audit(r, user.Str("username"), "notify_test", ch.Str("type"), detail, sent)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: sent}, {Key: "detail", Val: detail}})
}

// POST /api/notify/settings — giờ im lặng, ngưỡng ổ đĩa, ngôn ngữ tin nhắn.
func (s *Server) apiNotifySettings(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, notifySettingsSpec)
	if !ok {
		return
	}
	data := map[string]any{}
	for k, v := range b {
		if v != nil {
			data[k] = v
		}
	}
	s.notify.SaveSettings(data)
	s.audit(r, user.Str("username"), "notify_settings", "", "", true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "settings", Val: s.notify.Settings()}})
}

// onChecked = phần cuối check_all_updates(): báo các bản mới chưa từng báo.
func (s *Server) onChecked() {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Update notification failed", "err", r)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	list, err := s.apps.ListAll(ctx, true)
	if err != nil {
		slog.Error("Update notification failed", "err", err)
		return
	}
	items := make([]jsonx.Ordered, len(list.Apps))
	for i, a := range list.Apps {
		items[i] = a.Ordered
	}
	s.notify.OnUpdatesFound(items)
}

// notifyJobs = các job thông báo của start_scheduler().
func (s *Server) notifyJobs() {
	now := time.Now()
	s.sched.Add("notify_health", sched.Interval{D: notify.HealthEvery}, now.Add(notify.HealthFirst), func(ctx context.Context) {
		if _, err := s.notify.CheckAppHealth(ctx); err != nil {
			slog.Error("notify_health", "err", err)
		}
	})
	s.sched.Add("notify_disk", sched.Interval{D: notify.DiskEvery}, now.Add(notify.DiskFirst), func(context.Context) { s.notify.CheckDisk() })
	s.sched.Add("notify_flush", sched.Interval{D: notify.FlushEvery}, time.Time{}, func(context.Context) { s.notify.FlushDeferred() })
	// Máy phụ (0.21): báo khi mất kết nối / kết nối lại
	s.sched.Add("servers_watch", sched.Interval{D: servers.WatchEvery}, now.Add(servers.WatchFirst), func(ctx context.Context) {
		s.servers.WatchOnce(ctx)
	})
}
