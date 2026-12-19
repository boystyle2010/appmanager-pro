package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"github.com/boystyle2010/appmanager-pro/go/internal/sched"
	"github.com/boystyle2010/appmanager-pro/go/internal/vulnscan"
)

// Quét lỗ hổng (0.26) + bộ nhớ đệm máy chủ (Cài đặt → Bộ nhớ đệm).

var vulnScanSpec = []fieldSpec{{name: "name", kind: kStr, def: ""}, {name: "force", kind: kBool, def: true}}
var vulnAcceptSpec = []fieldSpec{{name: "name", kind: kStr, required: true}, {name: "accept", kind: kBool, def: true}}
var vulnSettingsSpec = []fieldSpec{{name: "enabled", kind: kBool, nullable: true}, {name: "schedule", kind: kStr, nullable: true},
	{name: "time", kind: kStr, nullable: true}, {name: "weekday", kind: kInt, nullable: true}, {name: "after_update", kind: kBool, nullable: true},
	{name: "fixable_only", kind: kBool, nullable: true}, {name: "card_badge", kind: kBool, nullable: true},
	{name: "severities", kind: kStrList, nullable: true}}
var cacheClearSpec = []fieldSpec{{name: "kind", kind: kStr, required: true}}

func (s *Server) vulnRoutes() {
	m := s.mux
	m.HandleFunc("GET /api/vulns", s.apiVulns)
	m.HandleFunc("GET /api/vulns/{container_name}", s.apiVulnDetail)
	m.HandleFunc("POST /api/vulns/scan", s.apiVulnScan)
	m.HandleFunc("POST /api/vulns/accept", s.apiVulnAccept)
	m.HandleFunc("POST /api/vulns/settings", s.apiVulnSettings)
	m.HandleFunc("POST /api/vulns/install", s.apiVulnInstall)
	m.HandleFunc("POST /api/vulns/uninstall", s.apiVulnUninstall)
	m.HandleFunc("GET /api/system/caches", s.apiCaches)
	m.HandleFunc("POST /api/system/caches/clear", s.apiCachesClear)
}

// vulnApps = list_all_apps(include_cache=False)["apps"] cho việc quét.
func (s *Server) vulnApps(ctx context.Context) ([]vulnscan.App, error) {
	l, err := s.apps.ListAll(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make([]vulnscan.App, 0, len(l.Apps))
	for _, a := range l.Apps {
		img, _ := a.Get("image")
		iid, _ := a.Get("image_id")
		is, _ := img.(string)
		ids, _ := iid.(string)
		out = append(out, vulnscan.App{Name: a.Name, Title: a.Title, Image: is, ImageID: ids})
	}
	return out, nil
}

// vulnJob = vulnscan.configure(scheduler): lịch quét theo Cài đặt → Quét lỗ hổng.
func (s *Server) vulnJob() {
	s.sched.Remove("vuln_scan")
	cfg := s.vuln.Settings()
	en, _ := cfg.Get("enabled")
	sc, _ := cfg.Get("schedule")
	if !pyx.Truthy(en) || sc == "manual" {
		return
	}
	tv, _ := cfg.Get("time")
	h, m, ok := hhmm(pyx.Str(tv))
	if !ok {
		slog.Error("vuln_scan: bad time", "time", tv)
		return
	}
	trig := sched.Cron{Hour: h, Minute: m, Weekday: -1}
	if sc == "weekly" {
		wd, _ := cfg.Get("weekday")
		n, ok := pyx.Int(wd)
		if !ok || n < 0 || n > 6 {
			slog.Error("vuln_scan: bad weekday", "weekday", wd)
			return
		}
		trig.Weekday = int(n)
	}
	s.sched.Add("vuln_scan", trig, time.Time{}, s.vuln.RunScheduled)
}

func hhmm(x string) (int, int, bool) {
	if len(x) != 5 || x[2] != ':' {
		return 0, 0, false
	}
	h, e1 := strconv.Atoi(x[:2])
	m, e2 := strconv.Atoi(x[3:])
	return h, m, e1 == nil && e2 == nil && h >= 0 && h < 24 && m >= 0 && m < 60
}

// GET /api/vulns: cài đặt, Trivy, trạng thái, kết quả mọi app (mọi vai trò xem được).
func (s *Server) apiVulns(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	sum, err := s.vuln.Summary()
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, sum)
}

// GET /api/vulns/{container_name}
func (s *Server) apiVulnDetail(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	res, err := s.vuln.Result(r.PathValue("container_name"))
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if res == nil {
		errorJSON(w, 404, "Not scanned yet")
		return
	}
	writeJSON(w, 200, res)
}

// POST /api/vulns/scan {name?, force?}
func (s *Server) apiVulnScan(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, vulnScanSpec)
	if !ok {
		return
	}
	if !s.vuln.Installed() {
		errorJSON(w, 409, "Trivy is not installed — an administrator can install it in Settings → Vulnerability Scan")
		return
	}
	if s.vuln.Running() {
		writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "busy", Val: true}, {Key: "state", Val: s.vuln.State()}})
		return
	}
	name := b.str("name")
	var names []string
	target := "*"
	if name != "" {
		names, target = []string{name}, name
	}
	s.audit(r, user.Str("username"), "vuln_scan", target, "", true)
	s.vuln.ScanInBackground(names, b.boolean("force"))
	time.Sleep(200 * time.Millisecond)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "state", Val: s.vuln.State()}})
}

// POST /api/vulns/accept {name, accept?}: chấp nhận / bỏ chấp nhận mọi lỗi hiện có của 1 app.
func (s *Server) apiVulnAccept(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, vulnAcceptSpec)
	if !ok {
		return
	}
	name, who := b.str("name"), user.Str("username")
	var res jsonx.Ordered
	var err error
	action := "vuln_accept"
	if b.boolean("accept") {
		res, err = s.vuln.Accept(name, who)
	} else {
		action = "vuln_unaccept"
		res, err = s.vuln.Unaccept(name)
	}
	if errors.Is(err, vulnscan.ErrNotScanned) {
		errorJSON(w, 404, "Not scanned yet")
		return
	}
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	s.audit(r, who, action, name, "", true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "result", Val: res}})
}

// POST /api/vulns/settings (Quản trị)
func (s *Server) apiVulnSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, vulnSettingsSpec)
	if !ok {
		return
	}
	var p vulnscan.Patch
	boolp := func(k string) *bool {
		if v, ok := b[k].(bool); ok {
			return &v
		}
		return nil
	}
	strp := func(k string) *string {
		if v, ok := b[k].(string); ok {
			return &v
		}
		return nil
	}
	p.Enabled, p.AfterUpdate, p.FixableOnly, p.CardBadge = boolp("enabled"), boolp("after_update"), boolp("fixable_only"), boolp("card_badge")
	p.Schedule, p.Time = strp("schedule"), strp("time")
	if v, ok := b["weekday"].(int64); ok {
		p.Weekday = &v
	}
	if b["severities"] != nil {
		p.HasSeverities = true
		p.Severities = strList(b["severities"])
	}
	cfg, err := s.vuln.SaveSettings(p)
	var ns vulnscan.ErrNoSeverity
	if errors.As(err, &ns) {
		errorJSON(w, 400, ns.Error())
		return
	}
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	s.configureJobs()
	state := "off"
	if en, _ := cfg.Get("enabled"); pyx.Truthy(en) {
		state = "on"
	}
	s.audit(r, user.Str("username"), "vuln_settings", state, "", true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "settings", Val: cfg}})
}

// POST /api/vulns/install (Quản trị): cài / cập nhật Trivy trong nền.
func (s *Server) apiVulnInstall(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if s.vuln.Installing() {
		writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "state", Val: s.vuln.State()}})
		return
	}
	s.audit(r, user.Str("username"), "vuln_install", s.vuln.Arch(), "", true)
	go s.vuln.Install(context.Background())
	time.Sleep(200 * time.Millisecond)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "state", Val: s.vuln.State()}})
}

// POST /api/vulns/uninstall (Quản trị)
func (s *Server) apiVulnUninstall(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if s.vuln.Running() || s.vuln.Installing() {
		errorJSON(w, 409, "A scan or installation is running")
		return
	}
	if err := s.vuln.Uninstall(); err != nil {
		writeHTTPError(w, err)
		return
	}
	s.audit(r, user.Str("username"), "vuln_uninstall", "", "", true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}})
}

// GET /api/system/caches: số mục / dung lượng các bộ đệm trên máy chủ (Quản trị).
func (s *Server) apiCaches(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	out, err := s.db.CacheStats()
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, append(out, jsonx.KV{Key: "sso", Val: jsonx.Ordered{{Key: "count", Val: s.oidc.CacheSize()}}}))
}

// POST /api/system/caches/clear {kind: http|updates|resources|sso}
func (s *Server) apiCachesClear(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, cacheClearSpec)
	if !ok {
		return
	}
	kind := b.str("kind")
	var n int64
	var err error
	switch kind {
	case "http":
		n = int64(s.net.ClearCache())
	case "updates": // changelog / ghi chú đã lưu + bộ đệm mạng -> lần kiểm tra kế tiếp lấy mới hoàn toàn
		n, err = s.db.ClearUpdateNotes()
		s.net.ClearCache()
	case "resources":
		n, err = s.db.ClearResourceSamples()
	case "sso":
		n = int64(s.oidc.CacheSize())
		s.oidc.ClearCache()
	default:
		errorJSON(w, 400, "Unknown cache")
		return
	}
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	s.audit(r, user.Str("username"), "cache_clear", kind, strconv.FormatInt(n, 10), true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "kind", Val: kind}, {Key: "cleared", Val: n}})
}
