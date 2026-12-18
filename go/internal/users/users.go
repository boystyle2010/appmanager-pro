// Package users = app/core/users.py: tên đăng nhập, vai trò (Quản trị / Cập nhật / Chỉ xem) và quyền theo route
// (bước 1.5 thêm role_allows).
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
