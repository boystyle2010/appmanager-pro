package httpapi

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// POST /api/apps/{container_name}/update — bắt đầu cập nhật 1 app, trả mã việc (202).
// Log + progress là bước 4.2. Update All và WebSocket vẫn ở bước 4.4.
func (s *Server) apiUpdateJob(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	tag, ok := optionalTag(w, r)
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	info, ok := s.appByName(w, r, name)
	if !ok {
		return
	}
	if info == nil {
		errorJSON(w, 404, "App not found")
		return
	}
	if !truth(info, "can_update") {
		errorJSON(w, 400, "This app cannot be updated by AppManager")
		return
	}
	if tag != "" && !channelHas(info, tag) && !s.checker.VersionTagAllowed(r.Context(), name, info.Str("image"), tag) {
		errorJSON(w, 400, "This tag is not an available version for this app")
		return
	}
	if s.jobs.Running("update", name) != nil {
		errorJSON(w, 409, "This app is already being updated")
		return
	}
	detail := strings.TrimSpace("api " + tag)
	action := "update"
	if tag != "" {
		action = "channel_switch"
	}
	s.audit(r, user.Str("username"), action, name, detail, true)
	job := s.jobs.Start("update", name, user.Str("username"), func(ctx context.Context, log func(string)) (jsonx.Ordered, error) {
		return s.upd.Update(ctx, name, "manual", tag, log), nil
	})
	id := ""
	if v, ok := job.Get("id"); ok {
		id, _ = v.(string)
	}
	writeJSON(w, http.StatusAccepted, append(job, jsonx.KV{Key: "url", Val: "/api/jobs/" + id}))
}

// updateOne = update_app_stream cho lịch tự cập nhật. Docker run (4.3) và tự cập nhật chính mình
// (scheduler đã bỏ is_self) không chạy ở bước này.
func (s *Server) updateOne(ctx context.Context, name, mode string) {
	a, err := s.apps.ByName(ctx, name)
	if err != nil || a == nil {
		slog.Warn("auto-update: app not found", "app", name, "err", err)
		return
	}
	if a.Str("manage") == "run" {
		slog.Warn("auto-update: docker run updates are step 4.3, skipped", "app", name)
		return
	}
	res := s.upd.Update(ctx, name, mode, "", func(string) {})
	if v, ok := res.Get("ok"); !ok || !truthyVal(v) {
		errv, _ := res.Get("error")
		slog.Warn("auto-update finished", "app", name, "err", errv)
	}
}

func truthyVal(v any) bool {
	b, _ := v.(bool)
	return b
}

func optionalTag(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		errorJSON(w, http.StatusBadRequest, "Cannot read request body")
		return "", false
	}
	if len(raw) > maxBody {
		errorJSON(w, http.StatusRequestEntityTooLarge, "Request body too large")
		return "", false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", true // payload = None
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	b, ok := readBody(w, r, []fieldSpec{{name: "tag", kind: kStr, def: ""}})
	if !ok {
		return "", false
	}
	return strings.TrimSpace(b.str("tag")), true
}

func truth(info interface{ Get(string) (any, bool) }, k string) bool {
	v, ok := info.Get(k)
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

func channelHas(info interface{ Get(string) (any, bool) }, tag string) bool {
	v, _ := info.Get("channels")
	list, _ := v.([]any)
	for _, c := range list {
		switch m := c.(type) {
		case jsonx.Ordered:
			if m.Str("tag") == tag {
				return true
			}
		case map[string]any:
			if t, _ := m["tag"].(string); t == tag {
				return true
			}
		}
	}
	return false
}
