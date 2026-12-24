package db

import (
	"log/slog"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"

	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// GetSetting = get_setting(key, default). Ô bí mật được mở trước khi trả.
func (d *DB) GetSetting(key, def string) string {
	var v string
	err := d.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if err != nil {
		return def
	}
	if d.Secrets != nil {
		opened, err := d.Secrets.OpenSetting(key, v)
		if err != nil {
			slog.Warn("cannot open sealed setting", "key", key, "err", err)
			return def
		}
		v = opened
	}
	return v
}

// HasSetting cho biết khoá có trong bảng không.
func (d *DB) HasSetting(key string) bool {
	var v string
	return !errors.Is(d.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&v), sql.ErrNoRows)
}

// SetSetting = set_setting(key, value). Ô bí mật được bọc trước khi ghi.
func (d *DB) SetSetting(key, value string) error {
	if d.Secrets != nil {
		sealed, err := d.Secrets.SealSetting(key, value)
		if err != nil {
			return err
		}
		value = sealed
	}
	_, err := d.Exec("INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	return err
}

// SecretsSealed đọc dấu plaintext. true = đã bọc, nút chuyển về kênh Python phải chặn.
func (d *DB) SecretsSealed() bool {
	var v string
	err := d.QueryRow("SELECT value FROM settings WHERE key = 'secrets_sealed'").Scan(&v)
	return err == nil && v == "1"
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

// PublicSettings = get_public_settings() (thứ tự khoá như Python). Số trong setting hỏng → lỗi (Python: ValueError → 500).
func (d *DB) PublicSettings() (jsonx.Ordered, error) {
	out := jsonx.Ordered{}
	add := func(k string, v any) { out = append(out, jsonx.KV{Key: k, Val: v}) }
	var err error
	intOf := func(k string, def int) int {
		n, e := d.settingInt(k, def)
		if e != nil && err == nil {
			err = e
		}
		return n
	}
	add("check_interval_hours", intOf("check_interval_hours", 6))
	add("auto_update_enabled", d.settingBool("auto_update_enabled", "false"))
	add("auto_update_time", d.GetSetting("auto_update_time", "03:30"))
	add("prune_old_images", d.settingBool("prune_old_images", "true"))
	add("auto_rollback", d.settingBool("auto_rollback", "true"))
	add("health_wait_seconds", intOf("health_wait_seconds", 25))
	add("auto_prune_enabled", d.settingBool("auto_prune_enabled", "false"))
	add("auto_prune_freq", d.GetSetting("auto_prune_freq", "weekly"))
	add("auto_prune_weekday", intOf("auto_prune_weekday", 6))
	add("auto_prune_time", d.GetSetting("auto_prune_time", "04:00"))
	add("auto_prune_images", d.GetSetting("auto_prune_images", "dangling"))
	add("auto_prune_cache", d.settingBool("auto_prune_cache", "true"))
	add("auto_prune_last", d.GetSetting("auto_prune_last", ""))
	add("backup_before_update", d.settingBool("backup_before_update", "true"))
	add("backup_max_mb", intOf("backup_max_mb", 2048))
	add("backup_file_max_mb", intOf("backup_file_max_mb", 50))
	add("backup_keep", intOf("backup_keep", 3))
	add("has_github_token", strings.TrimSpace(d.GetSetting("github_token", "")) != "")
	if err != nil {
		return nil, err
	}
	return out, nil
}
