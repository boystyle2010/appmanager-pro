package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// GetSetting = get_setting(key, default).
func (d *DB) GetSetting(key, def string) string {
	var v string
	err := d.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if err != nil {
		return def
	}
	return v
}

// HasSetting cho biết khoá có trong bảng không.
func (d *DB) HasSetting(key string) bool {
	var v string
	return !errors.Is(d.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&v), sql.ErrNoRows)
}

// SetSetting = set_setting(key, value).
func (d *DB) SetSetting(key, value string) error {
	_, err := d.Exec("INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	return err
}

// RotateSessionSecret đổi khoá phiên → mọi phiên đăng nhập cũ hết hiệu lực.
func (d *DB) RotateSessionSecret() error { return d.SetSetting("session_secret", RandomHex(32)) }

func (d *DB) settingBool(key, def string) bool {
	return strings.ToLower(d.GetSetting(key, def)) == "true"
}

// settingInt = int(get_setting(k, def) or def): chuỗi rỗng → mặc định; chuỗi không phải số → lỗi như Python (ValueError).
func (d *DB) settingInt(key string, def int) (int, error) {
	v := d.GetSetting(key, strconv.Itoa(def))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0, fmt.Errorf("setting %s: invalid integer %q", key, v)
	}
	return n, nil
}

// PublicSettings = get_public_settings() (thứ tự khoá như Python).
func (d *DB) PublicSettings() (map[string]any, error) {
	out := map[string]any{}
	ints := []struct {
		k   string
		def int
	}{{"check_interval_hours", 6}, {"health_wait_seconds", 25}, {"auto_prune_weekday", 6},
		{"backup_max_mb", 2048}, {"backup_file_max_mb", 50}, {"backup_keep", 3}}
	for _, it := range ints {
		n, err := d.settingInt(it.k, it.def)
		if err != nil {
			return nil, err
		}
		out[it.k] = n
	}
	out["auto_update_enabled"] = d.settingBool("auto_update_enabled", "false")
	out["auto_update_time"] = d.GetSetting("auto_update_time", "03:30")
	out["prune_old_images"] = d.settingBool("prune_old_images", "true")
	out["auto_rollback"] = d.settingBool("auto_rollback", "true")
	out["auto_prune_enabled"] = d.settingBool("auto_prune_enabled", "false")
	out["auto_prune_freq"] = d.GetSetting("auto_prune_freq", "weekly")
	out["auto_prune_time"] = d.GetSetting("auto_prune_time", "04:00")
	out["auto_prune_images"] = d.GetSetting("auto_prune_images", "dangling")
	out["auto_prune_cache"] = d.settingBool("auto_prune_cache", "true")
	out["auto_prune_last"] = d.GetSetting("auto_prune_last", "")
	out["backup_before_update"] = d.settingBool("backup_before_update", "true")
	out["has_github_token"] = strings.TrimSpace(d.GetSetting("github_token", "")) != ""
	return out, nil
}
