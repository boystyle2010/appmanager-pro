package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/boystyle2010/appmanager-pro/go/internal/backup"
	"github.com/boystyle2010/appmanager-pro/go/internal/compose"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// updateAllExcluded = get_update_all_excluded().
func (s *Server) updateAllExcluded() []any {
	var data []any
	out := []any{}
	if json.Unmarshal([]byte(s.db.GetSetting("update_all_excluded", "[]")), &data) == nil {
		for _, x := range data {
			if v, ok := x.(string); ok {
				out = append(out, v)
			}
		}
	}
	return out
}

// GET /api/apps
func (s *Server) apiApps(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	l, err := s.apps.ListAll(r.Context(), true)
	if err != nil {
		errorJSON(w, 500, "Docker socket error: "+err.Error())
		return
	}
	out := l.JSON()
	out = append(out, jsonx.KV{Key: "checking_updates", Val: s.CheckRunning != nil && s.CheckRunning()})
	perApp := map[string][]any{}
	for _, b := range backup.List(s.cfg.DataDir) {
		perApp[b.App] = append(perApp[b.App], b.JSON)
	}
	get := func(k string) string { return s.db.GetSetting(k, "") }
	for _, a := range l.Apps {
		bs := perApp[a.Name]
		if bs == nil {
			bs = []any{}
		}
		var latest any
		if len(bs) > 0 {
			latest = bs[0]
		}
		n, skipped := 0, false
		if a.ComposePath != "" {
			project, _ := a.Get("project")
			names := []string{project.(string), a.Name, filepath.Base(filepath.Dir(a.ComposePath))}
			n, skipped = compose.DuplicateState(a.Name, a.ComposePath, names, s.cfg.CasaOSAppsDir, s.cfg.AppDataDir, get, s.apps.ComposeFiles(a.Name)...)
		}
		a.Ordered = append(a.Ordered, jsonx.KV{Key: "backups", Val: bs}, jsonx.KV{Key: "latest_backup", Val: latest},
			jsonx.KV{Key: "dup_compose", Val: n}, jsonx.KV{Key: "dup_skipped", Val: skipped})
	}
	out[3].Val = l.JSON()[3].Val // apps (đã thêm trường)
	set, _ := s.db.PublicSettings()
	out = append(out, jsonx.KV{Key: "update_all_excluded", Val: s.updateAllExcluded()},
		jsonx.KV{Key: "auto_update", Val: jsonx.Ordered{{Key: "enabled", Val: getv(set, "auto_update_enabled")}, {Key: "time", Val: getv(set, "auto_update_time")}}},
		jsonx.KV{Key: "app_version", Val: s.cfg.Version}, jsonx.KV{Key: "build", Val: s.BuildID})
	writeJSON(w, 200, out)
}

// GET /api/backups
func (s *Server) apiBackups(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	items := []any{}
	for _, b := range backup.List(s.cfg.DataDir) {
		items = append(items, b.JSON)
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// POST /api/apps/{container_id}/{action} — start / stop / restart / kill.
func (s *Server) apiAppAction(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, action := r.PathValue("container_id"), r.PathValue("action")
	switch action {
	case "start", "stop", "restart", "kill":
	default:
		errorJSON(w, 400, "Invalid action")
		return
	}
	err := s.docker.Action(r.Context(), id, action)
	var c docker.Obj
	if err == nil {
		c, err = s.docker.InspectContainer(r.Context(), id)
	}
	if errors.Is(err, docker.ErrNotFound) {
		errorJSON(w, 404, "Container not found")
		return
	}
	if err != nil {
		errorJSON(w, 500, err.Error())
		return
	}
	s.audit(r, user.Str("username"), action, id, "", true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "id", Val: docker.ShortID(c)}, {Key: "status", Val: docker.S(docker.M(c, "State"), "Status")}})
}

// appsSummary cho /api/health. FIX-11: bản Python gọi list_all_apps(False) (không đọc bộ đệm) nên "updates" luôn rỗng
// và "last_checked" luôn ""; bản Go đọc bộ đệm để trả đúng app có bản mới như tài liệu API nói.
func (s *Server) appsSummary(r *http.Request) (*AppsSummary, error) {
	l, err := s.apps.ListAll(r.Context(), true)
	if err != nil {
		return nil, err
	}
	ups := []string{}
	for _, a := range l.Apps {
		if a.HasUpdate {
			ups = append(ups, a.Name)
		}
	}
	return &AppsSummary{Summary: l.Summary, LastChecked: l.LastChecked, Updates: ups}, nil
}

func getv(o jsonx.Ordered, k string) any {
	v, _ := o.Get(k)
	return v
}
