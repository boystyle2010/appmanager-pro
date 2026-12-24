// Package db = app/core/database.py: cùng file appmanager.db, cùng bảng / cột.
// Ô bí mật đọc ngược được thì bản Go bọc (xem internal/secrets). Bản Python không đọc được các ô đó.
// Migration chỉ THÊM bảng / cột. Dùng modernc.org/sqlite (Go thuần, chạy được armv7, không cần CGO).
package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// DB bọc *sql.DB của appmanager.db.
// Bí mật đọc ngược được thì bọc (Secrets). Bản Python không đọc được các ô đó;
// nút chuyển kênh về Python bị chặn sau khi đã bọc.
type DB struct {
	*sql.DB
	Path string
	// ResetApplied: lần khởi động này đã xoá tài khoản theo RESET_AUTH (để ghi log cảnh báo).
	ResetApplied bool
	// Secrets = nil thì để plaintext (test). Khi có, Get/SetSetting và cột TOTP đi qua nó.
	Secrets SecretBox
}

// SecretBox bọc và mở một ô. Chuỗi rỗng và khoá không thuộc danh sách giữ nguyên.
type SecretBox interface {
	SealSetting(key, plain string) (string, error)
	OpenSetting(key, stored string) (string, error)
	SealUser(id, column, plain string) (string, error)
	OpenUser(id, column, stored string) (string, error)
}

// DefaultSettings = DEFAULT_SETTINGS của bản Python (chỉ thêm khi chưa có).
var DefaultSettings = [][2]string{
	{"check_interval_hours", "6"},
	{"auto_update_enabled", "false"},
	{"auto_update_time", "03:30"},
	{"prune_old_images", "true"},
	{"github_token", ""},
	{"auto_rollback", "true"},
	{"health_wait_seconds", "25"},
	{"backup_before_update", "true"},
	{"backup_max_mb", "2048"},
	{"backup_file_max_mb", "50"},
	{"backup_keep", "3"},
}

const schema = `
CREATE TABLE IF NOT EXISTS users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS update_cache (
    container_name TEXT PRIMARY KEY,
    image TEXT,
    local_digest TEXT,
    remote_digest TEXT,
    current_version TEXT,
    remote_version TEXT,
    target_tag TEXT DEFAULT '',
    has_update INTEGER DEFAULT 0,
    source_url TEXT DEFAULT '',
    changelog TEXT DEFAULT '',
    release_tag TEXT DEFAULT '',
    release_url TEXT DEFAULT '',
    published_at TEXT DEFAULT '',
    checked_at TEXT DEFAULT '',
    error TEXT DEFAULT ''
);
CREATE TABLE IF NOT EXISTS app_prefs (
    container_name TEXT PRIMARY KEY,
    auto_update INTEGER DEFAULT 0,
    custom_repo TEXT DEFAULT '',
    skipped_digest TEXT DEFAULT ''
);
CREATE TABLE IF NOT EXISTS update_history (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    container_name TEXT NOT NULL,
    app_title TEXT NOT NULL,
    from_version TEXT DEFAULT '',
    to_version TEXT DEFAULT '',
    mode TEXT DEFAULT 'manual',
    status TEXT NOT NULL,
    message TEXT DEFAULT '',
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS login_attempts (
    ip TEXT NOT NULL,
    ts REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_login_attempts_ip ON login_attempts(ip);
CREATE TABLE IF NOT EXISTS audit_log (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ts TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    username TEXT DEFAULT '',
    ip TEXT DEFAULT '',
    action TEXT NOT NULL,
    target TEXT DEFAULT '',
    detail TEXT DEFAULT '',
    ok INTEGER DEFAULT 1
);
CREATE TABLE IF NOT EXISTS resource_samples (
    ts INTEGER NOT NULL,
    container TEXT NOT NULL,
    cpu_pct REAL DEFAULT 0,
    mem_bytes INTEGER DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_resource_samples ON resource_samples(container, ts);
`

// Cột thêm dần qua các bản (thứ tự giữ như bản Python).
var addedColumns = []struct{ table, col, ddl string }{
	{"users", "totp_secret", "TEXT DEFAULT ''"},
	{"users", "totp_enabled", "INTEGER DEFAULT 0"},
	{"users", "totp_last_step", "INTEGER DEFAULT 0"},
	{"users", "backup_codes", "TEXT DEFAULT '[]'"},
	{"users", "totp_pending", "TEXT DEFAULT ''"},
	{"users", "role", "TEXT DEFAULT 'admin'"}, // 0.22: tài khoản cũ (trước 0.22) là Quản trị
	{"users", "disabled", "INTEGER DEFAULT 0"},
	{"users", "session_ver", "INTEGER DEFAULT 1"},
	{"users", "last_login", "TEXT DEFAULT ''"},
	{"users", "last_ip", "TEXT DEFAULT ''"},
	{"users", "created_by", "TEXT DEFAULT ''"},
	{"users", "auth_source", "TEXT DEFAULT 'local'"}, // 0.23 SSO
	{"users", "oidc_sub", "TEXT DEFAULT ''"},
	{"users", "email", "TEXT DEFAULT ''"},
	{"update_cache", "target_tag", "TEXT DEFAULT ''"},
	{"update_cache", "channels", "TEXT DEFAULT ''"},
	{"update_cache", "first_seen", "TEXT DEFAULT ''"}, // 0.20
	{"update_cache", "first_seen_key", "TEXT DEFAULT ''"},
	{"app_prefs", "policy", "TEXT DEFAULT ''"},
	{"app_prefs", "last_auto", "TEXT DEFAULT ''"},
	{"update_history", "log", "TEXT DEFAULT ''"},
}

// Open mở (tạo nếu chưa có) <dataDir>/appmanager.db với WAL + chờ khoá 15 s như bản Python.
func Open(dataDir string) (*DB, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dataDir, "appmanager.db")
	dsn := "file:" + path + "?_pragma=busy_timeout(15000)&_pragma=journal_mode(WAL)&_pragma=secure_delete(ON)"
	sqldb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	sqldb.SetMaxOpenConns(8)
	if err := sqldb.Ping(); err != nil {
		sqldb.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	d := &DB{DB: sqldb, Path: path}
	d.tighten()
	return d, nil
}

// PathDir là thư mục chứa appmanager.db.
func (d *DB) PathDir() string { return filepath.Dir(d.Path) }

// tighten: thư mục dữ liệu 0700, file DB (và WAL) 0600.
func (d *DB) tighten() {
	dir := filepath.Dir(d.Path)
	_ = os.Chmod(dir, 0o700)
	for _, p := range []string{d.Path, d.Path + "-wal", d.Path + "-shm"} {
		_ = os.Chmod(p, 0o600)
	}
}

// RandomHex = secrets.token_hex(n).
func RandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Init = init_db(): tạo bảng, thêm cột thiếu, session_secret, cài đặt mặc định, RESET_AUTH.
func (d *DB) Init(resetAuth bool) error {
	ctx := context.Background()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return fmt.Errorf("create tables: %w", err)
	}
	cols := map[string]map[string]bool{}
	for _, a := range addedColumns {
		if cols[a.table] == nil {
			have, err := tableColumns(tx, a.table)
			if err != nil {
				return err
			}
			cols[a.table] = have
		}
		if !cols[a.table][a.col] {
			if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", a.table, a.col, a.ddl)); err != nil {
				return fmt.Errorf("add column %s.%s: %w", a.table, a.col, err)
			}
			cols[a.table][a.col] = true
		}
	}
	var n int
	if err := tx.QueryRow("SELECT COUNT(*) FROM settings WHERE key = 'session_secret'").Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err := tx.Exec("INSERT INTO settings (key, value) VALUES ('session_secret', ?)", RandomHex(32)); err != nil {
			return err
		}
	}
	for _, kv := range DefaultSettings {
		if _, err := tx.Exec("INSERT OR IGNORE INTO settings (key, value) VALUES (?, ?)", kv[0], kv[1]); err != nil {
			return err
		}
	}
	// FIX-05: bản Python xoá MỌI tài khoản ở MỖI lần khởi động khi RESET_AUTH=true còn để trong compose → quên xoá biến là
	// mất tài khoản (kể cả Quản trị vừa tạo lại) sau mỗi lần khởi động lại / cập nhật. Bản Go chỉ xoá 1 lần cho mỗi lần bật:
	// đánh dấu setting reset_auth_applied; khởi động KHÔNG có RESET_AUTH thì bỏ dấu (lần bật sau lại có tác dụng).
	if resetAuth {
		var applied int
		tx.QueryRow("SELECT COUNT(*) FROM settings WHERE key = 'reset_auth_applied'").Scan(&applied)
		if applied == 0 {
			if _, err := tx.Exec("DELETE FROM users"); err != nil {
				return err
			}
			if _, err := tx.Exec("UPDATE settings SET value = ? WHERE key = 'session_secret'", RandomHex(32)); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO settings (key, value) VALUES ('reset_auth_applied', datetime('now'))"); err != nil {
				return err
			}
			d.ResetApplied = true
		}
	} else if _, err := tx.Exec("DELETE FROM settings WHERE key = 'reset_auth_applied'"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.tighten()
	return nil
}

type queryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func tableColumns(q queryer, table string) (map[string]bool, error) {
	rows, err := q.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// Row là một dòng dạng dict (giống dict(sqlite3.Row)): INTEGER → int64, REAL → float64, TEXT → string, NULL → nil.
type Row map[string]any

// QueryRows chạy câu SELECT và trả []Row giữ thứ tự cột trong Cols.
func (d *DB) QueryRows(query string, args ...any) ([]Row, error) {
	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []Row
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		r := make(Row, len(cols))
		for i, c := range cols {
			v := vals[i]
			switch x := v.(type) {
			case []byte:
				v = string(x)
			case time.Time: // driver đổi cột khai báo TIMESTAMP / DATETIME thành giờ; Python (sqlite3) trả nguyên chuỗi
				v = pyTimestamp(x)
			}
			r[c] = v
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// pyTimestamp trả lại chuỗi như SQLite lưu (CURRENT_TIMESTAMP: "2006-01-02 15:04:05", phần lẻ giây nếu có).
func pyTimestamp(t time.Time) string {
	return t.Format("2006-01-02 15:04:05.999999999")
}

// QueryRow1 = fetchone() dạng dict (nil nếu không có).
func (d *DB) QueryRow1(query string, args ...any) (Row, error) {
	rows, err := d.QueryRows(query, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// Str lấy chuỗi từ Row ("" nếu NULL / không có).
func (r Row) Str(k string) string {
	switch v := r[k].(type) {
	case string:
		return v
	case nil:
		return ""
	case int64:
		return fmt.Sprint(v)
	case float64:
		return fmt.Sprint(v)
	}
	return fmt.Sprint(r[k])
}

// Int lấy số nguyên từ Row (0 nếu NULL).
func (r Row) Int(k string) int64 {
	switch v := r[k].(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	case string:
		var n int64
		fmt.Sscan(strings.TrimSpace(v), &n)
		return n
	}
	return 0
}
