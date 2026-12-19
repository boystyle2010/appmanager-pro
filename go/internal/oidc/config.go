// Package oidc = app/core/oidc.py: đăng nhập một lần (SSO) qua OpenID Connect — Authorization Code + PKCE S256,
// state / nonce trong cookie ký, kiểm id_token (iss, aud, azp, exp, iat, nonce, chữ ký RS256/384/512 bằng JWKS),
// nhóm → vai trò. Cấu hình trong setting `oidc_config` (JSON giống `json.dumps` của Python từng byte).
package oidc

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

const (
	Setting     = "oidc_config"
	StateMaxAge = 600 // giây
	ClockSkew   = 120
)

// Roles theo thứ tự ưu tiên (cao nhất thắng).
var Roles = []string{"admin", "operator", "viewer"}

// Default = DEFAULT (thứ tự khoá giữ nguyên).
func Default() jsonx.Ordered {
	return jsonx.Ordered{
		{Key: "enabled", Val: false}, {Key: "label", Val: "SSO"}, {Key: "issuer", Val: ""}, {Key: "client_id", Val: ""},
		{Key: "client_secret", Val: ""}, {Key: "scopes", Val: "openid profile email groups"},
		{Key: "username_claim", Val: "preferred_username"}, {Key: "groups_claim", Val: "groups"},
		{Key: "admin_groups", Val: ""}, {Key: "operator_groups", Val: ""}, {Key: "viewer_groups", Val: ""},
		{Key: "default_role", Val: "none"}, {Key: "auto_create", Val: true}, {Key: "link_existing", Val: false},
		{Key: "verify_tls", Val: true}, {Key: "public_url", Val: ""},
	}
}

// Error = OIDCError: lời giải thích hiện trên trang đăng nhập.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func errf(msg string) error { return &Error{msg} }

type cached struct {
	until float64
	doc   jsonx.Ordered
}

// Service giữ bộ đệm discovery / JWKS (như biến toàn cục của module Python).
type Service struct {
	DB        *db.DB
	Net       *netx.Net
	Now       func() time.Time
	RandToken func(n int) string // secrets.token_urlsafe(n)
	// Fetch thay _get_json khi test (nil = gọi mạng thật).
	Fetch func(ctx context.Context, cfg jsonx.Ordered, url, auth string) (jsonx.Ordered, error)

	mu        sync.Mutex
	discovery map[string]cached
	jwks      map[string]cached
}

// New tạo Service.
func New(d *db.DB, n *netx.Net) *Service {
	return &Service{DB: d, Net: n, Now: time.Now, RandToken: tokenURLSafe, discovery: map[string]cached{}, jwks: map[string]cached{}}
}

func (s *Service) now() float64 { t := s.Now(); return float64(t.Unix()) + float64(t.Nanosecond())/1e9 }

// ClearCache = _DISCOVERY_CACHE.clear(); _JWKS_CACHE.clear().
func (s *Service) ClearCache() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discovery = map[string]cached{}
	s.jwks = map[string]cached{}
}

// CacheSize = len(_DISCOVERY_CACHE) + len(_JWKS_CACHE) (trang Bộ nhớ đệm).
func (s *Service) CacheSize() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.discovery) + len(s.jwks)
}

// Config = config(): {**DEFAULT, **dữ liệu đã lưu}.
func (s *Service) Config() jsonx.Ordered {
	out := Default()
	v, err := jsonx.Loads([]byte(orDef(s.DB.GetSetting(Setting, "{}"), "{}")))
	if err != nil {
		return out
	}
	if o, ok := v.(jsonx.Ordered); ok {
		for _, kv := range o {
			out = out.Set(kv.Key, kv.Val)
		}
	}
	return out
}

func orDef(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func get(o jsonx.Ordered, k string) any {
	v, _ := o.Get(k)
	return v
}

// str = giá trị chuỗi của cấu hình (kiểu khác → str() của Python).
func str(o jsonx.Ordered, k string) string {
	switch v := get(o, k).(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		return pyx.Str(v)
	}
}

func truthy(o jsonx.Ordered, k string) bool { return pyx.Truthy(get(o, k)) }

// PublicConfig = public_config(): không có client_secret, thêm has_secret.
func (s *Service) PublicConfig() jsonx.Ordered {
	c := s.Config()
	out := jsonx.Ordered{}
	for _, kv := range c {
		if kv.Key != "client_secret" {
			out = append(out, kv)
		}
	}
	return append(out, jsonx.KV{Key: "has_secret", Val: truthy(c, "client_secret")})
}

var providers = []string{"google", "authentik", "keycloak", "authelia", "gitlab", "okta", "auth0", "cloudflare", "nextcloud"}

// ProviderKind = provider_kind(): biểu tượng nút trên trang đăng nhập.
func ProviderKind(c jsonx.Ordered) string {
	text := strings.ToLower(orStr(get(c, "label")) + " " + pyx.URLParse(orStr(get(c, "issuer"))).Hostname + " " + orStr(get(c, "issuer")))
	if strings.Contains(text, "accounts.google.com") || strings.Contains(text, "google") {
		return "google"
	}
	if strings.Contains(text, "cloudflareaccess.com") {
		return "cloudflare"
	}
	for _, p := range providers {
		if strings.Contains(text, p) {
			return p
		}
	}
	if strings.Contains(text, "/realms/") {
		return "keycloak"
	}
	if strings.Contains(text, "/application/o/") {
		return "authentik"
	}
	return "oidc"
}

// orStr = f"{x or ”}".
func orStr(v any) string {
	if !pyx.Truthy(v) {
		return ""
	}
	return pyx.Str(v)
}

var groupSplit = regexp.MustCompile(`[,\n]+`)

// Groups = _groups(raw): danh sách nhóm (tối đa 50).
func Groups(raw any) []string {
	var items []string
	if l, ok := raw.([]any); ok {
		for _, x := range l {
			items = append(items, pyx.Str(x))
		}
	} else {
		items = groupSplit.Split(orStr(raw), -1)
	}
	out := []string{}
	for _, g := range items {
		if g = pyx.Strip(g); g != "" {
			out = append(out, g)
			if len(out) == 50 {
				break
			}
		}
	}
	return out
}

// NormalizeIssuer = normalize_issuer().
func NormalizeIssuer(raw string) (string, error) {
	u := strings.TrimRight(pyx.Strip(raw), "/")
	p := pyx.URLParse(u)
	if p.Err != "" {
		return "", errors.New(p.Err)
	}
	if (p.Scheme != "http" && p.Scheme != "https") || p.Hostname == "" || p.Query != "" || p.Fragment != "" || p.Username != "" {
		return "", errors.New("Issuer must be the provider address, e.g. https://auth.example.com/application/o/appmanager")
	}
	return strings.TrimSuffix(u, "/.well-known/openid-configuration"), nil
}

func splitWS(s string) []string { return strings.FieldsFunc(s, pyx.IsSpace) }

// Save = save(data): data chỉ có các trường gửi lên (khác null). Lỗi = ValueError (400).
func (s *Service) Save(data jsonx.Ordered) (jsonx.Ordered, error) {
	newc := s.Config()
	has := func(k string) (any, bool) {
		v, ok := data.Get(k)
		return v, ok && v != nil
	}
	for _, k := range []string{"label", "client_id", "scopes", "username_claim", "groups_claim", "default_role", "public_url"} {
		if v, ok := has(k); ok {
			newc = newc.Set(k, pyx.Strip(pyx.Str(v)))
		}
	}
	for _, k := range []string{"enabled", "auto_create", "link_existing", "verify_tls"} {
		if v, ok := has(k); ok {
			newc = newc.Set(k, pyx.Truthy(v))
		}
	}
	for _, k := range []string{"admin_groups", "operator_groups", "viewer_groups"} {
		if v, ok := has(k); ok {
			newc = newc.Set(k, strings.Join(Groups(v), ", "))
		}
	}
	if v, _ := data.Get("client_secret"); pyx.Truthy(v) {
		newc = newc.Set("client_secret", pyx.Strip(pyx.Str(v)))
	}
	if v, ok := has("issuer"); ok {
		iss := ""
		if pyx.Strip(pyx.Str(v)) != "" {
			var err error
			if iss, err = NormalizeIssuer(pyx.Str(v)); err != nil {
				return nil, err
			}
		}
		newc = newc.Set("issuer", iss)
	}
	label := orStr(get(newc, "label"))
	if label == "" {
		label = "SSO"
	}
	newc = newc.Set("label", pyx.Cut(label, 40))
	role := str(newc, "default_role")
	if role != "none" && role != "admin" && role != "operator" && role != "viewer" {
		return nil, errors.New("Invalid default role")
	}
	scopes := str(newc, "scopes")
	hasOpenID := false
	for _, x := range splitWS(scopes) {
		hasOpenID = hasOpenID || x == "openid"
	}
	if !hasOpenID {
		newc = newc.Set("scopes", pyx.Strip("openid "+scopes))
	}
	if pu := str(newc, "public_url"); pu != "" {
		p := pyx.URLParse(strings.TrimRight(pu, "/"))
		if p.Err != "" {
			return nil, errors.New(p.Err)
		}
		if (p.Scheme != "http" && p.Scheme != "https") || p.Hostname == "" || p.Query != "" || p.Fragment != "" {
			return nil, errors.New("AppManager address must look like https://appmanager.example.com")
		}
		newc = newc.Set("public_url", strings.TrimRight(pu, "/"))
	}
	if truthy(newc, "enabled") && !(truthy(newc, "issuer") && truthy(newc, "client_id") && truthy(newc, "client_secret")) {
		return nil, errors.New("Enter the issuer, Client ID and Client Secret before turning SSO on")
	}
	js, err := jsonx.Dumps(newc, jsonx.PyDefault)
	if err != nil {
		return nil, err
	}
	if err := s.DB.SetSetting(Setting, js); err != nil {
		return nil, err
	}
	s.ClearCache()
	return newc, nil
}

// RedirectURI = redirect_uri(base_url, cfg).
func RedirectURI(baseURL string, cfg jsonx.Ordered) string {
	if pu := orStr(get(cfg, "public_url")); pu != "" {
		return pu + "/api/auth/oidc/callback"
	}
	return strings.TrimRight(baseURL, "/") + "/api/auth/oidc/callback"
}

// RoleFor = role_for(groups, cfg): vai trò cao nhất khớp nhóm (không phân biệt hoa thường, nhận "/Admins").
func RoleFor(groups []string, cfg jsonx.Ordered) string {
	norm := func(g string) string { return strings.ToLower(strings.Trim(pyx.Strip(g), "/")) }
	have := map[string]bool{}
	for _, g := range groups {
		have[norm(g)] = true
	}
	for _, role := range Roles {
		for _, g := range Groups(get(cfg, role+"_groups")) {
			if have[norm(g)] {
				return role
			}
		}
	}
	if r := orStr(get(cfg, "default_role")); r != "" {
		return r
	}
	return "none"
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._@-]+`)

// SafeUsername = safe_username(raw).
func SafeUsername(raw string) string {
	name := pyx.Cut(strings.Trim(unsafeName.ReplaceAllString(raw, "-"), "-._@"), 40)
	if len(name) < 3 {
		name = pyx.Cut(name+"-sso", 40)
	}
	c := name[0]
	if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
		name = "u" + pyx.Cut(name, 39)
	}
	return name
}
