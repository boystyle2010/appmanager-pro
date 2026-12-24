package httpapi

import (
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"

	"encoding/json"
	"fmt"
	"net/http"

	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/qr"
	"github.com/boystyle2010/appmanager-pro/go/internal/users"
)

// requireUser = auth.require_user(): API Token (Bearer) hợp lệ đủ quyền, hoặc người đăng nhập (cookie phiên) có
// vai trò cho phép method + path này. Sai → đã trả 401 / 403 / 429, ok = false.
// Token: Row chỉ có "username" = "token:<tên>" và "_token" (bản ghi) — handler /api/auth* không bao giờ nhận Token (_NEVER).
// Như FastAPI: kiểm tra đăng nhập TRƯỚC khi đọc thân request (chưa đăng nhập + thân sai → 401, không phải 422).
func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (db.Row, bool) {
	if rec, err := s.tokenUser(r); err != nil {
		writeHTTPError(w, err)
		return nil, false
	} else if rec != nil {
		return db.Row{"username": "token:" + rec.Str("name"), "_token": rec}, true
	}
	var u db.Row
	if c, err := r.Cookie(auth.CookieName); err == nil {
		u = s.auth.SessionUser(c.Value)
	}
	if u == nil {
		errorJSON(w, 401, "Unauthorized")
		return nil, false
	}
	role := roleOf(u)
	if !users.RoleAllows(role, r.Method, r.URL.Path) {
		errorJSON(w, 403, users.DeniedDetail(role))
		return nil, false
	}
	return u, true
}

func roleOf(u db.Row) string {
	if role := u.Str("role"); role != "" {
		return role
	}
	return "admin"
}

func authSourceOf(u db.Row) string {
	if src := u.Str("auth_source"); src != "" {
		return src
	}
	return "local"
}

// GET /api/auth/me — chỉ cookie phiên (Token không dùng được, như bản Python).
func (s *Server) apiMe(w http.ResponseWriter, r *http.Request) {
	var u db.Row
	if c, err := r.Cookie(auth.CookieName); err == nil {
		u = s.auth.SessionUser(c.Value)
	}
	if u == nil {
		errorJSON(w, 401, "Unauthorized")
		return
	}
	writeJSON(w, 200, map[string]any{"username": u.Str("username"), "role": roleOf(u), "roles": users.Roles, "auth_source": authSourceOf(u)})
}

// GET /api/auth/security
func (s *Server) apiSecurity(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	left := 0
	var codes []any
	if json.Unmarshal([]byte(u.Str("backup_codes")), &codes) == nil {
		left = len(codes)
	}
	writeJSON(w, 200, map[string]any{"username": u.Str("username"), "totp_enabled": u.Int("totp_enabled") != 0, "backup_codes_left": left})
}

// FIX-07: tài khoản do SSO tạo đăng nhập ở nhà cung cấp danh tính — bản Python vẫn cho bật 2FA (không bao giờ được hỏi
// khi đăng nhập SSO, và không tắt được vì cần mật khẩu mà người dùng không biết). Bản Go từ chối.
const ssoManaged = "This account signs in with SSO — its password and two-factor authentication are managed by your identity provider"

func isSSOAccount(u db.Row) bool { return u.Str("auth_source") == "oidc" }

// POST /api/auth/2fa/setup
func (s *Server) api2FASetup(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if u.Int("totp_enabled") != 0 {
		errorJSON(w, 400, "Two-factor authentication is already enabled")
		return
	}
	if isSSOAccount(u) {
		errorJSON(w, 400, ssoManaged)
		return
	}
	name := u.Str("username")
	secret := auth.NewTOTPSecret()
	if err := s.db.UpdateUserFields(name, db.Field{Col: "totp_pending", Val: secret}); err != nil {
		writeHTTPError(w, err)
		return
	}
	uri := auth.TOTPURI(secret, name)
	writeJSON(w, 200, map[string]any{"secret": secret, "uri": uri, "qr_svg": qr.TOTPSVG(uri)})
}

var codeSpec = []fieldSpec{{name: "code", kind: kStr, required: true}}

// POST /api/auth/2fa/enable
func (s *Server) api2FAEnable(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, codeSpec)
	if !ok {
		return
	}
	secret := u.Str("totp_pending")
	if secret == "" {
		errorJSON(w, 400, "Start the 2FA setup first")
		return
	}
	step := auth.VerifyTOTP(secret, b.str("code"), 0, s.auth.Now())
	if step == 0 {
		errorJSON(w, 400, "Invalid code — check the time on your phone and try again")
		return
	}
	name := u.Str("username")
	codes, hashed := auth.NewBackupCodes(8)
	if err := s.db.UpdateUserFields(name, db.Field{Col: "totp_secret", Val: secret}, db.Field{Col: "totp_enabled", Val: 1},
		db.Field{Col: "totp_last_step", Val: step}, db.Field{Col: "totp_pending", Val: ""}, db.Field{Col: "backup_codes", Val: hashed}); err != nil {
		writeHTTPError(w, err)
		return
	}
	s.audit(r, name, "2fa_enabled", "", "", true)
	writeJSON(w, 200, map[string]any{"ok": true, "backup_codes": codes})
}

// guardAttempt — FIX-08: thử mật khẩu / mã 2FA qua phiên đã đăng nhập bị khoá IP như đăng nhập.
// Khoá được giữ đến hết handler (defer unlock) để burst song song không cùng lọt cửa kiểm tra.
func (s *Server) guardAttempt(w http.ResponseWriter, r *http.Request) (func(), bool) {
	ip := s.proxies.ClientIP(r)
	rem, unlock := s.auth.LockIP(ip)
	if rem > 0 {
		unlock()
		errorJSON(w, 429, fmt.Sprintf("Too many failed attempts. Try again in %d minute(s).", (rem+59)/60))
		return nil, false
	}
	return unlock, true
}

func (s *Server) failedSecret(r *http.Request, user string) {
	ip := s.proxies.ClientIP(r)
	s.auth.RecordFailedAttempt(ip)
	s.notifyIfLocked(ip, user)
}

var disableSpec = []fieldSpec{{name: "password", kind: kStr, required: true}, {name: "code", kind: kStr, required: true}}

// POST /api/auth/2fa/disable — cần mật khẩu VÀ mã 2FA (hoặc mã dự phòng).
func (s *Server) api2FADisable(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, disableSpec)
	if !ok {
		return
	}
	unlock, ok := s.guardAttempt(w, r)
	if !ok {
		return
	}
	defer unlock()
	name := u.Str("username")
	if !auth.VerifyPassword(u.Str("password_hash"), b.str("password")) || !s.auth.CheckSecondFactor(u, b.str("code")) {
		s.audit(r, name, "2fa_disable_failed", "", "", false)
		s.failedSecret(r, name)
		errorJSON(w, 400, "Wrong password or code")
		return
	}
	if err := s.db.UpdateUserFields(name, db.Field{Col: "totp_secret", Val: ""}, db.Field{Col: "totp_enabled", Val: 0},
		db.Field{Col: "totp_last_step", Val: 0}, db.Field{Col: "backup_codes", Val: "[]"}, db.Field{Col: "totp_pending", Val: ""}); err != nil {
		writeHTTPError(w, err)
		return
	}
	s.audit(r, name, "2fa_disabled", "", "", true)
	s.notify.OnSecurity(s.notify.Trf("sec_2fa_off", [2]string{"user", name}, [2]string{"ip", s.proxies.ClientIP(r)}),
		jsonx.Ordered{{Key: "kind", Val: "2fa_disabled"}, {Key: "user", Val: name}})
	writeJSON(w, 200, map[string]any{"ok": true})
}

// POST /api/auth/2fa/backup-codes — bộ mã mới thay hẳn bộ cũ.
func (s *Server) api2FABackupCodes(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, codeSpec)
	if !ok {
		return
	}
	unlock, ok := s.guardAttempt(w, r)
	if !ok {
		return
	}
	defer unlock()
	name := u.Str("username")
	if u.Int("totp_enabled") == 0 {
		errorJSON(w, 400, "Invalid code")
		return
	}
	if !s.auth.CheckSecondFactor(u, b.str("code")) {
		s.failedSecret(r, name)
		errorJSON(w, 400, "Invalid code")
		return
	}
	codes, hashed := auth.NewBackupCodes(8)
	if err := s.db.UpdateUserFields(name, db.Field{Col: "backup_codes", Val: hashed}); err != nil {
		writeHTTPError(w, err)
		return
	}
	s.audit(r, name, "2fa_backup_codes_regenerated", "", "", true)
	writeJSON(w, 200, map[string]any{"ok": true, "backup_codes": codes})
}

var passwordSpec = []fieldSpec{{name: "current_password", kind: kStr, required: true}, {name: "new_password", kind: kStr, required: true}}

// POST /api/auth/password — đổi mật khẩu: thiết bị khác của người này bị đăng xuất, thiết bị này nhận cookie mới.
func (s *Server) apiChangePassword(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, passwordSpec)
	if !ok {
		return
	}
	unlock, ok := s.guardAttempt(w, r)
	if !ok {
		return
	}
	defer unlock()
	name := u.Str("username")
	if !auth.VerifyPassword(u.Str("password_hash"), b.str("current_password")) {
		s.audit(r, name, "password_change_failed", "", "", false)
		s.failedSecret(r, name)
		errorJSON(w, 400, "Current password is incorrect")
		return
	}
	if err := auth.ValidateNewPassword(b.str("new_password")); err != nil {
		writeHTTPError(w, err)
		return
	}
	if err := s.db.UpdateUserFields(name, db.Field{Col: "password_hash", Val: auth.HashPassword(b.str("new_password"))}); err != nil {
		writeHTTPError(w, err)
		return
	}
	if err := s.auth.RevokeSessions(name); err != nil {
		writeHTTPError(w, err)
		return
	}
	s.auth.SetSessionCookie(w, r, name, true)
	s.audit(r, name, "password_changed", "", "", true)
	s.notify.OnSecurity(s.notify.Trf("sec_pw_changed", [2]string{"user", name}, [2]string{"ip", s.proxies.ClientIP(r)}),
		jsonx.Ordered{{Key: "kind", Val: "password_changed"}, {Key: "user", Val: name}})
	writeJSON(w, 200, map[string]any{"ok": true})
}
