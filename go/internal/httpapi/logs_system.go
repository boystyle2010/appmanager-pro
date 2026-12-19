package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/logs"
	"github.com/boystyle2010/appmanager-pro/go/internal/monitor"
)

func logError(w http.ResponseWriter, err error) {
	var le *logs.Error
	if errors.As(err, &le) {
		errorJSON(w, le.Status, le.Detail)
		return
	}
	errorJSON(w, 500, err.Error())
}

// queryDef = tham số chuỗi có mặc định.
func queryDef(r *http.Request, key, def string) string {
	vs, ok := r.URL.Query()[key]
	if !ok {
		return def
	}
	return vs[len(vs)-1]
}

// GET /api/apps/{container_name}/logs — log theo khoảng (15m, 1h, 6h, 24h, 7d, all), tìm chữ, mức.
func (s *Server) apiAppLogs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	limit, _, ok := queryInt(w, r, "limit", 2000)
	if !ok {
		return
	}
	out, err := logs.Fetch(r.Context(), s.docker, r.PathValue("container_name"), queryDef(r, "range", "1h"),
		queryDef(r, "q", ""), queryDef(r, "level", ""), limit)
	if err != nil {
		logError(w, err)
		return
	}
	writeJSON(w, 200, out)
}

// GET /api/apps/{container_name}/logs/download — file .txt (cùng bộ lọc, tối đa 50 MB), đọc dần từ Docker.
func (s *Server) apiAppLogsDownload(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	name, rng := r.PathValue("container_name"), queryDef(r, "range", "24h")
	fname, write, err := logs.Download(r.Context(), s.docker, name, rng, queryDef(r, "q", ""), queryDef(r, "level", ""))
	if err != nil {
		logError(w, err)
		return
	}
	s.audit(r, user.Str("username"), "logs_download", name, rng, true)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+fname+`"`)
	w.WriteHeader(200)
	fl, _ := w.(http.Flusher)
	_ = write(w, func() {
		if fl != nil {
			fl.Flush()
		}
	})
}

// GET /api/system/history — mẫu CPU / RAM (5 phút / lần) của 1 container hoặc tổng mọi container.
func (s *Server) apiResourceHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	hours, rawHours, ok := queryInt(w, r, "hours", 24)
	if !ok {
		return
	}
	container := queryDef(r, "container", "")
	since := time.Now().Unix() - max(1, min(168, hours))*3600
	var rows []db.Row
	var err error
	if container != "" {
		rows, err = s.db.QueryRows("SELECT ts, cpu_pct, mem_bytes FROM resource_samples WHERE container = ? AND ts >= ? ORDER BY ts", container, since)
	} else {
		rows, err = s.db.QueryRows("SELECT ts, SUM(cpu_pct) AS cpu_pct, SUM(mem_bytes) AS mem_bytes FROM resource_samples "+
			"WHERE ts >= ? GROUP BY ts ORDER BY ts", since)
	}
	if err != nil {
		errorJSON(w, 500, err.Error())
		return
	}
	points := make([]any, len(rows))
	for i, row := range rows {
		p := jsonx.Ordered{}
		for _, k := range []string{"ts", "cpu_pct", "mem_bytes"} {
			v := row[k]
			if f, isF := v.(float64); isF {
				v = jsonx.PyFloat(f)
			}
			p = append(p, jsonx.KV{Key: k, Val: v})
		}
		points[i] = p
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "container", Val: container}, {Key: "hours", Val: json.RawMessage(rawHours)}, {Key: "points", Val: points}})
}

// GET /api/system/storage — dung lượng Docker + phần dọn được.
func (s *Server) apiSystemStorage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	out, err := monitor.DiskUsage(r.Context(), s.docker)
	if err != nil {
		errorJSON(w, 500, "Storage inspect failed: "+err.Error())
		return
	}
	writeJSON(w, 200, out)
}
