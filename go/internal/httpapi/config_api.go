package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/cfgbak"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/notify"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// Sao lưu / khôi phục cấu hình AppManager (.ampbak) — chỉ Quản trị đăng nhập web (Token: _NEVER).

var cfgExportSpec = []fieldSpec{{name: "password", kind: kStr, required: true}, {name: "sections", kind: kStrList, nullable: true}}
var cfgFileSpec = []fieldSpec{{name: "data", kind: kStr, required: true}, {name: "password", kind: kStr, required: true},
	{name: "sections", kind: kStrList, nullable: true}}

func (s *Server) configRoutes() {
	m := s.mux
	m.HandleFunc("GET /api/config/sections", s.apiConfigSections)
	m.HandleFunc("POST /api/config/export", s.apiConfigExport)
	m.HandleFunc("POST /api/config/inspect", s.apiConfigInspect)
	m.HandleFunc("POST /api/config/restore", s.apiConfigRestore)
	m.HandleFunc("GET /api/config/safety/{name}", s.apiConfigSafety)
	m.HandleFunc("GET /api/config/diagnostics", s.apiConfigDiagnostics)
}

// cfgFail: ConfigError → 400 {"detail"}; lỗi khác → 500.
func cfgFail(w http.ResponseWriter, err error) bool {
	var ce *cfgbak.Error
	if errors.As(err, &ce) {
		errorJSON(w, 400, ce.Msg)
		return true
	}
	writeHTTPError(w, err)
	return false
}

func anySlice(l []string) []any {
	out := make([]any, len(l))
	for i, x := range l {
		out[i] = x
	}
	return out
}

// GET /api/config/sections: các phần + tóm tắt cấu hình hiện tại + bản tự lưu.
func (s *Server) apiConfigSections(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	cur, err := s.cfgbak.Collect(nil)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	last, _ := strconv.ParseInt(s.db.GetSetting("config_last_export", ""), 10, 64)
	writeJSON(w, 200, jsonx.Ordered{{Key: "sections", Val: anySlice(cfgbak.Sections)}, {Key: "current", Val: cfgbak.Summary(cur)},
		{Key: "safety", Val: s.cfgbak.SafetyFiles()}, {Key: "sealed", Val: s.db.SecretsSealed()}, {Key: "last_export", Val: last}})
}

// POST /api/config/export {password, sections?}
func (s *Server) apiConfigExport(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, cfgExportSpec)
	if !ok {
		return
	}
	data, err := s.cfgbak.Collect(strList(b["sections"]))
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	text, err := s.cfgbak.Encrypt(data, b.str("password"), s.cfg.Version)
	if err != nil {
		cfgFail(w, err)
		return
	}
	keys := make([]string, len(data))
	for i, kv := range data {
		keys[i] = kv.Key
	}
	if len(keys) == len(cfgbak.Sections) { // chỉ bản đủ mọi phần mới tắt lời nhắc 30 ngày
		_ = s.db.SetSetting("config_last_export", strconv.FormatInt(time.Now().Unix(), 10))
	}
	s.audit(r, user.Str("username"), "config_export", "", strings.Join(keys, ", "), true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "filename", Val: s.cfgbak.Filename()}, {Key: "data", Val: text}, {Key: "sections", Val: anySlice(keys)}})
}

// openConfigFile mở file .ampbak. Sai mật khẩu bị giới hạn như đăng nhập, đếm riêng (không khoá luôn trang đăng nhập).
func (s *Server) openConfigFile(r *http.Request, b body) (jsonx.Ordered, jsonx.Ordered, error) {
	key := "config:" + s.proxies.ClientIP(r)
	rem, unlock := s.auth.LockIP(key)
	defer unlock()
	if rem > 0 {
		return nil, nil, auth.Errf(429, fmt.Sprintf("Too many failed attempts. Try again in %d minute(s).", (rem+59)/60))
	}
	header, data, err := cfgbak.Decrypt(b.str("data"), b.str("password"))
	if errors.Is(err, cfgbak.ErrWrongPassword) {
		s.auth.RecordFailedAttempt(key)
	} else if err == nil {
		s.auth.ClearFailedAttempts(key)
	}
	return header, data, err
}

// POST /api/config/inspect {data, password}: giải mã + tóm tắt, không đổi gì.
func (s *Server) apiConfigInspect(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, cfgFileSpec)
	if !ok {
		return
	}
	header, data, err := s.openConfigFile(r, b)
	if err != nil {
		cfgFail(w, err)
		return
	}
	h := jsonx.Ordered{}
	for _, k := range []string{"app_version", "created", "host", "sections"} {
		v, _ := header.Get(k)
		h = append(h, jsonx.KV{Key: k, Val: v})
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "header", Val: h}, {Key: "summary", Val: cfgbak.Summary(data)},
		{Key: "secrets", Val: cfgbak.SecretCount(data, notify.SecretFields)}})
}

// POST /api/config/restore {data, password, sections}
func (s *Server) apiConfigRestore(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, cfgFileSpec)
	if !ok {
		return
	}
	uname := user.Str("username")
	_, data, err := s.openConfigFile(r, b)
	var res jsonx.Ordered
	if err == nil {
		res, err = s.cfgbak.Restore(data, strList(b["sections"]), b.str("password"), s.cfg.Version)
	}
	if err != nil {
		var ce *cfgbak.Error
		if errors.As(err, &ce) {
			s.audit(r, uname, "config_restore", "", pyx.Cut(ce.Msg, 200), false)
		}
		cfgFail(w, err)
		return
	}
	// Áp dụng ngay: tài khoản registry cho Docker, lịch chạy, bộ đệm SSO
	_ = s.net.ApplyDockerLogins()
	s.configureJobs()
	s.oidc.ClearCache()
	restored, _ := res.Get("restored")
	var parts []string
	for _, kv := range restored.(jsonx.Ordered) {
		parts = append(parts, kv.Key+": "+pyx.Str(kv.Val))
	}
	s.audit(r, uname, "config_restore", "", strings.Join(parts, ", "), true)
	still := false
	if c, err := r.Cookie(auth.CookieName); err == nil {
		still = s.auth.SessionUser(c.Value) != nil
	}
	writeJSON(w, 200, append(res, jsonx.KV{Key: "signed_out", Val: !still}))
}

// GET /api/config/safety/{name}: tải bản tự lưu trước khi khôi phục.
func (s *Server) apiConfigSafety(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	p, err := s.cfgbak.SafetyPath(r.PathValue("name"))
	if err != nil {
		errorJSON(w, 404, err.Error())
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	name := p[strings.LastIndex(p, "/")+1:]
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.WriteHeader(200)
	_, _ = w.Write(raw)
}
