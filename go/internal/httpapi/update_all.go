package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"github.com/boystyle2010/appmanager-pro/go/internal/updater"
)

// POST /api/update-all — cập nhật mọi app có bản mới (trừ danh sách loại), 202 + mã việc.
func (s *Server) apiUpdateAll(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if s.jobs.Running("update_all", "") != nil {
		errorJSON(w, 409, "Update all is already running")
		return
	}
	s.audit(r, user.Str("username"), "update_all", "", "api", true)
	job := s.jobs.Start("update_all", "", user.Str("username"), func(ctx context.Context, log func(string)) (jsonx.Ordered, error) {
		summary := jsonx.Ordered{{Key: "ok", Val: true}}
		err := s.upd.UpdateAll(ctx, func(ev jsonx.Ordered) {
			summary = updater.ApplyJobEvent(ev, log, summary)
		})
		return summary, err
	})
	id := ""
	if v, ok := job.Get("id"); ok {
		id, _ = v.(string)
	}
	writeJSON(w, http.StatusAccepted, append(job, jsonx.KV{Key: "url", Val: "/api/jobs/" + id}))
}

// POST /api/update-all/excluded — danh sách app không nằm trong "Cập nhật tất cả".
func (s *Server) apiUpdateAllExcluded(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "names", kind: kStrList, required: true}})
	if !ok {
		return
	}
	names := updater.NormalizeExcluded(strList(b["names"]))
	js, err := jsonx.Dumps(names, jsonx.PyDefault)
	if err != nil {
		errorJSON(w, 500, "Internal Server Error")
		return
	}
	if err := s.db.SetSetting("update_all_excluded", js); err != nil {
		errorJSON(w, 500, "Internal Server Error")
		return
	}
	s.audit(r, user.Str("username"), "update_all_excluded", pyx.Cut(strings.Join(names, ","), 300), "", true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "excluded", Val: names}})
}

// GET /ws/update/{container_name} — log từng dòng (text). Ngắt kết nối không huỷ cập nhật.
func (s *Server) wsUpdateApp(w http.ResponseWriter, r *http.Request) {
	conn, user := s.wsAccept(w, r)
	if conn == nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	name := r.PathValue("container_name")
	tag := strings.TrimSpace(r.URL.Query().Get("tag"))
	send := func(text string) {
		_ = conn.Write(context.Background(), websocket.MessageText, []byte(text))
	}
	if tag != "" {
		info, err := s.apps.ByName(context.Background(), name)
		if err != nil {
			return
		}
		allowed := info != nil && channelHas(info, tag)
		if !allowed && info != nil && s.checker != nil && s.checker.VersionTagAllowed(context.Background(), name, info.Str("image"), tag) {
			allowed = true
		}
		if !allowed {
			send("[ERROR] This tag is not an available version for this app.\n")
			return
		}
	}
	action := "update"
	if tag != "" {
		action = "channel_switch"
	}
	s.audit(r, user, action, name, tag, true)
	// context.Background: đóng WebSocket không huỷ lần cập nhật (send_log của Python nuốt lỗi).
	s.upd.Update(context.Background(), name, "manual", tag, send)
}

// GET /ws/update-all — sự kiện JSON (json.dumps mặc định, có khoảng trắng).
func (s *Server) wsUpdateAll(w http.ResponseWriter, r *http.Request) {
	conn, user := s.wsAccept(w, r)
	if conn == nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	s.audit(r, user, "update_all", "", "", true)
	_ = s.upd.UpdateAll(context.Background(), func(ev jsonx.Ordered) {
		b, err := jsonx.Dumps(ev, jsonx.PyDefault)
		if err != nil {
			return
		}
		_ = conn.Write(context.Background(), websocket.MessageText, []byte(b))
	})
}
