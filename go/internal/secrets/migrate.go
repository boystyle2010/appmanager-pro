package secrets

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
)

const (
	phaseSealed   = "sealed"
	phaseScrubbed = "scrubbed"
	stampNone     = "-"
)

// Migrate bọc mọi ô plaintext còn lại trong một transaction, rồi checkpoint + VACUUM.
// Đã scrubbed và không còn plaintext thì không làm gì. Crash giữa transaction thì lần sau làm lại.
// Crash sau commit thì lần sau chỉ scrub. Không đụng self-update-db.bak ở đây.
func Migrate(d *db.DB) error {
	if d == nil || d.Secrets == nil {
		return fmt.Errorf("secret key is not loaded")
	}
	ctx := context.Background()
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	sealedAny, err := sealAll(ctx, conn, d.Secrets)
	if err != nil {
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		return err
	}
	phase, err := marker(ctx, conn, "secrets_phase")
	if err != nil {
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		return err
	}
	if sealedAny || phase == "" {
		if err := putMarker(ctx, conn, "secrets_sealed", "1"); err != nil {
			_, _ = conn.ExecContext(ctx, "ROLLBACK")
			return err
		}
		if phase != phaseScrubbed {
			if err := putMarker(ctx, conn, "secrets_phase", phaseSealed); err != nil {
				_, _ = conn.ExecContext(ctx, "ROLLBACK")
				return err
			}
			phase = phaseSealed
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	phase, err = rawSetting(d, "secrets_phase")
	if err != nil {
		return err
	}
	if phase == phaseScrubbed && !sealedAny {
		return ensureStamp(d)
	}
	if _, err := d.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("checkpoint: %w", err)
	}
	if _, err := d.Exec("VACUUM"); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}
	if err := putMarkerDB(d, "secrets_phase", phaseScrubbed); err != nil {
		return err
	}
	if err := putMarkerDB(d, "secrets_sealed", "1"); err != nil {
		return err
	}
	return ensureStamp(d)
}

func sealAll(ctx context.Context, conn *sql.Conn, box db.SecretBox) (bool, error) {
	changed := false
	rows, err := conn.QueryContext(ctx, "SELECT key, value FROM settings")
	if err != nil {
		return false, err
	}
	type pair struct{ k, v string }
	var todo []pair
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return false, err
		}
		if MarkerKeys[k] || !SettingKeys[k] || v == "" || IsSealed(v) {
			if IsSealed(v) && SettingKeys[k] {
				if _, err := box.OpenSetting(k, v); err != nil {
					rows.Close()
					return false, fmt.Errorf("setting %s: %w", k, err)
				}
			}
			continue
		}
		todo = append(todo, pair{k, v})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, err
	}
	rows.Close()
	for _, p := range todo {
		sealed, err := box.SealSetting(p.k, p.v)
		if err != nil {
			return false, err
		}
		if _, err := conn.ExecContext(ctx, "UPDATE settings SET value = ? WHERE key = ?", sealed, p.k); err != nil {
			return false, err
		}
		changed = true
	}
	urows, err := conn.QueryContext(ctx, "SELECT id, totp_secret, totp_pending FROM users")
	if err != nil {
		return false, err
	}
	type user struct {
		id              int64
		secret, pending string
	}
	var users []user
	for urows.Next() {
		var u user
		var secret, pending sql.NullString
		if err := urows.Scan(&u.id, &secret, &pending); err != nil {
			urows.Close()
			return false, err
		}
		u.secret, u.pending = secret.String, pending.String
		users = append(users, u)
	}
	if err := urows.Err(); err != nil {
		urows.Close()
		return false, err
	}
	urows.Close()
	for _, u := range users {
		pk := strconv.FormatInt(u.id, 10)
		for _, col := range []string{"totp_secret", "totp_pending"} {
			val := u.secret
			if col == "totp_pending" {
				val = u.pending
			}
			if val == "" {
				continue
			}
			if IsSealed(val) {
				if _, err := box.OpenUser(pk, col, val); err != nil {
					return false, fmt.Errorf("user %d %s: %w", u.id, col, err)
				}
				continue
			}
			sealed, err := box.SealUser(pk, col, val)
			if err != nil {
				return false, err
			}
			if _, err := conn.ExecContext(ctx, "UPDATE users SET "+col+" = ? WHERE id = ?", sealed, u.id); err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, nil
}

// BlankUnreadable xoá các ô đã bọc mà khoá hiện tại không mở được.
// Chỉ dùng sau khi chủ máy khôi phục .ampbak bằng một khoá mới: phần không có trong bản sao không cứu được.
// Lần khởi động bình thường không gọi hàm này.
func BlankUnreadable(d *db.DB) error {
	if d == nil || d.Secrets == nil {
		return fmt.Errorf("secret key is not loaded")
	}
	rows, err := d.Query("SELECT key, value FROM settings")
	if err != nil {
		return err
	}
	type pair struct{ k, v string }
	var drop []pair
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return err
		}
		if SettingKeys[k] && IsSealed(v) {
			if _, err := d.Secrets.OpenSetting(k, v); err != nil {
				drop = append(drop, pair{k, v})
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, p := range drop {
		if _, err := d.Exec("UPDATE settings SET value = '' WHERE key = ? AND value = ?", p.k, p.v); err != nil {
			return err
		}
	}
	urows, err := d.Query("SELECT id, totp_secret, totp_pending FROM users")
	if err != nil {
		return err
	}
	type user struct {
		id              int64
		secret, pending string
	}
	var users []user
	for urows.Next() {
		var u user
		var secret, pending sql.NullString
		if err := urows.Scan(&u.id, &secret, &pending); err != nil {
			urows.Close()
			return err
		}
		u.secret, u.pending = secret.String, pending.String
		users = append(users, u)
	}
	if err := urows.Err(); err != nil {
		urows.Close()
		return err
	}
	urows.Close()
	for _, u := range users {
		pk := strconv.FormatInt(u.id, 10)
		for _, col := range []string{"totp_secret", "totp_pending"} {
			val := u.secret
			if col == "totp_pending" {
				val = u.pending
			}
			if !IsSealed(val) {
				continue
			}
			if _, err := d.Secrets.OpenUser(pk, col, val); err == nil {
				continue
			}
			if _, err := d.Exec("UPDATE users SET "+col+" = '' WHERE id = ? AND "+col+" = ?", u.id, val); err != nil {
				return err
			}
		}
	}
	return nil
}

func marker(ctx context.Context, conn *sql.Conn, key string) (string, error) {
	var v string
	err := conn.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

func putMarker(ctx context.Context, conn *sql.Conn, key, value string) error {
	_, err := conn.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	return err
}

func rawSetting(d *db.DB, key string) (string, error) {
	var v string
	err := d.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

func putMarkerDB(d *db.DB, key, value string) error {
	_, err := d.Exec("INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	return err
}

// ensureStamp ghi stamp của self-update-db.bak đúng một lần. Không có file → "-".
// Lỗi stat thì để trống để lần sau thử lại, và không xoá.
func ensureStamp(d *db.DB) error {
	cur, err := rawSetting(d, "secrets_bak_stamp")
	if err != nil || cur != "" {
		return err
	}
	bak := bakPath(filepathDir(d))
	st, err := statFile(bak)
	if err != nil {
		if osNotExist(err) {
			return putMarkerDB(d, "secrets_bak_stamp", stampNone)
		}
		return nil
	}
	return putMarkerDB(d, "secrets_bak_stamp", formatStamp(st))
}
