package db

import (
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"

	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func open(t *testing.T) *DB {
	t.Helper()
	d, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestInitIdempotentAndSecretKept(t *testing.T) {
	d := open(t)
	s1 := d.GetSetting("session_secret", "")
	if len(s1) != 64 {
		t.Fatalf("session_secret %q", s1)
	}
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	if d.GetSetting("session_secret", "") != s1 {
		t.Fatal("secret changed on second init")
	}
	if d.GetSetting("backup_keep", "") != "3" {
		t.Fatal("default setting missing")
	}
	d.SetSetting("backup_keep", "7")
	d.Init(false)
	if d.GetSetting("backup_keep", "") != "7" {
		t.Fatal("init overwrote a user setting")
	}
	// RESET_AUTH: xoá tài khoản + đổi khoá phiên, giữ cài đặt khác
	d.Exec("INSERT INTO users (username, password_hash) VALUES ('a', 'x')")
	if err := d.Init(true); err != nil {
		t.Fatal(err)
	}
	if ok, _ := d.HasAdminUser(); ok {
		t.Fatal("users not cleared")
	}
	if d.GetSetting("session_secret", "") == s1 || d.GetSetting("backup_keep", "") != "7" {
		t.Fatal("reset auth wrong")
	}
}

// Cơ sở dữ liệu kiểu cũ (trước 0.16: users không có role / session_ver…) → thêm cột, tài khoản cũ là Quản trị.
func TestLegacyMigration(t *testing.T) {
	dir := t.TempDir()
	raw, _ := sql.Open("sqlite", "file:"+filepath.Join(dir, "appmanager.db"))
	_, err := raw.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE NOT NULL,
		password_hash TEXT NOT NULL, created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
		INSERT INTO users (username, password_hash) VALUES ('Admin', 'h');
		CREATE TABLE update_cache (container_name TEXT PRIMARY KEY, image TEXT, local_digest TEXT, remote_digest TEXT,
		current_version TEXT, remote_version TEXT, has_update INTEGER DEFAULT 0, source_url TEXT DEFAULT '',
		changelog TEXT DEFAULT '', release_tag TEXT DEFAULT '', release_url TEXT DEFAULT '', published_at TEXT DEFAULT '',
		checked_at TEXT DEFAULT '', error TEXT DEFAULT '');`)
	raw.Close()
	if err != nil {
		t.Fatal(err)
	}
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	u, err := d.UserByName("admin") // không phân biệt hoa thường
	if err != nil || u == nil {
		t.Fatalf("user: %v %v", u, err)
	}
	if u.Str("role") != "admin" || u.Int("session_ver") != 1 || u.Str("auth_source") != "local" || u.Str("backup_codes") != "[]" {
		t.Fatalf("defaults wrong: %v", u)
	}
	cols, _ := tableColumns(d, "update_cache")
	for _, c := range []string{"target_tag", "channels", "first_seen", "first_seen_key"} {
		if !cols[c] {
			t.Fatalf("missing %s", c)
		}
	}
}

func TestAuditAndHistory(t *testing.T) {
	d := open(t)
	long := ""
	for i := 0; i < 300; i++ {
		long += "é"
	}
	if err := d.AddAudit("login", "bob", "1.2.3.4", long, "d", false); err != nil {
		t.Fatal(err)
	}
	rows, _ := d.AuditLog(10, "bob")
	if len(rows) != 1 || len([]rune(rows[0].Str("target"))) != 200 || rows[0].Int("ok") != 0 {
		t.Fatalf("audit: %v", rows)
	}
	if rows, _ := d.AuditLog(10, "alice"); len(rows) != 0 {
		t.Fatal("filter by user")
	}
	d.AddUpdateHistory("c", "C", "1", "2", "manual", "success", "ok")
	id, _ := d.LastUpdateHistoryID()
	d.AttachUpdateLog("c", id-1, "line\n")
	h, _ := d.UpdateHistory(5)
	if len(h) != 1 || h[0]["has_log"] != true {
		t.Fatalf("history %v", h)
	}
	l, _ := d.UpdateLog(id)
	if l.Str("log") != "line\n" {
		t.Fatalf("log %v", l)
	}
	n, _, _ := d.CountRecentFailures("9.9.9.9", 900)
	d.AddLoginFailure("9.9.9.9")
	d.AddLoginFailure("9.9.9.9")
	n2, first, _ := d.CountRecentFailures("9.9.9.9", 900)
	if n != 0 || n2 != 2 || first == 0 {
		t.Fatalf("failures %d %d %v", n, n2, first)
	}
	d.ClearLoginFailures("9.9.9.9")
	if n3, _, _ := d.CountRecentFailures("9.9.9.9", 900); n3 != 0 {
		t.Fatal("clear")
	}
	ps, err := d.PublicSettings()
	if err != nil || pv(ps, "check_interval_hours") != 6 || pv(ps, "has_github_token") != false || pv(ps, "auto_prune_freq") != "weekly" || ps[0].Key != "check_interval_hours" {
		t.Fatalf("public settings %v %v", ps, err)
	}
}

func pv(o jsonx.Ordered, k string) any {
	v, _ := o.Get(k)
	return v
}

func TestDBFileMode(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("db mode %o", st.Mode().Perm())
	}
	dst, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if dst.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %o", dst.Mode().Perm())
	}
}
