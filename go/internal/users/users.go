// Package users = app/core/users.py: tên đăng nhập, vai trò (Quản trị / Cập nhật / Chỉ xem) và quyền theo route
// (role_allows thêm ở bước 1.4 vì các API tài khoản cần; bảng quyền mọi route kiểm ở bước 1.5).
package users

import (
	"errors"
	"regexp"
	"strings"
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
