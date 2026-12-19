package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/monitor"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

var pruneSpec = []fieldSpec{{name: "prune_images", kind: kBool, def: true}, {name: "all_unused_images", kind: kBool, def: false},
	{name: "prune_build_cache", kind: kBool, def: true}, {name: "prune_containers", kind: kBool, def: false},
	{name: "prune_volumes", kind: kBool, def: false}}

// POST /api/system/prune — dọn Docker theo lựa chọn (trang Bộ nhớ & SSD).
func (s *Server) apiSystemPrune(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, pruneSpec)
	if !ok {
		return
	}
	res, err := monitor.Prune(r.Context(), s.docker, monitor.PruneOptions{Images: b.boolean("prune_images"),
		AllUnusedImages: b.boolean("all_unused_images"), BuildCache: b.boolean("prune_build_cache"),
		Containers: b.boolean("prune_containers"), Volumes: b.boolean("prune_volumes")})
	if err != nil {
		s.audit(r, user.Str("username"), "prune", "", pyx.Cut(err.Error(), 200), false)
		errorJSON(w, 500, "Prune failed: "+err.Error())
		return
	}
	disp, _ := res.Get("freed_display")
	s.audit(r, user.Str("username"), "prune", "", "Freed "+pyx.Str(disp), true)
	writeJSON(w, 200, res)
}

// autoPrune = run_auto_prune_job(): dọn SSD theo lịch — chỉ image + build cache, KHÔNG bao giờ tự xoá container / volume.
// Ghi Lịch sử ("system", "Auto SSD cleanup") + setting auto_prune_last ("YYYY-MM-DD HH:MM • …").
func (s *Server) autoPrune(ctx context.Context) {
	set, err := s.db.PublicSettings()
	if err != nil {
		slog.Error("auto prune: settings", "err", err)
		return
	}
	if !setBool(set, "auto_prune_enabled") {
		return
	}
	mode := setStr(set, "auto_prune_images")
	doImages := mode == "dangling" || mode == "all"
	doCache := setBool(set, "auto_prune_cache")
	if !doImages && !doCache {
		return
	}
	now := time.Now().Format("2006-01-02 15:04")
	res, err := monitor.Prune(ctx, s.docker, monitor.PruneOptions{Images: doImages, AllUnusedImages: mode == "all", BuildCache: doCache})
	if err != nil {
		_ = s.db.AddUpdateHistory("system", "Auto SSD cleanup", "", "", "auto", "failed", pyx.Cut(err.Error(), 200))
		_ = s.db.SetSetting("auto_prune_last", now+" • Failed: "+pyx.Cut(err.Error(), 80))
		slog.Warn("Auto prune failed", "err", err)
		return
	}
	disp, _ := res.Get("freed_display")
	msg := "Freed " + pyx.Str(disp)
	_ = s.db.AddUpdateHistory("system", "Auto SSD cleanup", "", "", "auto", "success", msg)
	_ = s.db.SetSetting("auto_prune_last", now+" • "+msg)
	slog.Info("Auto prune", "result", msg)
}
