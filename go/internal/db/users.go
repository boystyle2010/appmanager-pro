package db

import (
	"context"
	"strings"
	"time"
)

// UserCols = _USER_COLS của bản Python.
const UserCols = "id, username, password_hash, totp_secret, totp_enabled, totp_last_step, backup_codes, totp_pending, " +
	"role, disabled, session_ver, last_login, last_ip, created_by, created_at, auth_source, oidc_sub, email"

// HasAdminUser = has_admin_user(): có ít nhất 1 tài khoản (tên giữ như bản Python).
func (d *DB) HasAdminUser() (bool, error) {
	var n int
	err := d.QueryRow("SELECT COUNT(*) FROM users").Scan(&n)
	return n > 0, err
}

// UserByName = get_user_by_username() (không phân biệt hoa thường; nil nếu không có).
func (d *DB) UserByName(username string) (Row, error) {
	return d.QueryRow1("SELECT "+UserCols+" FROM users WHERE username = ? COLLATE NOCASE", username)
}

// UserByOIDCSub = get_user_by_oidc_sub().
func (d *DB) UserByOIDCSub(sub string) (Row, error) {
	if sub == "" {
		return nil, nil
	}
	return d.QueryRow1("SELECT "+UserCols+" FROM users WHERE oidc_sub = ?", sub)
}

// ListUsers = list_users().
func (d *DB) ListUsers() ([]Row, error) {
	return d.QueryRows("SELECT " + UserCols + " FROM users ORDER BY id")
}

// CreateUser = create_user().
// FIX-09: bản Python để session_ver = 1 cho tài khoản mới → xoá "bob" rồi tạo lại "bob" (có thể là người khác) thì cookie
// phiên CŨ của "bob" (v = 1) lại dùng được, với vai trò mới. Bản Go bắt đầu session_ver bằng giờ Unix tính bằng micro giây (< 2^53 nên đọc lại
// chính xác từ cookie JSON): cookie cũ không bao giờ trùng. Bản Python đọc được bình thường (chỉ so bằng nhau).
func (d *DB) CreateUser(username, passwordHash, role, createdBy string) error {
	_, err := d.Exec("INSERT INTO users (username, password_hash, role, created_by, session_ver) VALUES (?, ?, ?, ?, ?)",
		username, passwordHash, role, createdBy, time.Now().UnixMicro())
	return err
}

// DeleteUser = delete_user().
func (d *DB) DeleteUser(username string) error {
	_, err := d.Exec("DELETE FROM users WHERE username = ?", username)
	return err
}

// CreateFirstAdmin = create_first_admin(): chỉ khi bảng users còn trống. Kiểm tra + thêm trong MỘT giao dịch ghi
// (BEGIN IMMEDIATE) → hai yêu cầu cùng lúc không thể cùng tạo. false = đã có tài khoản.
func (d *DB) CreateFirstAdmin(username, passwordHash string) (bool, error) {
	ctx := context.Background()
	conn, err := d.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return false, err
	}
	done := false
	defer func() {
		if !done {
			conn.ExecContext(ctx, "ROLLBACK")
		}
	}()
	var n int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	if _, err := conn.ExecContext(ctx, "INSERT INTO users (username, password_hash, role, created_by) VALUES (?, ?, 'admin', '')", username, passwordHash); err != nil {
		return false, err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return false, err
	}
	done = true
	return true, nil
}

var userFieldAllowed = map[string]bool{"password_hash": true, "totp_secret": true, "totp_enabled": true, "totp_last_step": true,
	"backup_codes": true, "totp_pending": true, "role": true, "disabled": true, "session_ver": true, "last_login": true,
	"last_ip": true, "auth_source": true, "oidc_sub": true, "email": true}

// UpdateUserFields = update_user_fields(): chỉ các cột cho phép (thứ tự cột theo slice để câu SQL ổn định).
func (d *DB) UpdateUserFields(username string, fields ...Field) error {
	var sets []string
	var args []any
	for _, f := range fields {
		if !userFieldAllowed[f.Col] {
			continue
		}
		sets = append(sets, f.Col+" = ?")
		args = append(args, f.Val)
	}
	if len(sets) == 0 {
		return nil
	}
	_, err := d.Exec("UPDATE users SET "+strings.Join(sets, ", ")+" WHERE username = ?", append(args, username)...)
	return err
}

// Field là một cặp cột / giá trị cho UpdateUserFields.
type Field struct {
	Col string
	Val any
}
