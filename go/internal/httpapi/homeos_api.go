package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/homeos"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// ---- Đăng nhập một lần từ Home OS (app/main.py mục 0.29)

var homeosLinkSpec = []fieldSpec{{name: "enabled", kind: kBool, nullable: true}, {name: "account", kind: kStr, nullable: true}}

// GET /api/auth/homeos?ticket&next — công khai: Home OS chuyển khung tới đây với vé ký HMAC.
func (s *Server) apiHomeOSSignin(w http.ResponseWriter, r *http.Request) {
	next := "/"
	if _, ok := r.URL.Query()["next"]; ok {
		next = query(r, "next")
	}
	target := homeos.SafeNext(next)
	toLogin := func() {
		if _, q, ok := strings.Cut(target, "?"); ok && q != "" {
			seeOther(w, "/login?"+q)
			return
		}
		seeOther(w, "/login")
	}
	ip := s.proxies.ClientIP(r)
	rem, unlock := s.auth.LockIP(ip)
	defer unlock()
	if rem > 0 {
		toLogin()
		return
	}
	info, err := s.homeos.Verify(query(r, "ticket"))
	if err != nil {
		var le *homeos.Error
		if !errors.As(err, &le) {
			writeHTTPError(w, err)
			return
		}
		if le.BadSignature {
			s.auth.RecordFailedAttempt(ip)
		}
		s.audit(r, "", "login_failed", "", pyx.Cut("Home OS: "+le.Msg, 300), false)
		toLogin()
		return
	}
	u, err := s.db.UserByName(info.Account)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if u == nil || u.Int("disabled") != 0 {
		s.audit(r, info.Account, "login_failed", "", "Home OS: account missing or disabled", false)
		toLogin()
		return
	}
	uname := u.Str("username")
	_ = s.db.UpdateUserFields(uname, db.Field{Col: "last_login", Val: time.Now().Format("2006-01-02 15:04:05")}, db.Field{Col: "last_ip", Val: ip})
	s.auth.SetSessionCookie(w, r, uname, false)
	who := info.User
	if who == "" {
		who = "user"
	}
	s.audit(r, uname, "login", "", pyx.Cut("Home OS ("+who+")", 300), true)
	seeOther(w, target)
}

// GET /api/homeos-link (Quản trị, phiên web)
func (s *Server) apiHomeOSLinkGet(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	list, err := s.db.ListUsers()
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	accounts := []any{}
	for _, u := range list {
		if u.Int("disabled") == 0 {
			accounts = append(accounts, u["username"])
		}
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "config", Val: s.homeos.PublicConfig()}, {Key: "accounts", Val: accounts}})
}

// POST /api/homeos-link
func (s *Server) apiHomeOSLinkSave(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, homeosLinkSpec)
	if !ok {
		return
	}
	var enabled *bool
	var account *string
	if v, ok := b["enabled"].(bool); ok {
		enabled = &v
	}
	if v, ok := b["account"].(string); ok {
		account = &v
		if v != "" {
			x, err := s.db.UserByName(v)
			if err != nil {
				writeHTTPError(w, err)
				return
			}
			if x == nil {
				errorJSON(w, 400, "Unknown account")
				return
			}
		}
	}
	c, err := s.homeos.Save(enabled, account)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	g := func(k string) any { v, _ := c.Get(k); return v }
	if pyx.Truthy(g("enabled")) && !(pyx.Truthy(g("account")) && pyx.Truthy(g("secret"))) {
		off := false
		_, _ = s.homeos.Save(&off, nil)
		errorJSON(w, 400, "Choose an account and create a link code first")
		return
	}
	on := "off"
	if pyx.Truthy(g("enabled")) {
		on = "on"
	}
	s.audit(r, user.Str("username"), "homeos_link", pyx.Str(g("account")), on, true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "config", Val: s.homeos.PublicConfig()}})
}

// POST /api/homeos-link/secret — mã liên kết mới (trả đúng 1 lần).
func (s *Server) apiHomeOSLinkSecret(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	sec, err := s.homeos.NewSecret()
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	s.audit(r, user.Str("username"), "homeos_link", "", "new link code", true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "secret", Val: sec}, {Key: "config", Val: s.homeos.PublicConfig()}})
}
