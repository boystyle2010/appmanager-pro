// Package tokens = app/core/api_tokens.py: API Token `amp_…` cho tự động hoá (Home Assistant, Home OS, script…).
//
// Chỉ lưu SHA-256 trong setting `api_tokens` (JSON viết như json.dumps của Python, đọc / ghi giữ nguyên thứ tự khoá và
// chữ số → bản Python và bản Go dùng chung được). Quyền read < update < full; `_NEVER` (tài khoản, Token, máy chủ…) không
// Token nào dùng được; hạn dùng; giới hạn IP / dải mạng.
package tokens

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

const (
	Setting   = "api_tokens"
	Prefix    = "amp_"
	MaxTokens = 25
)

// Scopes = SCOPES (thứ tự từ thấp tới cao).
var Scopes = []string{"read", "update", "full"}

var never = []*regexp.Regexp{
	regexp.MustCompile(`^/api/auth(/|$)`),
	regexp.MustCompile(`^/api/tokens(/|$)`),
	regexp.MustCompile(`^/api/system/registry-logins(/|$)`),
	regexp.MustCompile(`^/api/servers(/|$)`),
	regexp.MustCompile(`^/api/users(/|$)`),
	regexp.MustCompile(`^/api/sso(/|$)`),
	regexp.MustCompile(`^/api/config(/|$)`),
	regexp.MustCompile(`^/api/homeos-link(/|$)`),
}

// fullOnly = _FULL_ONLY: chỉ quyền "full" (kể cả GET) — kênh thông báo và nhật ký.
var fullOnly = []*regexp.Regexp{
	regexp.MustCompile(`^/api/notify(/|$)`),
	regexp.MustCompile(`^/api/audit(/|$)`),
}

var updatePOST = []*regexp.Regexp{
	regexp.MustCompile(`^/api/updates/check$`),
	regexp.MustCompile(`^/api/apps/[^/]+/check$`),
	regexp.MustCompile(`^/api/apps/[^/]+/update$`),
	regexp.MustCompile(`^/api/update-all$`),
	regexp.MustCompile(`^/api/apps/[^/]+/(start|stop|restart)$`),
	regexp.MustCompile(`^/api/backups/restore$`),
	regexp.MustCompile(`^/api/vulns/scan$`),
	regexp.MustCompile(`^/api/vulns/accept$`),
}

func anyMatch(rs []*regexp.Regexp, s string) bool {
	for _, r := range rs {
		if r.MatchString(s) {
			return true
		}
	}
	return false
}

// ScopeAllows = scope_allows().
func ScopeAllows(scope, method, path string) bool {
	if anyMatch(never, path) {
		return false
	}
	if scope != "full" && anyMatch(fullOnly, path) {
		return false
	}
	method = strings.ToUpper(method)
	if method == "GET" || method == "HEAD" {
		return true
	}
	if scope == "full" {
		return true
	}
	return scope == "update" && method == "POST" && anyMatch(updatePOST, path)
}

// MinScope = min_scope(): quyền thấp nhất đủ để gọi API ("" = Token không dùng được).
func MinScope(method, path string) string {
	for _, s := range Scopes {
		if ScopeAllows(s, method, path) {
			return s
		}
	}
	return ""
}

// Error = TokenError: Status 401 (sai / hết hạn) hoặc 403 (sai IP / thiếu quyền).
type Error struct {
	Status int
	Detail string
}

func (e *Error) Error() string { return e.Detail }

// Store đọc / ghi danh sách Token trong setting.
type Store struct {
	DB        *db.DB
	Now       func() time.Time
	mu        sync.Mutex
	lastWrite map[string]float64
}

// New tạo Store.
func New(d *db.DB) *Store { return &Store{DB: d, Now: time.Now, lastWrite: map[string]float64{}} }

func (s *Store) now() float64 { return float64(s.Now().UnixNano()) / 1e9 }

func (s *Store) load() []jsonx.Ordered {
	raw := s.DB.GetSetting(Setting, "[]")
	if raw == "" {
		raw = "[]"
	}
	v, err := jsonx.Loads([]byte(raw))
	if err != nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]jsonx.Ordered, 0, len(list))
	for _, it := range list {
		if o, ok := it.(jsonx.Ordered); ok {
			out = append(out, o)
		}
	}
	return out
}

func (s *Store) save(items []jsonx.Ordered) error {
	arr := make([]any, len(items))
	for i, it := range items {
		arr[i] = it
	}
	js, err := jsonx.Dumps(arr, jsonx.PyDefault)
	if err != nil {
		return err
	}
	return s.DB.SetSetting(Setting, js)
}

// Hash = _hash(): SHA-256 hex.
func Hash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// orZero = t.get(k, 0): khoá không có → 0 (có mà null thì giữ null như Python).
func orZero(v any, ok bool) any {
	if !ok {
		return 0
	}
	return v
}

// Public = public(): thông tin hiển thị (KHÔNG có mã băm), thứ tự khoá như bản Python.
func (s *Store) Public(t jsonx.Ordered) jsonx.Ordered {
	exp := t.Float("expires")
	id, _ := t.Get("id")
	name, _ := t.Get("name")
	scope, _ := t.Get("scope")
	created, ok := t.Get("created")
	lastUsed, ok2 := t.Get("last_used")
	ips, _ := t.Get("ips")
	if !truthy(ips) { // t.get("ips") or []
		ips = []any{}
	}
	return jsonx.Ordered{
		{Key: "id", Val: id}, {Key: "name", Val: name}, {Key: "scope", Val: scope}, {Key: "hint", Val: t.Str("hint")},
		{Key: "created", Val: orZero(created, ok)}, {Key: "expires", Val: jsonx.PyFloat(exp)},
		{Key: "expired", Val: exp != 0 && exp <= s.now()}, {Key: "ips", Val: ips},
		{Key: "last_used", Val: orZero(lastUsed, ok2)}, {Key: "last_ip", Val: t.Str("last_ip")},
		{Key: "created_by", Val: t.Str("created_by")},
	}
}

// List = list_tokens().
func (s *Store) List() []any {
	items := s.load()
	out := make([]any, len(items))
	for i, t := range items {
		out[i] = s.Public(t)
	}
	return out
}

// pyStrip = str.strip() của Python.
func pyStrip(v string) string {
	return strings.TrimFunc(v, func(r rune) bool { return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) })
}

// Create = create(): trả (thông tin công khai, Token thô — chỉ hiện 1 lần). Lỗi nhập liệu → ValueError (400).
func (s *Store) Create(name, scope string, days int64, ips, createdBy string) (jsonx.Ordered, string, error) {
	name = pyStrip(name)
	name = collapseSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 40 {
		return nil, "", errors.New("Name must be 1-40 characters")
	}
	if !validScope(scope) {
		return nil, "", errors.New("Invalid permission")
	}
	if days < 0 || days > 3650 {
		return nil, "", errors.New("Invalid expiry")
	}
	nets, err := ParseIPs(ips)
	if err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	items := s.load()
	if len(items) >= MaxTokens {
		return nil, "", fmt.Errorf("At most %d tokens; delete one you no longer use", MaxTokens)
	}
	for _, t := range items {
		if strings.ToLower(t.Str("name")) == strings.ToLower(name) {
			return nil, "", errors.New("A token with this name already exists")
		}
	}
	b := make([]byte, 30)
	rand.Read(b)
	plain := Prefix + base64.RawURLEncoding.EncodeToString(b)[:40]
	idb := make([]byte, 4)
	rand.Read(idb)
	now := s.now()
	var expires any = 0
	if days != 0 {
		expires = jsonx.PyFloat(now + float64(days*86400))
	}
	netList := make([]any, len(nets))
	for i, n := range nets {
		netList[i] = n
	}
	rec := jsonx.Ordered{
		{Key: "id", Val: hex.EncodeToString(idb)}, {Key: "name", Val: name}, {Key: "scope", Val: scope},
		{Key: "hash", Val: Hash(plain)}, {Key: "hint", Val: plain[:len(Prefix)+4] + "…" + plain[len(plain)-4:]},
		{Key: "created", Val: jsonx.PyFloat(now)}, {Key: "expires", Val: expires}, {Key: "ips", Val: netList},
		{Key: "last_used", Val: 0}, {Key: "last_ip", Val: ""}, {Key: "created_by", Val: createdBy},
	}
	if err := s.save(append(items, rec)); err != nil {
		return nil, "", err
	}
	return s.Public(rec), plain, nil
}

// collapseSpace = re.sub(r"\s+", " ", name) (\s của Python gồm cả \x1c–\x1f).
func collapseSpace(v string) string {
	var b strings.Builder
	inSpace := false
	for _, r := range v {
		if unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) {
			if !inSpace {
				b.WriteByte(' ')
			}
			inSpace = true
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	return b.String()
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case []any:
		return len(x) > 0
	case string:
		return x != ""
	case bool:
		return x
	case jsonx.Ordered:
		return len(x) > 0
	}
	return true
}

func validScope(scope string) bool {
	for _, s := range Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Delete = delete(): trả thông tin Token đã xoá (nil = không có).
func (s *Store) Delete(id string) jsonx.Ordered {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := s.load()
	var rec jsonx.Ordered
	keep := items[:0:0]
	for _, t := range items {
		if v, _ := t.Get("id"); v == id && rec == nil {
			rec = t
			continue
		} else if v == id {
			continue
		}
		keep = append(keep, t)
	}
	if rec == nil {
		return nil
	}
	s.save(keep)
	return s.Public(rec)
}

// Verify = verify(): bản ghi Token nếu hợp lệ và đủ quyền cho method + path từ ip.
func (s *Store) Verify(token, ip, method, path string) (jsonx.Ordered, *Error) {
	if !strings.HasPrefix(token, Prefix) || utf8.RuneCountInString(token) > 100 {
		return nil, &Error{401, "Invalid API token"}
	}
	h := Hash(token)
	var rec jsonx.Ordered
	for _, t := range s.load() {
		if subtle.ConstantTimeCompare([]byte(t.Str("hash")), []byte(h)) == 1 {
			rec = t
			break
		}
	}
	if rec == nil {
		return nil, &Error{401, "Invalid API token"}
	}
	if exp := rec.Float("expires"); exp != 0 && exp <= s.now() {
		return nil, &Error{401, "This API token has expired"}
	}
	if v, _ := rec.Get("ips"); v != nil {
		if nets, _ := v.([]any); len(nets) > 0 {
			ok := false
			if addr, err := netip.ParseAddr(ip); err == nil && addr.Zone() == "" {
				for _, n := range nets {
					ns, _ := n.(string)
					if p, err := ParseNetwork(ns); err == nil && p.Contains(addr) {
						ok = true
						break
					}
				}
			}
			if !ok {
				return nil, &Error{403, "This API token is not allowed from " + ip}
			}
		}
	}
	scope := rec.Str("scope")
	if !ScopeAllows(scope, method, path) {
		return nil, &Error{403, fmt.Sprintf("This API token (%s) is not allowed to %s %s", scope, method, path)}
	}
	s.touch(rec.Str("id"), ip)
	return rec, nil
}

// touch = _touch(): ghi lần dùng gần nhất, tối đa 1 lần / 30 giây mỗi Token.
func (s *Store) touch(id, ip string) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if now-s.lastWrite[id] < 30 {
		return
	}
	s.lastWrite[id] = now
	items := s.load()
	for i, t := range items {
		if v, _ := t.Get("id"); v == id {
			items[i] = t.Set("last_used", jsonx.PyFloat(now)).Set("last_ip", ip)
		}
	}
	s.save(items)
}
