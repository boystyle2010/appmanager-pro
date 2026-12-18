package db

import "time"

// truncRunes cắt chuỗi theo ký tự (giống s[:n] của Python, không cắt đôi ký tự UTF-8).
func truncRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// AddAudit = add_audit(): ghi nhật ký thao tác, giữ tối đa 3000 dòng gần nhất.
func (d *DB) AddAudit(action, username, ip, target, detail string, ok bool) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO audit_log (username, ip, action, target, detail, ok) VALUES (?, ?, ?, ?, ?, ?)",
		username, ip, action, truncRunes(target, 200), truncRunes(detail, 500), b2i(ok)); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM audit_log WHERE id <= (SELECT MAX(id) FROM audit_log) - 3000"); err != nil {
		return err
	}
	return tx.Commit()
}

// AuditLog = get_audit_log(limit, username).
func (d *DB) AuditLog(limit int, username string) ([]Row, error) {
	if username != "" {
		return d.QueryRows("SELECT * FROM audit_log WHERE username = ? ORDER BY id DESC LIMIT ?", username, limit)
	}
	return d.QueryRows("SELECT * FROM audit_log ORDER BY id DESC LIMIT ?", limit)
}

// ---- Chống dò mật khẩu (lưu bền vững) ----

func nowFloat() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// CountRecentFailures = count_recent_failures(): (số lần sai trong cửa sổ, thời điểm lần sai cũ nhất trong cửa sổ).
func (d *DB) CountRecentFailures(ip string, windowSeconds float64) (int, float64, error) {
	now := nowFloat()
	if _, err := d.Exec("DELETE FROM login_attempts WHERE ts < ?", now-86400); err != nil {
		return 0, 0, err
	}
	var n int
	var first *float64
	if err := d.QueryRow("SELECT COUNT(*), MIN(ts) FROM login_attempts WHERE ip = ? AND ts >= ?", ip, now-windowSeconds).Scan(&n, &first); err != nil {
		return 0, 0, err
	}
	if first == nil {
		return n, 0, nil
	}
	return n, *first, nil
}

// AddLoginFailure = add_login_failure().
func (d *DB) AddLoginFailure(ip string) error {
	_, err := d.Exec("INSERT INTO login_attempts (ip, ts) VALUES (?, ?)", ip, nowFloat())
	return err
}

// ClearLoginFailures = clear_login_failures().
func (d *DB) ClearLoginFailures(ip string) error {
	_, err := d.Exec("DELETE FROM login_attempts WHERE ip = ?", ip)
	return err
}
