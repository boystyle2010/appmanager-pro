package httpapi

import (
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"

	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
)

// audit = audit() của main.py: lỗi ghi nhật ký không làm hỏng request.
func (s *Server) audit(r *http.Request, user, action, target, detail string, ok bool) {
	if err := s.db.AddAudit(action, user, s.proxies.ClientIP(r), target, detail, ok); err != nil {
		slog.Warn("audit", "err", err)
	}
}

func writeHTTPError(w http.ResponseWriter, err error) {
	if errors.Is(err, db.ErrNoUser) { // tài khoản bị xoá giữa chừng
		errorJSON(w, 404, err.Error())
		return
	}
	he := auth.AsHTTPError(err)
	if he.Status == 500 {
		slog.Error("request failed", "err", err)
	}
	for k, vs := range he.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	errorJSON(w, he.Status, he.Detail)
}

var setupSpec = []fieldSpec{{name: "username", kind: kStr, required: true}, {name: "password", kind: kStr, required: true},
	{name: "confirm_password", kind: kStr, required: true}}

// POST /api/auth/setup — tạo Quản trị đầu tiên (chỉ khi chưa có tài khoản).
func (s *Server) apiSetup(w http.ResponseWriter, r *http.Request) {
	b, ok := readBody(w, r, setupSpec)
	if !ok {
		return
	}
	if b.str("password") != b.str("confirm_password") {
		errorJSON(w, 400, "Passwords do not match")
		return
	}
	name, err := s.auth.SetupFirstAdmin(b.str("username"), b.str("password"))
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	s.auth.SetSessionCookie(w, r, name, true)
	s.audit(r, name, "setup", "", "Admin account created", true)
	writeJSON(w, 200, map[string]any{"ok": true})
}

var loginSpec = []fieldSpec{{name: "username", kind: kStr, required: true}, {name: "password", kind: kStr, required: true},
	{name: "remember", kind: kBool, def: true}, {name: "otp", kind: kStr, nullable: true, def: nil}}

// notifyIfLocked = _notify_if_locked(): IP vừa bị khoá → báo (kênh thông báo gắn ở đợt 3).
func (s *Server) notifyIfLocked(ip, username string) {
	if s.auth.IPLocked(ip) > 0 {
		u := username
		if u == "" {
			u = "?"
		}
		s.notify.OnSecurity(s.notify.Trf("sec_ip_locked", [2]string{"ip", ip}, [2]string{"user", u}),
			jsonx.Ordered{{Key: "ip", Val: ip}, {Key: "username", Val: username}, {Key: "kind", Val: "ip_locked"}})
	}
}

// POST /api/auth/login
func (s *Server) apiLogin(w http.ResponseWriter, r *http.Request) {
	b, ok := readBody(w, r, loginSpec)
	if !ok {
		return
	}
	ip := s.proxies.ClientIP(r)
	name := strings.TrimSpace(b.str("username"))
	password := b.str("password")
	otp, _ := b["otp"].(string)
	rem, unlock := s.auth.LockIP(ip)
	defer unlock()
	if rem > 0 {
		s.audit(r, name, "login_blocked", "", "IP locked out", false)
		errorJSON(w, 429, fmt.Sprintf("Too many failed attempts. Try again in %d minute(s).", (rem+59)/60))
		return
	}
	u, err := s.db.UserByName(name)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	// FIX-03: tên không tồn tại vẫn chạy một lần băm giả → thời gian trả lời như nhau, không dò được tên đăng nhập.
	// Tài khoản SSO (mật khẩu ngẫu nhiên không ai biết) cũng không bao giờ đăng nhập bằng mật khẩu.
	good := false
	if u == nil {
		auth.VerifyDummy(password)
	} else {
		good = auth.VerifyPassword(u.Str("password_hash"), password)
	}
	if !good {
		s.auth.RecordFailedAttempt(ip)
		s.audit(r, name, "login_failed", "", "Wrong username or password", false)
		s.notifyIfLocked(ip, name)
		errorJSON(w, 401, "Invalid username or password")
		return
	}
	user := u.Str("username")
	if u.Int("disabled") != 0 {
		s.audit(r, user, "login_failed", "", "Account disabled", false)
		errorJSON(w, 403, "This account is disabled. Ask an administrator.")
		return
	}
	twoFA := u.Int("totp_enabled") != 0
	if twoFA {
		if strings.TrimSpace(otp) == "" {
			writeJSON(w, 200, map[string]any{"ok": false, "otp_required": true})
			return
		}
		if !s.auth.CheckSecondFactor(u, otp) {
			s.auth.RecordFailedAttempt(ip)
			s.audit(r, user, "login_failed", "", "Wrong 2FA code", false)
			s.notifyIfLocked(ip, user)
			errorJSON(w, 401, "Invalid two-factor code")
			return
		}
	}
	s.auth.ClearFailedAttempts(ip)
	s.db.UpdateUserFields(user, db.Field{Col: "last_login", Val: time.Now().Format("2006-01-02 15:04:05")}, db.Field{Col: "last_ip", Val: ip})
	s.auth.SetSessionCookie(w, r, user, b.boolean("remember"))
	detail := ""
	if twoFA {
		detail = "2FA"
	}
	s.audit(r, user, "login", "", detail, true)
	role := u.Str("role")
	if role == "" {
		role = "admin"
	}
	writeJSON(w, 200, map[string]any{"ok": true, "username": user, "role": role})
}

// POST /api/auth/logout
func (s *Server) apiLogout(w http.ResponseWriter, r *http.Request) {
	s.audit(r, s.auth.CurrentUser(r), "logout", "", "", true)
	auth.ClearSessionCookie(w)
	writeJSON(w, 200, map[string]any{"ok": true})
}
