// Package httpapi = các route HTTP của app/main.py (chia theo nhóm, mỗi file ≤ ~600 dòng — PLAN.md mục 3.3).
// Mọi đường dẫn, mã trạng thái, tên trường JSON và câu lỗi (`detail`) phải giống bản Python.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/boystyle2010/appmanager-pro/go/internal/compose"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/backup"
	"github.com/boystyle2010/appmanager-pro/go/internal/cfgbak"
	"github.com/boystyle2010/appmanager-pro/go/internal/config"
	"github.com/boystyle2010/appmanager-pro/go/internal/datasetup"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/homeos"
	"github.com/boystyle2010/appmanager-pro/go/internal/i18n"
	"github.com/boystyle2010/appmanager-pro/go/internal/jinja"
	"github.com/boystyle2010/appmanager-pro/go/internal/jobs"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
	"github.com/boystyle2010/appmanager-pro/go/internal/notify"
	"github.com/boystyle2010/appmanager-pro/go/internal/oidc"
	"github.com/boystyle2010/appmanager-pro/go/internal/registry"
	"github.com/boystyle2010/appmanager-pro/go/internal/sched"
	"github.com/boystyle2010/appmanager-pro/go/internal/servers"
	"github.com/boystyle2010/appmanager-pro/go/internal/snapshot"
	"github.com/boystyle2010/appmanager-pro/go/internal/tokens"
	"github.com/boystyle2010/appmanager-pro/go/internal/updater"
	"github.com/boystyle2010/appmanager-pro/go/internal/vulnscan"
	"github.com/boystyle2010/appmanager-pro/go/internal/webpush"
)

// Server giữ mọi thứ các handler cần.
type Server struct {
	recovered  bool // đã phục hồi container bị cắt ngang xong một lượt kể từ khi khởi động
	applyState compose.ApplyState
	cfg        *config.Config
	db         *db.DB
	tpl        *jinja.Env
	langs      *i18n.Store
	proxies    *auth.Proxies
	static     *staticFiles
	BuildID    string
	mux        *http.ServeMux
	ws         *http.ServeMux // route WebSocket (ws.go)
	csp        string
	auth       *auth.Service
	tokens     *tokens.Store
	fwd        *forwardedTrusted
	docker     *docker.Client
	apps       *apps.Service
	net        *netx.Net
	checker    *registry.Checker
	// CheckRunning = is_check_running() (kiểm tra bản mới đang chạy) — gắn ở bước 2.2.
	CheckRunning func() bool
	sched        *sched.Scheduler
	// UpdateApp = update_app_stream(name, mode) cho tự cập nhật theo lịch — gắn ở bước 4.2 / 4.4.
	UpdateApp func(ctx context.Context, name, mode string)
	// AutoPrune: thay run_auto_prune_job (dọn SSD theo lịch) trong test; nil = autoPrune thật.
	AutoPrune func(ctx context.Context)
	notify    *notify.Notifier
	webpush   *webpush.Store
	oidc      *oidc.Service
	cfgbak    *cfgbak.Service
	homeos    *homeos.Link
	servers   *servers.Service
	jobs      *jobs.Store
	vuln      *vulnscan.Service
	data      *datasetup.Service
	backup    *backup.Service
	snap      *snapshot.Store
	upd       *updater.Service
	// recovery khác rỗng: khoá không dùng được. Chỉ /secret-recovery được khôi phục .ampbak.
	recovery  string
	life      context.Context
	recoverMu sync.Mutex
	startOnce sync.Once
}

// New dựng máy chủ HTTP.
func New(cfg *config.Config, d *db.DB) (*Server, error) {
	s := &Server{cfg: cfg, db: d, mux: http.NewServeMux()}
	s.proxies = auth.NewProxies(cfg.TrustedProxies, cfg.TrustCFIP, cfg.AllowedOrigins)
	s.langs = i18n.New(cfg.WebDir + "/static/i18n")
	s.BuildID = computeBuildID(cfg.Version, cfg.WebDir)
	s.tpl = jinja.NewEnv(cfg.WebDir + "/templates")
	s.tpl.Globals["build"] = s.BuildID
	s.tpl.Globals["languages"] = jinja.Func(func([]any, map[string]any) (any, error) { return s.langs.LanguagesValue(), nil })
	// Nạp sẵn template: lỗi cú pháp lộ ra lúc khởi động chứ không phải lúc người dùng mở trang
	for _, name := range []string{"index.html", "auth.html", "api_docs.html"} {
		if _, err := s.tpl.Get(name); err != nil {
			return nil, err
		}
	}
	s.static = newStaticFiles(cfg.WebDir+"/static", cfg.AssetsDir, s.BuildID)
	s.csp = buildCSP(cfg.EmbedOrigins)
	s.auth = auth.New(d, s.proxies)
	s.tokens = tokens.New(d)
	s.docker = docker.New()
	s.apps = apps.New(d, s.docker, cfg.CasaOSAppsDir, cfg.AppDataDir, cfg.Version)
	s.net = netx.New(d, cfg.DataDir)
	if err := s.net.ApplyDockerLogins(); err != nil { // tài khoản registry cho docker pull / compose pull
		slog.Warn("apply docker logins", "err", err)
	}
	s.checker = registry.New(d, s.net, s.apps)
	s.CheckRunning = s.checker.IsCheckRunning
	s.sched = sched.New()
	s.notify = notify.New(d, s.net, s.langs, s.docker, cfg.AppDataDir, cfg.DataDir)
	db.HistoryHook = s.notify.OnHistory
	s.webpush = webpush.New(d, s.net)
	s.oidc = oidc.New(d, s.net)
	s.cfgbak = cfgbak.New(d, cfg.DataDir)
	s.homeos = homeos.New(d)
	s.servers = servers.New(d, s.net)
	s.servers.Notify = func(ev, title, body string, data jsonx.Ordered) { s.notify.Notify(ev, title, body, data) }
	s.servers.Tr = s.notify.Tr
	s.jobs = jobs.New()
	s.vuln = vulnscan.New(d, s.docker, cfg.DataDir)
	s.data = datasetup.New(s.docker, cfg.AppDataDir)
	s.backup = backup.New(cfg.DataDir, cfg.AppDataDir, s.docker)
	s.backup.ComposeCmd = s.apps.ComposeCmd
	s.backup.ComposeFiles = s.apps.ComposeFiles
	s.backup.Lookup = func(ctx context.Context, name string) (string, string, bool, error) {
		app, err := s.apps.ByName(ctx, name)
		if err != nil || app == nil {
			return "", "", false, err
		}
		return app.ComposePath, app.Str("manage"), true, nil
	}
	s.data.Compose = func(ctx context.Context, name string) string {
		if app, err := s.apps.ByName(ctx, name); err == nil && app != nil {
			return app.ComposePath
		}
		return ""
	}
	s.backup.RunRestore = s.backup.RestoreRun
	s.snap = snapshot.New(cfg.DataDir)
	s.upd = updater.New(d, s.docker, s.apps, s.backup, s.snap, cfg.DataDir)
	s.upd.Refresh = func(ctx context.Context, name string) { s.checker.CheckOne(ctx, name) }
	s.UpdateApp = s.updateOne
	s.wireSelfUpdate()
	s.notify.Busy = updater.Busy
	s.vuln.Apps = s.vulnApps
	s.vuln.Notify = func(ev, title, body string, data jsonx.Ordered) { s.notify.Notify(ev, title, body, data) }
	s.vuln.Tr = s.notify.Tr
	s.notify.AfterUpdate = s.vuln.AfterUpdate
	s.checker.OnChecked = s.onChecked
	fwd, ok := os.LookupEnv("FORWARDED_ALLOW_IPS")
	if !ok {
		fwd = "127.0.0.1,::1"
	}
	s.fwd = newForwardedTrusted(fwd)
	s.routes()
	s.notifyRoutes()
	s.webpushRoutes()
	s.ssoRoutes()
	s.configRoutes()
	s.serverRoutes()
	s.vulnRoutes()
	s.setupDataRoutes(s.mux)
	s.backupRoutes(s.mux)
	s.wsRoutes()
	return s, nil
}

func (s *Server) routes() {
	m := s.mux
	// Trang + file tĩnh (pages.go, static.go)
	m.HandleFunc("GET /{$}", s.dashboardPage)
	m.HandleFunc("GET /login", s.loginPage)
	m.HandleFunc("GET /secret-recovery", s.secretRecoveryPage)
	m.HandleFunc("GET /sw.js", s.serviceWorker)
	m.HandleFunc("GET /manifest.json", s.manifest)
	m.Handle("GET /static/", s.static.handler("/static/", s.static.staticDir))
	m.Handle("GET /assets/", s.static.handler("/assets/", s.static.assetsDir))
	// Đăng nhập (auth_login.go)
	m.HandleFunc("POST /api/auth/setup", s.apiSetup)
	m.HandleFunc("POST /api/auth/login", s.apiLogin)
	m.HandleFunc("POST /api/secret-recovery", s.apiSecretRecovery)
	m.HandleFunc("POST /api/auth/logout", s.apiLogout)
	m.HandleFunc("GET /api/auth/me", s.apiMe)
	m.HandleFunc("GET /api/auth/security", s.apiSecurity)
	m.HandleFunc("POST /api/auth/2fa/setup", s.api2FASetup)
	m.HandleFunc("POST /api/auth/2fa/enable", s.api2FAEnable)
	m.HandleFunc("POST /api/auth/2fa/disable", s.api2FADisable)
	m.HandleFunc("POST /api/auth/2fa/backup-codes", s.api2FABackupCodes)
	m.HandleFunc("POST /api/auth/password", s.apiChangePassword)
	m.HandleFunc("GET /api/audit", s.apiAudit)
	m.HandleFunc("GET /api/users", s.apiUsers)
	m.HandleFunc("POST /api/users", s.apiUserSave)
	m.HandleFunc("POST /api/users/delete", s.apiUserDelete)
	// API Token + health (auth_tokens.go)
	m.HandleFunc("GET /api/tokens", s.apiTokensList)
	m.HandleFunc("POST /api/tokens", s.apiTokensCreate)
	m.HandleFunc("POST /api/tokens/delete", s.apiTokensDelete)
	m.HandleFunc("GET /api/health", s.apiHealth)
	m.HandleFunc("GET /api/about", s.apiAbout)
	// Tài liệu API (docs_api.go)
	m.HandleFunc("GET /openapi.json", s.openapiHandler)
	m.HandleFunc("GET /docs", s.apiDocsPage)
	// App (apps.go)
	m.HandleFunc("GET /api/apps", s.apiApps)
	m.HandleFunc("POST /api/apps/{container_name}/update", s.apiUpdateJob)
	m.HandleFunc("POST /api/update-all", s.apiUpdateAll)
	m.HandleFunc("POST /api/update-all/excluded", s.apiUpdateAllExcluded)
	m.HandleFunc("POST /api/apps/{container_id}/{action}", s.apiAppAction)
	m.HandleFunc("GET /api/backups", s.apiBackups)
	// Kiểm tra bản mới / phiên bản (apps_check.go)
	m.HandleFunc("POST /api/updates/check", s.apiCheckUpdates)
	m.HandleFunc("POST /api/apps/{container_name}/check", s.apiCheckOne)
	m.HandleFunc("GET /api/apps/{container_name}/details", s.apiAppDetails)
	m.HandleFunc("GET /api/apps/{container_name}/channel-preview", s.apiChannelPreview)
	m.HandleFunc("GET /api/apps/{container_name}/versions", s.apiAppVersions)
	m.HandleFunc("POST /api/apps/{container_name}/prefs", s.apiSaveAppPrefs)
	m.HandleFunc("GET /api/image-tags", s.apiImageTags)
	// Giới hạn API + tài khoản registry (system_net.go)
	m.HandleFunc("GET /api/system/api-status", s.apiNetStatus)
	m.HandleFunc("POST /api/system/api-status/resume", s.apiNetResume)
	m.HandleFunc("POST /api/system/api-cache/clear", s.apiNetCacheClear)
	m.HandleFunc("POST /api/system/registry-logins", s.apiRegistryLoginSave)
	m.HandleFunc("POST /api/system/registry-logins/delete", s.apiRegistryLoginDelete)
	// Cài đặt chung + Lịch sử (settings_api.go)
	m.HandleFunc("GET /api/settings", s.apiGetSettings)
	m.HandleFunc("POST /api/settings", s.apiSaveSettings)
	m.HandleFunc("GET /api/history/{history_id}/log", s.apiUpdateLog)
	// Log, lịch sử tài nguyên, dung lượng (logs_system.go)
	m.HandleFunc("GET /api/apps/{container_name}/logs", s.apiAppLogs)
	m.HandleFunc("GET /api/apps/{container_name}/logs/download", s.apiAppLogsDownload)
	m.HandleFunc("GET /api/system/history", s.apiResourceHistory)
	m.HandleFunc("GET /api/system/storage", s.apiSystemStorage)
	m.HandleFunc("POST /api/system/prune", s.apiSystemPrune)
	m.HandleFunc("POST /api/compose/lint", s.apiComposeLint)
	s.composeRoutes(m)
	m.HandleFunc("/", s.notFoundOrMethod)
}

// ServeHTTP = middleware security_headers của bản Python + định tuyến.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("panic in handler", "path", r.URL.Path, "err", rec)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		}
	}()
	hw := &headerWriter{ResponseWriter: w, s: s, api: strings.HasPrefix(r.URL.Path, "/api/")}
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		if hw.api && !s.proxies.OriginAllowed(r) {
			writeJSON(hw, http.StatusForbidden, map[string]any{"detail": "Cross-site request blocked"})
			return
		}
	}
	if isWebSocket(r) {
		if _, pattern := s.ws.Handler(r); pattern != "" {
			s.ws.ServeHTTP(hw, r)
			return
		}
	}
	if s.blockedWhileRecovering(hw, r) {
		return
	}
	s.mux.ServeHTTP(hw, r)
}

// headerWriter thêm header bảo mật lúc ghi mã trạng thái, KHÔNG ghi đè header handler đã đặt (setdefault như Python).
type headerWriter struct {
	http.ResponseWriter
	s           *Server
	api         bool
	wroteHeader bool
}

func setDefault(h http.Header, k, v string) {
	if h.Get(k) == "" {
		h.Set(k, v)
	}
}

func (w *headerWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	h := w.Header()
	setDefault(h, "X-Content-Type-Options", "nosniff")
	if len(w.s.cfg.EmbedOrigins) == 0 { // X-Frame-Options không có danh sách nguồn → khi cho nhúng chỉ dùng CSP frame-ancestors
		setDefault(h, "X-Frame-Options", "SAMEORIGIN")
	}
	setDefault(h, "Referrer-Policy", "same-origin")
	setDefault(h, "Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	if strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		setDefault(h, "Content-Security-Policy", w.s.csp)
		setDefault(h, "Cache-Control", "no-cache") // Safari không giữ giao diện cũ sau khi AppManager cập nhật
	}
	if w.api {
		setDefault(h, "Cache-Control", "no-store")
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *headerWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", http.DetectContentType(b))
		}
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// Flush cho luồng (log, tải về) đi qua được.
func (w *headerWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap cho http.ResponseController (WebSocket hijack…).
func (w *headerWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func buildCSP(embed []string) string {
	fa := strings.Join(append([]string{"'self'"}, embed...), " ")
	// unsafe-inline / unsafe-eval: template có script nhúng và Alpine biên dịch biểu thức bằng new Function.
	// connect-src chỉ 'self' (WebSocket cùng origin). img-src không còn "*".
	return "default-src 'self'; " +
		"script-src 'self' 'unsafe-inline' 'unsafe-eval' https://cdn.jsdelivr.net; " +
		"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; " +
		"font-src 'self' data: https://fonts.gstatic.com; " +
		"img-src 'self' data: blob: http: https:; " +
		"connect-src 'self'; " +
		"frame-src 'self'; worker-src 'none'; " +
		"frame-ancestors " + fa + "; base-uri 'self'; form-action 'self'; object-src 'none'"
}

// writeJSON giống JSONResponse của Starlette: UTF-8 (không \u), không escape < > &, gọn (không khoảng trắng).
func writeJSON(w http.ResponseWriter, code int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		slog.Error("json encode", "err", err)
		code, buf = http.StatusInternalServerError, *bytes.NewBufferString(`{"detail":"Internal Server Error"}` + "\n")
	}
	b := unescapeLineSep(bytes.TrimRight(buf.Bytes(), "\n"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", itoa(len(b)))
	w.WriteHeader(code)
	w.Write(b)
}

// unescapeLineSep: encoding/json luôn viết U+2028 / U+2029 thành \u2028 / \u2029,
// json.dumps(ensure_ascii=False) của Starlette để nguyên ký tự → trả lại ký tự thật.
// Duyệt theo cặp escape để không đụng chuỗi "\\u2028" (dấu \ thật + chữ u2028).
func unescapeLineSep(b []byte) []byte {
	if !bytes.Contains(b, []byte(`\u202`)) {
		return b
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' || i+1 >= len(b) {
			out = append(out, b[i])
			continue
		}
		if b[i+1] == 'u' && i+5 < len(b) && string(b[i+2:i+5]) == "202" && (b[i+5] == '8' || b[i+5] == '9') {
			if b[i+5] == '8' {
				out = append(out, "\u2028"...)
			} else {
				out = append(out, "\u2029"...)
			}
			i += 5
			continue
		}
		out = append(out, b[i], b[i+1])
		i++
	}
	return out
}

// errorJSON = HTTPException(status_code, detail).
func errorJSON(w http.ResponseWriter, code int, detail string) {
	writeJSON(w, code, map[string]any{"detail": detail})
}

// notFoundOrMethod: đường dẫn không có → 404 {"detail":"Not Found"}; có nhưng sai phương thức → 405 như FastAPI.
func (s *Server) notFoundOrMethod(w http.ResponseWriter, r *http.Request) {
	var allow []string
	for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		if m == r.Method {
			continue
		}
		probe := r.Clone(r.Context())
		probe.Method = m
		if _, pattern := s.mux.Handler(probe); pattern != "" && pattern != "/" {
			allow = append(allow, m)
		}
	}
	if len(allow) > 0 {
		if contains(allow, "GET") {
			allow = append(allow, "HEAD")
		}
		w.Header().Set("Allow", strings.Join(allow, ", "))
		errorJSON(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	errorJSON(w, http.StatusNotFound, "Not Found")
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// query = r.URL.Query() lấy GIÁ TRỊ CUỐI khi tham số lặp lại (như request.query_params của Starlette).
func query(r *http.Request, key string) string {
	vs := r.URL.Query()[key]
	if len(vs) == 0 {
		return ""
	}
	return vs[len(vs)-1]
}
