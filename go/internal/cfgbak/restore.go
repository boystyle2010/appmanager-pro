package cfgbak

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// jl = _jl(raw): danh sách JSON trong một setting (sai → []).
func jl(raw any) []any {
	if !pyx.Truthy(raw) {
		raw = "[]"
	}
	s, ok := raw.(string)
	if !ok {
		return []any{}
	}
	v, err := jsonx.Loads([]byte(s))
	if l, ok := v.([]any); err == nil && ok {
		return l
	}
	return []any{}
}

func obj(v any) jsonx.Ordered {
	o, _ := v.(jsonx.Ordered)
	return o
}

func or(v any, def any) any {
	if pyx.Truthy(v) {
		return v
	}
	return def
}

// Summary = summary(data): tóm tắt từng phần để xem trước (không có bí mật). Phần tử không phải object (file sửa tay):
// Python lỗi 500, bản Go coi như object rỗng (FIX-16).
func Summary(data jsonx.Ordered) jsonx.Ordered {
	s := jsonx.Ordered{}
	if v, ok := data.Get("accounts"); ok {
		list, _ := v.([]any)
		items := []any{}
		admins := int64(0)
		for _, x := range list {
			u := obj(x)
			role := or(get(u, "role"), "admin")
			sso := jsonEqStr(or(get(u, "auth_source"), "local"), "oidc") || pyx.Truthy(get(u, "oidc_sub"))
			items = append(items, jsonx.Ordered{{Key: "username", Val: get(u, "username")}, {Key: "role", Val: role},
				{Key: "disabled", Val: pyx.Truthy(get(u, "disabled"))}, {Key: "sso", Val: sso}})
			if jsonEqStr(role, "admin") && !pyx.Truthy(get(u, "disabled")) {
				admins++
			}
		}
		s = s.Set("accounts", jsonx.Ordered{{Key: "count", Val: int64(pyLen(v))}, {Key: "items", Val: items}, {Key: "admins", Val: admins}})
	}
	if v, ok := data.Get("sso"); ok {
		c := jsonx.Ordered{}
		raw := or(get(obj(v), "oidc_config"), "{}")
		if rs, ok := raw.(string); ok {
			if p, err := jsonx.Loads([]byte(rs)); err == nil {
				c = obj(p)
			}
		}
		count := int64(0)
		if pyx.Truthy(get(c, "issuer")) {
			count = 1
		}
		s = s.Set("sso", jsonx.Ordered{{Key: "count", Val: count}, {Key: "enabled", Val: pyx.Truthy(get(c, "enabled"))},
			{Key: "label", Val: or(get(c, "label"), "")}, {Key: "issuer", Val: or(get(c, "issuer"), "")}})
	}
	listPart := func(sec, key string, item func(x jsonx.Ordered) string) {
		v, ok := data.Get(sec)
		if !ok {
			return
		}
		l := jl(get(obj(v), key))
		items := []any{}
		for _, x := range l {
			items = append(items, item(obj(x)))
		}
		s = s.Set(sec, jsonx.Ordered{{Key: "count", Val: int64(len(l))}, {Key: "items", Val: items}})
	}
	str := func(o jsonx.Ordered, k string) string { return pyx.Str(get(o, k)) }
	listPart("tokens", "api_tokens", func(x jsonx.Ordered) string { return str(x, "name") + " (" + str(x, "scope") + ")" })
	listPart("notify", "notify_channels", func(x jsonx.Ordered) string {
		return pyx.Str(or(get(x, "name"), get(x, "type"))) + " (" + str(x, "type") + ")"
	})
	listPart("servers", "remote_servers", func(x jsonx.Ordered) string { return str(x, "name") + " — " + str(x, "url") })
	listPart("registry", "registry_logins", func(x jsonx.Ordered) string { return str(x, "registry") + " (" + str(x, "username") + ")" })
	if v, ok := data.Get("app_rules"); ok {
		list, _ := v.([]any)
		items := []any{}
		for i, x := range list {
			if i >= 50 {
				break
			}
			items = append(items, get(obj(x), "container_name"))
		}
		s = s.Set("app_rules", jsonx.Ordered{{Key: "count", Val: int64(pyLen(v))}, {Key: "items", Val: items}})
	}
	if v, ok := data.Get("settings"); ok {
		o := obj(v)
		keys := make([]string, 0, len(o))
		for _, kv := range o {
			keys = append(keys, kv.Key)
		}
		sort.Strings(keys)
		items := make([]any, len(keys))
		for i, k := range keys {
			items[i] = k
		}
		s = s.Set("settings", jsonx.Ordered{{Key: "count", Val: int64(pyLen(v))}, {Key: "items", Val: items}})
	}
	return s
}

func pyLen(v any) int {
	switch x := v.(type) {
	case []any:
		return len(x)
	case jsonx.Ordered:
		return len(x)
	case string:
		return len([]rune(x))
	}
	return 0
}

// sqlValue: giá trị JSON → tham số SQLite như sqlite3 của Python (bool → 0 / 1); object / mảng → lỗi (Python 500).
func sqlValue(v any) (any, error) {
	switch x := v.(type) {
	case nil, string:
		return x, nil
	case bool:
		if x {
			return int64(1), nil
		}
		return int64(0), nil
	case json.Number:
		if !strings.ContainsAny(string(x), ".eE") {
			n, err := x.Int64()
			if err != nil {
				return nil, errInternal
			}
			return n, nil
		}
		f, err := x.Float64()
		if err != nil {
			return nil, errInternal
		}
		return f, nil
	case int64, float64:
		return x, nil
	}
	return nil, errInternal
}

// Restore = restore(data, sections, password, app_version): kiểm tra, tự lưu cấu hình hiện tại, ghi các phần đã chọn
// trong MỘT giao dịch. Trả {"restored": {phần: số mục}, "safety_backup": tên file}.
func (s *Service) Restore(data jsonx.Ordered, sections []string, password, appVersion string) (jsonx.Ordered, error) {
	var chosen []string
	for _, sec := range Sections {
		if _, ok := data.Get(sec); ok && contains(sections, sec) {
			chosen = append(chosen, sec)
		}
	}
	if len(chosen) == 0 {
		return nil, errf("Choose at least one part to restore")
	}
	if contains(chosen, "accounts") {
		users, ok := get(data, "accounts").([]any)
		if !ok || len(users) == 0 {
			return nil, errf("The backup has no accounts")
		}
		hasAdmin := false
		seen := map[string]bool{}
		for _, x := range users {
			u, ok := x.(jsonx.Ordered)
			if !ok {
				return nil, errInternal
			}
			if jsonEqStr(or(get(u, "role"), "admin"), "admin") && !pyx.Truthy(get(u, "disabled")) {
				hasAdmin = true
			}
		}
		if !hasAdmin {
			return nil, errf("The backup has no active administrator; accounts not restored")
		}
		for _, x := range users {
			n := strings.ToLower(pyx.Str(or(get(x.(jsonx.Ordered), "username"), "")))
			if n == "" || seen[n] {
				return nil, errf("The backup has duplicate or empty user names")
			}
			seen[n] = true
		}
	}
	safety, err := s.safetyBackup(password, appVersion)
	if err != nil {
		return nil, err
	}
	report := jsonx.Ordered{}
	tx, err := s.DB.BeginTx(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	insert := func(table string, row jsonx.Ordered, fields []string) error {
		args := make([]any, len(fields))
		for i, f := range fields {
			v, err := sqlValue(get(row, f))
			if err != nil {
				return err
			}
			args[i] = v
		}
		ph := strings.TrimSuffix(strings.Repeat("?, ", len(fields)), ", ")
		_, err := tx.Exec("INSERT INTO "+table+" ("+strings.Join(fields, ", ")+") VALUES ("+ph+")", args...)
		return err
	}
	for _, sec := range chosen {
		switch sec {
		case "accounts":
			cols, err := s.columns("users")
			if err != nil {
				return nil, err
			}
			if _, err := tx.Exec("DELETE FROM users"); err != nil {
				return nil, err
			}
			users := get(data, "accounts").([]any)
			for _, x := range users {
				u := x.(jsonx.Ordered)
				held := map[string]string{}
				if s.DB.Secrets != nil {
					for _, col := range []string{"totp_secret", "totp_pending"} {
						held[col] = pyx.Str(or(get(u, col), ""))
						if held[col] != "" {
							u = u.Set(col, "")
						}
					}
				}
				var fields []string
				for _, f := range userFields {
					if _, has := u.Get(f); has && cols[f] {
						fields = append(fields, f)
					}
				}
				if err := insert("users", u, fields); err != nil {
					return nil, err
				}
				if err := s.sealUser(tx, pyx.Str(or(get(u, "username"), "")), held); err != nil {
					return nil, err
				}
			}
			report = report.Set(sec, int64(len(users)))
		case "app_rules":
			cols, err := s.columns("app_prefs")
			if err != nil {
				return nil, err
			}
			if _, err := tx.Exec("DELETE FROM app_prefs"); err != nil {
				return nil, err
			}
			rules, ok := get(data, "app_rules").([]any)
			if !ok {
				return nil, errInternal
			}
			for _, x := range rules {
				r, ok := x.(jsonx.Ordered)
				if !ok {
					return nil, errInternal
				}
				var fields []string
				for _, kv := range r {
					if cols[kv.Key] && !contains(fields, kv.Key) {
						fields = append(fields, kv.Key)
					}
				}
				if !contains(fields, "container_name") {
					continue
				}
				if err := insert("app_prefs", r, fields); err != nil {
					return nil, err
				}
			}
			report = report.Set(sec, int64(len(rules)))
		default:
			raw := get(data, sec)
			vals, ok := raw.(jsonx.Ordered)
			if !ok && pyx.Truthy(raw) {
				return nil, errInternal
			}
			n := int64(0)
			allowed := SettingSections[sec]
			for _, kv := range vals {
				if contains(allowed, kv.Key) {
					n++
				}
			}
			for _, k := range allowed { // khoá có trong máy nhưng không có trong file → giữ nguyên (file bản cũ)
				if v, ok := vals.Get(k); ok {
					stored := pyx.Str(v)
					if s.DB.Secrets != nil {
						sealed, err := s.DB.Secrets.SealSetting(k, stored)
						if err != nil {
							return nil, err
						}
						stored = sealed
					}
					if _, err := tx.Exec("INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
						k, stored); err != nil {
						return nil, err
					}
				}
			}
			report = report.Set(sec, n)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return jsonx.Ordered{{Key: "restored", Val: report}, {Key: "safety_backup", Val: safety}}, nil
}

// sealUser ghi totp đã bọc sau khi có id. INSERT chỉ ghi chuỗi rỗng, nên WAL không có bản rõ.
func (s *Service) sealUser(tx *sql.Tx, name string, held map[string]string) error {
	if s.DB.Secrets == nil || len(held) == 0 {
		return nil
	}
	var id int64
	if err := tx.QueryRow("SELECT id FROM users WHERE username = ?", name).Scan(&id); err != nil {
		return err
	}
	pk := strconv.FormatInt(id, 10)
	for _, col := range []string{"totp_secret", "totp_pending"} {
		plain := held[col]
		sealed, err := s.DB.Secrets.SealUser(pk, col, plain)
		if err != nil {
			return err
		}
		if sealed == plain {
			continue
		}
		if _, err := tx.Exec("UPDATE users SET "+col+" = ? WHERE id = ?", sealed, id); err != nil {
			return err
		}
	}
	return nil
}

// SecretCount = secret_count(): số bí mật đang có giá trị trong file (chỉ đếm; mã băm mật khẩu / Token không tính).
func SecretCount(data jsonx.Ordered, channelFields map[string][]string) int64 {
	n := int64(0)
	add := func(v any) {
		if pyx.Truthy(v) {
			n++
		}
	}
	raw := func(sec, key string) any { return get(obj(get(data, sec)), key) }
	inner := func(sec, key string) jsonx.Ordered {
		s, _ := raw(sec, key).(string)
		v, _ := jsonx.Loads([]byte(s))
		return obj(v)
	}
	users, _ := get(data, "accounts").([]any)
	for _, u := range users {
		add(get(obj(u), "totp_secret"))
	}
	add(raw("settings", "github_token"))
	add(get(inner("sso", "oidc_config"), "client_secret"))
	add(get(inner("sso", "homeos_link"), "secret"))
	if len(inner("notify", "webpush_vapid")) > 0 {
		n++
	}
	for _, x := range append(jl(raw("servers", "remote_servers")), jl(raw("registry", "registry_logins"))...) {
		add(get(obj(x), "token"))
	}
	for _, x := range jl(raw("notify", "notify_channels")) {
		c := obj(x)
		kind, _ := get(c, "type").(string)
		for _, f := range channelFields[kind] {
			add(get(obj(get(c, "config")), f))
		}
	}
	return n
}
