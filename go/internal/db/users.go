package db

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
