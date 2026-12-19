// Package users = app/core/users.py: tên đăng nhập, vai trò (Quản trị / Cập nhật / Chỉ xem) và quyền theo route
// (role_allows thêm ở bước 1.4 vì các API tài khoản cần; bảng quyền mọi route kiểm ở bước 1.5).
package users

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// UsernameRe = USERNAME_RE: 3–40 ký tự, chữ / số / . _ @ -, bắt đầu bằng chữ hoặc số.
var UsernameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{2,39}$`)

// ErrUsername là câu lỗi của validate_username().
var ErrUsername = errors.New("User name: 3-40 characters, letters, numbers and . _ @ - (start with a letter or number)")

// ValidateUsername = validate_username(): trả tên đã bỏ khoảng trắng hai đầu.
func ValidateUsername(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !UsernameRe.MatchString(name) || strings.HasPrefix(strings.ToLower(name), "token:") {
		return "", ErrUsername
	}
	return name, nil
}

// Roles = ROLES (thứ tự giữ nguyên: giao diện hiện theo thứ tự này).
var Roles = []string{"admin", "operator", "viewer"}

// Ai cũng được: tài khoản của chính mình.
var (
	selfGET  = regexp.MustCompile(`^/api/auth/(security|me)$`)
	selfPOST = regexp.MustCompile(`^/api/auth/(logout|password|2fa/(setup|enable|disable|backup-codes))$`)
	// GET chỉ cho Quản trị (có mật khẩu / biến môi trường / cấu hình nhạy cảm). `$` chỉ thuộc nhánh cuối như bản Python.
	adminGET = regexp.MustCompile(`^/api/(tokens|users|audit|sso|homeos-link|config|notify|setup/|system/api-status|system/registry-logins|system/caches` +
		`|apps/[^/]+/(compose|compose-convert|run-command|uninstall-check)$)`)
	operatorPOST = regexp.MustCompile(`^/api/(` +
		`updates/check|update-all|update-all/excluded|backups/restore|vulns/scan|vulns/accept` +
		`|apps/[^/]+/(check|update|prefs|start|stop|restart)` +
		`|servers/[^/]+/(check|update-all|backups/restore|apps/[^/]+/(update|start|stop|restart))` +
		`)$`)
	wsAll      = regexp.MustCompile(`^/ws/(logs/[^/]+|task-manager)$`)
	wsOperator = regexp.MustCompile(`^/ws/(update/[^/]+|update-all)$`)
)

// ValidRole: vai trò có trong Roles.
func ValidRole(role string) bool {
	for _, r := range Roles {
		if r == role {
			return true
		}
	}
	return false
}

// RoleAllows = role_allows(): vai trò có được gọi method + path này không (kiểm tra ở máy chủ cho MỌI request).
func RoleAllows(role, method, path string) bool {
	if role == "admin" {
		return true
	}
	if !ValidRole(role) {
		return false
	}
	method = strings.ToUpper(method)
	if strings.HasPrefix(path, "/ws/") {
		return wsAll.MatchString(path) || (role == "operator" && wsOperator.MatchString(path))
	}
	if (method == "GET" && selfGET.MatchString(path)) || (method == "POST" && selfPOST.MatchString(path)) {
		return true
	}
	if method == "GET" || method == "HEAD" {
		return !adminGET.MatchString(path)
	}
	return role == "operator" && method == "POST" && operatorPOST.MatchString(path)
}

// DeniedDetail = denied_detail().
func DeniedDetail(role string) string {
	label := map[string]string{"operator": "Update", "viewer": "View only"}[role]
	if label == "" {
		label = role
	}
	return "Your account (" + label + ") is not allowed to do this. Ask an administrator."
}

// MaxUsers = MAX_USERS.
const MaxUsers = 50

// ErrRole = câu lỗi của validate_role().
var ErrRole = errors.New("Invalid role")

// ValidateRole = validate_role().
func ValidateRole(role string) error {
	if !ValidRole(role) {
		return ErrRole
	}
	return nil
}

func orDefault(v any, def string) string {
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	if v != nil {
		if _, isStr := v.(string); !isStr {
			return fmt.Sprint(v)
		}
	}
	return def
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case int64:
		return x != 0
	case float64:
		return x != 0
	case string:
		return x != ""
	case bool:
		return x
	}
	return true
}

// Public = public(): thông tin tài khoản trả cho giao diện (không có mã băm / 2FA). Thứ tự khoá như bản Python.
func Public(u map[string]any) jsonx.Ordered {
	return jsonx.Ordered{
		{Key: "username", Val: u["username"]}, {Key: "role", Val: orDefault(u["role"], "admin")},
		{Key: "disabled", Val: truthy(u["disabled"])}, {Key: "totp_enabled", Val: truthy(u["totp_enabled"])},
		{Key: "last_login", Val: orDefault(u["last_login"], "")}, {Key: "last_ip", Val: orDefault(u["last_ip"], "")},
		{Key: "created_by", Val: orDefault(u["created_by"], "")}, {Key: "created_at", Val: pyStr(u["created_at"])},
		{Key: "auth_source", Val: orDefault(u["auth_source"], "local")}, {Key: "sso_linked", Val: truthy(u["oidc_sub"])},
		{Key: "email", Val: orDefault(u["email"], "")},
	}
}

// pyStr = str(d.get(k) or "").
func pyStr(v any) string {
	if !truthy(v) {
		return ""
	}
	return fmt.Sprint(v)
}

// ActiveAdmins = active_admins(): số Quản trị đang hoạt động (trừ tài khoản exclude).
func ActiveAdmins(list []map[string]any, exclude string) int {
	n := 0
	for _, u := range list {
		if orDefault(u["role"], "admin") == "admin" && !truthy(u["disabled"]) && u["username"] != exclude {
			n++
		}
	}
	return n
}
