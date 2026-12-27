package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/oidc"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// ---- Đăng nhập một lần SSO / OIDC (app/main.py mục 0.23)

const oidcCookie = "amp_oidc"

var ssoSpec = []fieldSpec{
	{name: "enabled", kind: kBool, nullable: true}, {name: "label", kind: kStr, nullable: true},
	{name: "issuer", kind: kStr, nullable: true}, {name: "client_id", kind: kStr, nullable: true},
	{name: "client_secret", kind: kStr, nullable: true}, {name: "scopes", kind: kStr, nullable: true},
	{name: "username_claim", kind: kStr, nullable: true}, {name: "groups_claim", kind: kStr, nullable: true},
	{name: "admin_groups", kind: kStr, nullable: true}, {name: "operator_groups", kind: kStr, nullable: true},
	{name: "viewer_groups", kind: kStr, nullable: true}, {name: "default_role", kind: kStr, nullable: true},
	{name: "auto_create", kind: kBool, nullable: true}, {name: "link_existing", kind: kBool, nullable: true},
	{name: "verify_tls", kind: kBool, nullable: true}, {name: "public_url", kind: kStr, nullable: true},
}

func (s *Server) ssoRoutes() {
	m := s.mux
	m.HandleFunc("GET /api/auth/oidc/status", s.apiOIDCStatus)
	m.HandleFunc("GET /api/auth/oidc/login", s.apiOIDCLogin)
	m.HandleFunc("GET /api/auth/oidc/callback", s.apiOIDCCallback)
	m.HandleFunc("GET /api/sso", s.apiSSOGet)
	m.HandleFunc("POST /api/sso", s.apiSSOSave)
	m.HandleFunc("POST /api/sso/test", s.apiSSOTest)
	m.HandleFunc("GET /api/auth/homeos", s.apiHomeOSSignin)
	m.HandleFunc("GET /api/homeos-link", s.apiHomeOSLinkGet)
	m.HandleFunc("POST /api/homeos-link", s.apiHomeOSLinkSave)
	m.HandleFunc("POST /api/homeos-link/secret", s.apiHomeOSLinkSecret)
}

// baseURL = _base_url(): địa chỉ AppManager như trình duyệt thấy.
func baseURL(r *http.Request) string {
	proto := "http"
	if auth.IsHTTPS(r) {
		proto = "https"
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	host, _, _ = strings.Cut(host, ",")
	return proto + "://" + pyx.Strip(host)
}

// seeOther = RedirectResponse(url, 303): Starlette quote() địa chỉ với bộ ký tự an toàn của nó.
func seeOther(w http.ResponseWriter, url string) {
	w.Header().Set("Location", pyx.Quote(url, ":/%#?=@[]!$&'()*+,;", false))
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusSeeOther)
}

func deleteOIDCCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: "", Path: "/api/auth/oidc", MaxAge: -1, Expires: time.Unix(0, 0),
		SameSite: http.SameSiteLaxMode})
}

// ssoFail = _sso_fail(): nhật ký + về trang đăng nhập kèm lỗi. Không tính vào khoá IP.
func (s *Server) ssoFail(w http.ResponseWriter, r *http.Request, msg, username string) {
	s.audit(r, username, "login_failed", "", pyx.Cut("SSO: "+msg, 300), false)
	deleteOIDCCookie(w)
	seeOther(w, "/login?sso_error="+pyx.Quote(pyx.Cut(msg, 300), "/", false))
}

func oidcMsg(err error) string {
	if e, ok := err.(*oidc.Error); ok {
		return e.Msg
	}
	return err.Error()
}

// GET /api/auth/oidc/status — công khai: có hiện nút SSO không.
func (s *Server) apiOIDCStatus(w http.ResponseWriter, _ *http.Request) {
	c := s.oidc.Config()
	g := func(k string) any { v, _ := c.Get(k); return v }
	on := pyx.Truthy(g("enabled")) && pyx.Truthy(g("issuer")) && pyx.Truthy(g("client_id"))
	label := g("label")
	if !pyx.Truthy(label) {
		label = "SSO"
	}
	provider := ""
	if on {
		provider = oidc.ProviderKind(c)
	}
	signup := on && pyx.Truthy(g("auto_create")) && (!jsonEqStr(g("default_role"), "none") || pyx.Truthy(g("admin_groups")) ||
		pyx.Truthy(g("operator_groups")) || pyx.Truthy(g("viewer_groups")))
	writeJSON(w, 200, jsonx.Ordered{{Key: "enabled", Val: on}, {Key: "label", Val: label}, {Key: "provider", Val: provider},
		{Key: "signup", Val: signup}})
}

func jsonEqStr(v any, s string) bool {
	x, ok := v.(string)
	return ok && x == s
}

// GET /api/auth/oidc/login?remember=1
func (s *Server) apiOIDCLogin(w http.ResponseWriter, r *http.Request) {
	remember, _, ok := queryInt(w, r, "remember", 1)
	if !ok {
		return
	}
	url, cookie, err := s.oidc.Start(r.Context(), baseURL(r), remember != 0)
	if err != nil {
		if _, isO := err.(*oidc.Error); !isO {
			writeHTTPError(w, err)
			return
		}
		s.ssoFail(w, r, oidcMsg(err), "")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: cookie, MaxAge: oidc.StateMaxAge, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: auth.IsHTTPS(r), Path: "/api/auth/oidc"})
	seeOther(w, url)
}

// GET /api/auth/oidc/callback
func (s *Server) apiOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if e := query(r, "error"); e != "" {
		d := query(r, "error_description")
		if d == "" {
			d = e
		}
		s.ssoFail(w, r, "The provider refused: "+d, "")
		return
	}
	ip := s.proxies.ClientIP(r)
	if s.auth.IPLocked(ip) > 0 {
		s.ssoFail(w, r, "Too many failed attempts from this address; try again later", "")
		return
	}
	var ck string
	if c, err := r.Cookie(oidcCookie); err == nil {
		ck = c.Value
	}
	info, err := s.oidc.Finish(r.Context(), query(r, "code"), query(r, "state"), ck)
	if err != nil {
		if _, isO := err.(*oidc.Error); !isO {
			writeHTTPError(w, err)
			return
		}
		s.ssoFail(w, r, oidcMsg(err), "") // không tính vào khoá IP (lỗi cấu hình / nhà cung cấp)
		return
	}
	cfg := s.oidc.Config()
	cv := func(k string) any { v, _ := cfg.Get(k); return v }
	who := info.Username
	if who == "" {
		who = info.Email
	}
	if who == "" {
		who = info.SubKey
	}
	if info.Role == "none" {
		gs := strings.Join(info.Groups, ", ")
		if gs == "" {
			gs = "none"
		}
		s.ssoFail(w, r, fmt.Sprintf("%s is not in a group allowed to use AppManager (groups: %s). Ask an administrator.", who, gs), who)
		return
	}
	u, err := s.db.UserByOIDCSub(info.SubKey)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if u == nil {
		raw := info.Username
		if raw == "" {
			raw, _, _ = strings.Cut(info.Email, "@")
		}
		name := oidc.SafeUsername(raw)
		existing, err := s.db.UserByName(name)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		local := existing != nil && orLocal(existing) != "oidc"
		switch {
		case local && !pyx.Truthy(existing["oidc_sub"]) && pyx.Truthy(cv("link_existing")):
			en := existing.Str("username")
			_ = s.db.UpdateUserFields(en, db.Field{Col: "oidc_sub", Val: info.SubKey}, db.Field{Col: "email", Val: info.Email})
			s.audit(r, en, "sso_linked", en, info.SubKey, true)
			u, _ = s.db.UserByName(en)
		case local:
			s.ssoFail(w, r, fmt.Sprintf("An AppManager account named %s already exists. An administrator can turn on \"Link existing accounts with the same name\" in SSO settings.", name), who)
			return
		default:
			if !pyx.Truthy(cv("auto_create")) {
				s.ssoFail(w, r, fmt.Sprintf("There is no AppManager account for %s (automatic account creation is off). Ask an administrator.", who), who)
				return
			}
			base, n := name, 2
			for {
				x, _ := s.db.UserByName(name)
				if x == nil {
					break
				}
				name = fmt.Sprintf("%s-%d", pyx.Cut(base, 36), n)
				n++
			}
			if err := s.db.CreateUser(name, auth.HashPassword(oidcRandom()), info.Role, "sso"); err != nil {
				writeHTTPError(w, err)
				return
			}
			_ = s.db.UpdateUserFields(name, db.Field{Col: "auth_source", Val: "oidc"}, db.Field{Col: "oidc_sub", Val: info.SubKey},
				db.Field{Col: "email", Val: info.Email})
			s.audit(r, name, "user_add", name, info.Role+" (SSO)", true)
			u, _ = s.db.UserByName(name)
		}
	}
	const deleted = "This account was just deleted. Ask an administrator."
	if u == nil {
		s.ssoFail(w, r, deleted, who)
		return
	}
	uname := u.Str("username")
	if u.Int("disabled") != 0 {
		s.ssoFail(w, r, "This account is disabled. Ask an administrator.", uname)
		return
	}
	// Vai trò của tài khoản do SSO tạo đồng bộ theo nhóm mỗi lần đăng nhập (không hạ Quản trị cuối cùng)
	cur := u.Str("role")
	if cur == "" {
		cur = "admin"
	}
	if orLocal(u) == "oidc" && info.Role != cur {
		switch err := s.db.UpdateUserFields(uname, db.Field{Col: "role", Val: info.Role}); {
		case errors.Is(err, db.ErrLastAdmin): // giữ vai trò, vẫn đăng nhập
		case errors.Is(err, db.ErrNoUser):
			s.ssoFail(w, r, deleted, uname)
			return
		case err != nil:
			writeHTTPError(w, err)
			return
		default:
			s.audit(r, uname, "user_edit", uname, fmt.Sprintf("role %s -> %s (SSO groups)", pyx.Str(u["role"]), info.Role), true)
		}
	}
	email := info.Email
	if email == "" {
		email = u.Str("email")
	}
	if err := s.db.UpdateUserFields(uname, db.Field{Col: "last_login", Val: time.Now().Format("2006-01-02 15:04:05")},
		db.Field{Col: "last_ip", Val: ip}, db.Field{Col: "email", Val: email}); errors.Is(err, db.ErrNoUser) {
		s.ssoFail(w, r, deleted, uname)
		return
	}
	s.auth.ClearFailedAttempts(ip)
	s.auth.SetSessionCookie(w, r, uname, info.Remember)
	deleteOIDCCookie(w)
	s.audit(r, uname, "login", "", "SSO ("+pyx.Str(cv("label"))+")", true)
	seeOther(w, "/")
}

func orLocal(u db.Row) string {
	if v := u.Str("auth_source"); v != "" {
		return v
	}
	return "local"
}

func oidcRandom() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// GET /api/sso (Quản trị, phiên web)
func (s *Server) apiSSOGet(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	b := baseURL(r)
	writeJSON(w, 200, jsonx.Ordered{{Key: "config", Val: s.oidc.PublicConfig()},
		{Key: "redirect_uri", Val: oidc.RedirectURI(b, s.oidc.Config())}, {Key: "detected_url", Val: b}})
}

func presentFields(b body, spec []fieldSpec) jsonx.Ordered {
	out := jsonx.Ordered{}
	for _, f := range spec {
		if v := b[f.name]; v != nil {
			out = append(out, jsonx.KV{Key: f.name, Val: v})
		}
	}
	return out
}

// POST /api/sso
func (s *Server) apiSSOSave(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, ssoSpec)
	if !ok {
		return
	}
	newc, err := s.oidc.Save(presentFields(b, ssoSpec))
	if err != nil {
		errorJSON(w, 400, err.Error())
		return
	}
	on := "off"
	if v, _ := newc.Get("enabled"); pyx.Truthy(v) {
		on = "on"
	}
	iss, _ := newc.Get("issuer")
	s.audit(r, user.Str("username"), "sso_settings", pyx.Str(iss), on, true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "config", Val: s.oidc.PublicConfig()},
		{Key: "redirect_uri", Val: oidc.RedirectURI(baseURL(r), s.oidc.Config())}})
}

// POST /api/sso/test — thử discovery + khoá trước khi lưu; không đổi gì.
func (s *Server) apiSSOTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, ssoSpec)
	if !ok {
		return
	}
	cfg := s.oidc.Config()
	for _, kv := range presentFields(b, ssoSpec) {
		if kv.Key != "client_secret" || pyx.Truthy(kv.Val) {
			cfg = cfg.Set(kv.Key, kv.Val)
		}
	}
	fail := func(msg string) {
		writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: msg}})
	}
	iv, _ := cfg.Get("issuer")
	raw := ""
	if pyx.Truthy(iv) {
		raw = pyx.Str(iv)
	}
	iss, err := oidc.NormalizeIssuer(raw)
	if err != nil {
		fail(err.Error())
		return
	}
	cfg = cfg.Set("issuer", iss)
	res, err := s.oidc.Test(r.Context(), cfg)
	if err != nil {
		if _, isO := err.(*oidc.Error); !isO {
			writeHTTPError(w, err)
			return
		}
		fail(oidcMsg(err))
		return
	}
	writeJSON(w, 200, res)
}
