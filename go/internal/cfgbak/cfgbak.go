// Package cfgbak = app/core/config_backup.py: sao lưu / khôi phục CẤU HÌNH AppManager ra file `.ampbak` mã hoá bằng mật
// khẩu (scrypt N=2^15 r=8 p=1 + AES-256-GCM, phần đầu là AAD, nội dung nén zlib). File do bản Python tạo mở được ở bản
// Go và ngược lại (cùng định dạng JSON, cùng cách dựng AAD: json.dumps(header, sort_keys=True, separators=(",", ":"))).
package cfgbak

import (
	"bytes"
	"compress/zlib"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/scrypt"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

const (
	Format     = "appmanager-config"
	Version    = 1
	MaxFile    = 20 * 1024 * 1024
	maxInflate = 32 * 1024 * 1024
	SafetyKeep = 5
	scryptN    = 1 << 15
	scryptR    = 8
	scryptP    = 1
)

// Sections = SECTIONS (thứ tự hiển thị / khôi phục).
var Sections = []string{"accounts", "sso", "tokens", "notify", "servers", "registry", "app_rules", "settings"}

// SettingSections = SETTING_SECTIONS: phần cấu hình → khoá settings thuộc phần đó (accounts / app_rules là bảng riêng).
var SettingSections = map[string][]string{
	"settings": {"check_interval_hours", "auto_update_enabled", "auto_update_time", "prune_old_images", "github_token",
		"auto_rollback", "health_wait_seconds", "backup_before_update", "backup_max_mb", "backup_file_max_mb",
		"backup_keep", "auto_prune_enabled", "auto_prune_freq", "auto_prune_time", "auto_prune_weekday",
		"auto_prune_images", "auto_prune_cache", "update_all_excluded", "vuln_settings", "vuln_ack"},
	"notify": {"notify_channels", "notify_lang", "notify_quiet_enabled", "notify_quiet_start", "notify_quiet_end",
		"notify_disk_pct", "notify_known_events", "webpush_vapid", "webpush_subs"},
	"sso":      {"oidc_config", "homeos_link"},
	"tokens":   {"api_tokens"},
	"servers":  {"remote_servers"},
	"registry": {"registry_logins"},
}

var userFields = []string{"username", "password_hash", "totp_secret", "totp_enabled", "totp_last_step", "backup_codes", "totp_pending",
	"role", "disabled", "session_ver", "last_login", "last_ip", "created_by", "created_at", "auth_source", "oidc_sub", "email"}

// Error = ConfigError (câu lỗi hiện cho người dùng, 400).
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func errf(m string) error { return &Error{m} }

var (
	errDamaged       = errf("The file is damaged")
	ErrWrongPassword = errf("Wrong password, or the file was damaged / changed")
	errNotAmp        = errf("This is not an AppManager configuration backup (.ampbak)")
	errNoKdf         = errf("Unsupported encryption in this file")
	errBadKdf        = errf("Unsupported key settings in this file")
	errInternal      = errors.New("config restore: invalid data") // Python: lỗi 500
)

// Service gom DB + thư mục dữ liệu (bản tự lưu trước khi khôi phục nằm ở <data>/config-backups).
type Service struct {
	DB   *db.DB
	Dir  string
	Now  func() time.Time
	Host func() string
}

// New tạo Service.
func New(d *db.DB, dataDir string) *Service {
	return &Service{DB: d, Dir: dataDir, Now: time.Now, Host: func() string { h, _ := os.Hostname(); return h }}
}

// SafetyDir = SAFETY_DIR.
func (s *Service) SafetyDir() string { return filepath.Join(s.Dir, "config-backups") }

func contains(list []string, x string) bool {
	for _, v := range list {
		if v == x {
			return true
		}
	}
	return false
}

// rows đọc bảng giữ thứ tự cột như dict(sqlite3.Row).
func (s *Service) rows(q string) ([]any, error) {
	rs, err := s.DB.Query(q)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	cols, err := rs.Columns()
	if err != nil {
		return nil, err
	}
	out := []any{}
	for rs.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			return nil, err
		}
		o := make(jsonx.Ordered, len(cols))
		for i, c := range cols {
			v := vals[i]
			switch x := v.(type) {
			case []byte:
				v = string(x)
			case time.Time:
				v = x.Format("2006-01-02 15:04:05.999999999")
			case int:
				v = int64(x)
			}
			o[i] = jsonx.KV{Key: c, Val: v}
		}
		out = append(out, o)
	}
	return out, rs.Err()
}

func getOrdered(o jsonx.Ordered, k string) any {
	v, _ := o.Get(k)
	return v
}

func (s *Service) columns(table string) (map[string]bool, error) {
	rs, err := s.DB.QueryRows("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rs {
		out[r.Str("name")] = true
	}
	return out, nil
}

// Collect = collect(sections): nil / rỗng = mọi phần; giữ thứ tự (và bỏ trùng) như dict của Python.
func (s *Service) Collect(sections []string) (jsonx.Ordered, error) {
	if len(sections) == 0 {
		sections = Sections
	}
	out := jsonx.Ordered{}
	for _, sec := range sections {
		if !contains(Sections, sec) {
			continue
		}
		switch sec {
		case "accounts":
			cols, err := s.columns("users")
			if err != nil {
				return nil, err
			}
			var fields []string
			for _, f := range userFields {
				if cols[f] {
					fields = append(fields, f)
				}
			}
			v, err := s.rows("SELECT " + strings.Join(fields, ", ") + " FROM users ORDER BY id")
			if err != nil {
				return nil, err
			}
			if s.DB.Secrets != nil {
				for i, item := range v {
					o, ok := item.(jsonx.Ordered)
					if !ok {
						continue
					}
					u, err := s.DB.UserByName(pyx.Str(getOrdered(o, "username")))
					if err != nil {
						return nil, err
					}
					if u == nil {
						continue
					}
					o = o.Set("totp_secret", u.Str("totp_secret"))
					o = o.Set("totp_pending", u.Str("totp_pending"))
					v[i] = o
				}
			}
			out = out.Set(sec, v)
		case "app_rules":
			v, err := s.rows("SELECT * FROM app_prefs ORDER BY container_name")
			if err != nil {
				return nil, err
			}
			out = out.Set(sec, v)
		default:
			vals := jsonx.Ordered{}
			for _, k := range SettingSections[sec] {
				if s.DB.HasSetting(k) {
					vals = vals.Set(k, s.DB.GetSetting(k, ""))
				}
			}
			out = out.Set(sec, vals)
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- mã hoá

// deriveKey = _key(): kiểm giới hạn như bản Python (n > 2^20, r > 16, p > 4 → ConfigError) rồi như OpenSSL (lỗi →
// "Wrong password…").
func deriveKey(password string, salt []byte, kdf jsonx.Ordered) ([]byte, error) {
	nv, ok1 := kdf.Get("n")
	rv, ok2 := kdf.Get("r")
	pv, ok3 := kdf.Get("p")
	if !ok1 || !ok2 || !ok3 {
		return nil, ErrWrongPassword // FIX-16: Python KeyError → 500
	}
	n, ok1 := pyx.Int(nv)
	r, ok2 := pyx.Int(rv)
	p, ok3 := pyx.Int(pv)
	if !ok1 || !ok2 || !ok3 {
		return nil, ErrWrongPassword
	}
	if n > 1<<20 || r > 16 || p > 4 { // chặn file cố tình làm treo máy
		return nil, errBadKdf
	}
	// hashlib.scrypt (OpenSSL, maxmem 256 MiB): n là luỹ thừa của 2 ≥ 2, r / p ≥ 1, n < 2^(16r), bộ nhớ ≤ maxmem.
	if n < 2 || n&(n-1) != 0 || r < 1 || p < 1 || (16*r < 63 && n >= int64(1)<<(16*r)) ||
		128*r*(n+2)+128*r*p > 256*1024*1024 {
		return nil, ErrWrongPassword // số âm: Python OverflowError → 500 (FIX-16)
	}
	return scrypt.Key([]byte(password), salt, int(n), int(r), int(p), 32)
}

var compactASCII = jsonx.Options{EnsureASCII: true, ItemSep: ",", KeySep: ":"}

// normNumbers viết lại số như json.loads → json.dumps của Python (1.0 giữ 1.0, 1e2 → 100.0, -0 → 0).
func normNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if !strings.ContainsAny(string(x), ".eE") {
			if x == "-0" {
				return int64(0)
			}
			return x // số nguyên JSON đã ở dạng chuẩn (kể cả số lớn hơn int64)
		}
		if f, err := x.Float64(); err == nil {
			return jsonx.PyFloat(f)
		}
		return x
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normNumbers(e)
		}
		return out
	case jsonx.Ordered:
		out := make(jsonx.Ordered, len(x))
		for i, kv := range x {
			out[i] = jsonx.KV{Key: kv.Key, Val: normNumbers(kv.Val)}
		}
		return out
	}
	return v
}

func aadOf(header jsonx.Ordered) ([]byte, error) {
	o := compactASCII
	o.SortKeys = true
	js, err := jsonx.Dumps(normNumbers(header), o)
	return []byte(js), err
}

func gcm(key []byte) (cipher.AEAD, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// Encrypt = encrypt(data, password, app_version): nội dung file .ampbak (JSON thụt 1 dấu cách như json.dumps(indent=1)).
func (s *Service) Encrypt(data jsonx.Ordered, password, appVersion string) (string, error) {
	if utf8.RuneCountInString(password) < 8 {
		return "", errf("The backup password must be at least 8 characters")
	}
	salt, nonce := make([]byte, 16), make([]byte, 12)
	_, _ = rand.Read(salt)
	_, _ = rand.Read(nonce)
	sections := []any{}
	for _, kv := range data {
		sections = append(sections, kv.Key)
	}
	host := s.Host()
	header := jsonx.Ordered{{Key: "format", Val: Format}, {Key: "version", Val: int64(Version)}, {Key: "app_version", Val: appVersion},
		{Key: "created", Val: s.Now().Format("2006-01-02T15:04:05-0700")}, {Key: "host", Val: pyx.Cut(host, 64)},
		{Key: "sections", Val: sections},
		{Key: "kdf", Val: jsonx.Ordered{{Key: "name", Val: "scrypt"}, {Key: "n", Val: int64(scryptN)}, {Key: "r", Val: int64(scryptR)},
			{Key: "p", Val: int64(scryptP)}, {Key: "salt", Val: base64.StdEncoding.EncodeToString(salt)}}},
		{Key: "cipher", Val: "AES-256-GCM"}, {Key: "nonce", Val: base64.StdEncoding.EncodeToString(nonce)}}
	aad, err := aadOf(header)
	if err != nil {
		return "", err
	}
	inner, err := jsonx.Dumps(jsonx.Ordered{{Key: "format", Val: Format}, {Key: "data", Val: data}}, compactASCII)
	if err != nil {
		return "", err
	}
	var zb bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&zb, 9)
	_, _ = zw.Write([]byte(inner))
	_ = zw.Close()
	key, err := scrypt.Key([]byte(password), salt, scryptN, scryptR, scryptP, 32)
	if err != nil {
		return "", err
	}
	g, err := gcm(key)
	if err != nil {
		return "", err
	}
	ct := g.Seal(nil, nonce, zb.Bytes(), aad)
	env := append(header, jsonx.KV{Key: "data", Val: base64.StdEncoding.EncodeToString(ct)})
	var b strings.Builder
	if err := indent1(&b, env, 0); err != nil {
		return "", err
	}
	b.WriteString("\n")
	return b.String(), nil
}

// indent1 = json.dumps(v, indent=1) (ensure_ascii, separators "," + ": ").
func indent1(b *strings.Builder, v any, level int) error {
	pad := func(l int) { b.WriteString("\n" + strings.Repeat(" ", l)) }
	switch x := v.(type) {
	case []any:
		if len(x) == 0 {
			b.WriteString("[]")
			return nil
		}
		b.WriteString("[")
		for i, e := range x {
			if i > 0 {
				b.WriteString(",")
			}
			pad(level + 1)
			if err := indent1(b, e, level+1); err != nil {
				return err
			}
		}
		pad(level)
		b.WriteString("]")
	case jsonx.Ordered:
		if len(x) == 0 {
			b.WriteString("{}")
			return nil
		}
		b.WriteString("{")
		for i, kv := range x {
			if i > 0 {
				b.WriteString(",")
			}
			pad(level + 1)
			k, _ := jsonx.Dumps(kv.Key, jsonx.PyDefault)
			b.WriteString(k + ": ")
			if err := indent1(b, kv.Val, level+1); err != nil {
				return err
			}
		}
		pad(level)
		b.WriteString("}")
	default:
		js, err := jsonx.Dumps(v, jsonx.PyDefault)
		if err != nil {
			return err
		}
		b.WriteString(js)
	}
	return nil
}

func get(o jsonx.Ordered, k string) any {
	v, _ := o.Get(k)
	return v
}

// Decrypt = decrypt(text, password) → (phần đầu, dữ liệu). Sai mật khẩu / file hỏng / bị sửa → *Error.
func Decrypt(text, password string) (jsonx.Ordered, jsonx.Ordered, error) {
	if text == "" || utf8.RuneCountInString(text) > MaxFile {
		return nil, nil, errf("The file is empty or too large")
	}
	v, err := jsonx.Loads([]byte(text))
	env, ok := v.(jsonx.Ordered)
	if err != nil || !ok || !jsonEqStr(get(env, "format"), Format) {
		return nil, nil, errNotAmp
	}
	ver := int64(0)
	if vv := get(env, "version"); pyx.Truthy(vv) {
		n, ok := pyx.Int(vv)
		if !ok {
			return nil, nil, errNotAmp // FIX-16: Python ValueError / TypeError → 500
		}
		ver = n
	}
	if ver > Version {
		return nil, nil, errf("This backup was made by a newer AppManager; update AppManager first")
	}
	kdfV := get(env, "kdf")
	kdf, isObj := kdfV.(jsonx.Ordered)
	if !pyx.Truthy(kdfV) {
		kdf, isObj = jsonx.Ordered{}, true
	}
	if !jsonEqStr(get(env, "cipher"), "AES-256-GCM") || !isObj || !jsonEqStr(get(kdf, "name"), "scrypt") {
		return nil, nil, errNoKdf // kdf không phải object: Python AttributeError → 500 (FIX-16)
	}
	header := jsonx.Ordered{}
	for _, kv := range env {
		if kv.Key != "data" {
			header = append(header, kv)
		}
	}
	aad, err := aadOf(header)
	if err != nil {
		return nil, nil, errDamaged
	}
	b64 := func(v any, ok bool) ([]byte, bool) {
		s, isStr := v.(string)
		if !ok || !isStr {
			return nil, false
		}
		out, err := pyx.B64Decode(s)
		return out, err == nil
	}
	saltV, okS := kdf.Get("salt")
	nonceV, okN := env.Get("nonce")
	dataV, okD := env.Get("data")
	salt, ok1 := b64(saltV, okS)
	nonce, ok2 := b64(nonceV, okN)
	ct, ok3 := b64(dataV, okD)
	if !ok1 || !ok2 || !ok3 {
		return nil, nil, errDamaged
	}
	key, err := deriveKey(password, salt, kdf)
	if err != nil {
		return nil, nil, err
	}
	if len(nonce) != 12 || len(ct) < 16 {
		return nil, nil, ErrWrongPassword // nonce > 12 byte: Python OverflowError → 500 (FIX-16)
	}
	g, err := gcm(key)
	if err != nil {
		return nil, nil, ErrWrongPassword
	}
	plain, err := g.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, nil, ErrWrongPassword
	}
	zr, err := zlib.NewReader(bytes.NewReader(plain))
	if err != nil {
		return nil, nil, errDamaged
	}
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, maxInflate+1))
	if err != nil {
		return nil, nil, errDamaged
	}
	if len(raw) > maxInflate {
		return nil, nil, errf("This file expands too far to be a configuration backup")
	}
	iv, err := jsonx.Loads(raw)
	inner, ok := iv.(jsonx.Ordered)
	if err != nil || !ok || !jsonEqStr(get(inner, "format"), Format) {
		return nil, nil, errDamaged
	}
	data, ok := get(inner, "data").(jsonx.Ordered)
	if !ok {
		return nil, nil, errDamaged
	}
	return normNumbers(header).(jsonx.Ordered), data, nil
}

func jsonEqStr(v any, s string) bool {
	x, ok := v.(string)
	return ok && x == s
}

// ---------------------------------------------------------------- bản tự lưu trước khi khôi phục

// SafetyFile = một dòng của safety_files().
type SafetyFile struct {
	Name    string
	Size    int64
	Created int64
	mtime   time.Time
}

func (s *Service) listSafety() []SafetyFile {
	ents, err := os.ReadDir(s.SafetyDir())
	if err != nil {
		return nil
	}
	var out []SafetyFile
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, "before-restore-") || !strings.HasSuffix(n, ".ampbak") {
			continue
		}
		st, err := os.Stat(filepath.Join(s.SafetyDir(), n))
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		out = append(out, SafetyFile{Name: n, Size: st.Size(), Created: st.ModTime().Unix(), mtime: st.ModTime()})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].mtime.Before(out[j].mtime) })
	return out
}

// SafetyFiles = safety_files(): mới nhất trước.
func (s *Service) SafetyFiles() []any {
	list := s.listSafety()
	out := []any{}
	for i := len(list) - 1; i >= 0; i-- {
		f := list[i]
		out = append(out, jsonx.Ordered{{Key: "name", Val: f.Name}, {Key: "size", Val: f.Size}, {Key: "created", Val: f.Created}})
	}
	return out
}

// SafetyPath = safety_path(name).
func (s *Service) SafetyPath(name string) (string, error) {
	if !strings.HasPrefix(name, "before-restore-") || !strings.HasSuffix(name, ".ampbak") || strings.Contains(name, "/") ||
		strings.Contains(name, "..") {
		return "", errf("Invalid file name")
	}
	p := filepath.Join(s.SafetyDir(), name)
	if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
		return "", errf("File not found")
	}
	return p, nil
}

func (s *Service) safetyBackup(password, appVersion string) (string, error) {
	if err := os.MkdirAll(s.SafetyDir(), 0o755); err != nil {
		return "", err
	}
	rb := make([]byte, 2)
	_, _ = rand.Read(rb)
	name := "before-restore-" + s.Now().Format("20060102-150405") + "-" + hex.EncodeToString(rb) + ".ampbak"
	all, err := s.Collect(nil)
	if err != nil {
		return "", err
	}
	text, err := s.Encrypt(all, password, appVersion)
	if err != nil {
		return "", err
	}
	p := filepath.Join(s.SafetyDir(), name)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		return "", err
	}
	_ = os.Chmod(p, 0o600)
	list := s.listSafety()
	for i := 0; i < len(list)-SafetyKeep; i++ {
		_ = os.Remove(filepath.Join(s.SafetyDir(), list[i].Name))
	}
	return name, nil
}

// Filename = filename().
func (s *Service) Filename() string {
	return "appmanager-config-" + s.Now().Format("20060102-1504") + ".ampbak"
}
