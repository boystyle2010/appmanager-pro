package oidc

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

func tokenURLSafe(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Service) client(cfg jsonx.Ordered) *netx.Client {
	return s.Net.Client(netx.Options{Timeout: 15 * time.Second, Connect: 6 * time.Second, Insecure: !truthy(cfg, "verify_tls")})
}

// certError: lỗi chứng chỉ (httpx: ConnectError chứa "CERTIFICATE_VERIFY_FAILED").
func certError(err error) bool {
	var ua x509.UnknownAuthorityError
	var ci x509.CertificateInvalidError
	var he x509.HostnameError
	var cv *tls.CertificateVerificationError
	return errors.As(err, &ua) || errors.As(err, &ci) || errors.As(err, &he) || errors.As(err, &cv)
}

// connectError: không mở được kết nối (httpx.ConnectError) — từ chối / DNS / proxy / quá giờ kết nối.
func connectError(err error) bool {
	var oe *net.OpError
	var de *net.DNSError
	if errors.As(err, &de) {
		return true
	}
	return errors.As(err, &oe) && (oe.Op == "dial" || oe.Op == "proxyconnect")
}

func (s *Service) fetchJSON(ctx context.Context, cfg jsonx.Ordered, u, auth string) (jsonx.Ordered, error) {
	if s.Fetch != nil {
		return s.Fetch(ctx, cfg, u, auth)
	}
	return s.getJSON(ctx, cfg, u, auth)
}

// getJSON = _get_json().
func (s *Service) getJSON(ctx context.Context, cfg jsonx.Ordered, u string, auth string) (jsonx.Ordered, error) {
	c := s.client(cfg)
	defer c.Close()
	h := http.Header{"Accept": {"application/json"}}
	if auth != "" {
		h.Set("Authorization", auth)
	}
	netloc := pyx.URLParse(u).Netloc
	r, err := c.Do(ctx, &netx.Request{Method: "GET", URL: u, Header: h})
	if err != nil {
		switch {
		case certError(err):
			return nil, errf(fmt.Sprintf("The HTTPS certificate of %s is not trusted (self-signed?). Use a trusted certificate or turn off certificate checking.", netloc))
		case connectError(err):
			return nil, errf(fmt.Sprintf("Cannot connect to %s: check the address and that AppManager can reach it.", netloc))
		}
		return nil, errf(fmt.Sprintf("Connection to %s failed: %s", netloc, pyx.Cut(err.Error(), 200)))
	}
	if r.Status != 200 {
		return nil, errf(fmt.Sprintf("%s answered HTTP %d", u, r.Status))
	}
	v, err := jsonx.Loads(r.Body)
	if err != nil {
		return nil, errf(u + " did not return JSON")
	}
	o, ok := v.(jsonx.Ordered)
	if !ok {
		return nil, errf(u + " did not return a JSON object")
	}
	return o, nil
}

// Discover = discover(cfg, fresh).
func (s *Service) Discover(ctx context.Context, cfg jsonx.Ordered, fresh bool) (jsonx.Ordered, error) {
	iss := str(cfg, "issuer")
	if iss == "" {
		return nil, errf("SSO is not set up (no issuer)")
	}
	s.mu.Lock()
	hit, ok := s.discovery[iss]
	s.mu.Unlock()
	if ok && !fresh && hit.until > s.now() {
		return hit.doc, nil
	}
	d, err := s.fetchJSON(ctx, cfg, iss+"/.well-known/openid-configuration", "")
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"authorization_endpoint", "token_endpoint", "jwks_uri"} {
		if !truthy(d, k) {
			return nil, errf("The provider's discovery document has no " + k)
		}
	}
	di, isStr := strOrEmpty(get(d, "issuer"))
	if !isStr || strings.TrimRight(di, "/") != strings.TrimRight(iss, "/") { // FIX-15: issuer không phải chuỗi → sai khớp
		v, _ := d.Get("issuer")
		return nil, errf(fmt.Sprintf("Issuer mismatch: the provider says %s, settings say %s. Copy the exact issuer URL from the provider.",
			pyx.Repr(v), pyx.Repr(iss)))
	}
	s.mu.Lock()
	s.discovery[iss] = cached{s.now() + 3600, d}
	s.mu.Unlock()
	return d, nil
}

// strOrEmpty = (x or "") khi x là chuỗi; ok=false nếu x là giá trị khác kiểu (Python sẽ lỗi .rstrip).
func strOrEmpty(v any) (string, bool) {
	if !pyx.Truthy(v) {
		return "", true
	}
	s, ok := v.(string)
	return s, ok
}

// contains = `x in v` của Python cho list (so bằng) hoặc chuỗi (chuỗi con).
func contains(v any, x string) bool {
	switch l := v.(type) {
	case []any:
		for _, e := range l {
			if e == x {
				return true
			}
		}
	case string:
		return strings.Contains(l, x)
	case jsonx.Ordered:
		_, ok := l.Get(x)
		return ok
	}
	return false
}

// EffectiveScopes = effective_scopes(cfg, d): scope trong cài đặt mà nhà cung cấp hỗ trợ (openid luôn giữ).
func EffectiveScopes(cfg, d jsonx.Ordered) (string, []string) {
	sc := str(cfg, "scopes")
	if !truthy(cfg, "scopes") {
		sc = "openid"
	}
	want := splitWS(sc)
	sup := get(d, "scopes_supported")
	if !pyx.Truthy(sup) {
		return strings.Join(want, " "), []string{}
	}
	var keep, drop []string
	for _, x := range want {
		if x == "openid" || inSet(sup, x) {
			keep = append(keep, x)
		} else {
			drop = append(drop, x)
		}
	}
	if drop == nil {
		drop = []string{}
	}
	return strings.Join(keep, " "), drop
}

// inSet = `x in set(v)` của Python: list so bằng, chuỗi = tập ký tự, dict = tập khoá.
func inSet(v any, x string) bool {
	if str, ok := v.(string); ok {
		return len([]rune(x)) == 1 && strings.Contains(str, x)
	}
	return contains(v, x)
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

func orList(v any) any {
	if pyx.Truthy(v) {
		return v
	}
	return []any{}
}

func strList(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

// Test = test(cfg): discovery + JWKS, không đổi gì.
func (s *Service) Test(ctx context.Context, cfg jsonx.Ordered) (jsonx.Ordered, error) {
	d, err := s.Discover(ctx, cfg, true)
	if err != nil {
		return nil, err
	}
	jwks, err := s.fetchJSON(ctx, cfg, str(d, "jwks_uri"), "")
	if err != nil {
		return nil, err
	}
	ui, ok := d.Get("userinfo_endpoint")
	if !ok {
		ui = ""
	}
	_, dropped := EffectiveScopes(cfg, d)
	methods := get(d, "code_challenge_methods_supported")
	if !pyx.Truthy(methods) {
		methods = []any{"S256"}
	}
	return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "issuer", Val: get(d, "issuer")},
		{Key: "authorization_endpoint", Val: get(d, "authorization_endpoint")}, {Key: "token_endpoint", Val: get(d, "token_endpoint")},
		{Key: "userinfo_endpoint", Val: ui}, {Key: "keys", Val: pyLen(orList(get(jwks, "keys")))},
		{Key: "algs", Val: orList(get(d, "id_token_signing_alg_values_supported"))},
		{Key: "scopes_supported", Val: orList(get(d, "scopes_supported"))}, {Key: "scopes_dropped", Val: strList(dropped)},
		{Key: "pkce", Val: contains(methods, "S256")}}, nil
}

// ---- state (cookie ký bằng session_secret)

func (s *Service) mac(body string) string {
	m := hmac.New(sha256.New, []byte(s.DB.GetSetting("session_secret", "")))
	m.Write([]byte(body))
	return pyx.B64URL(m.Sum(nil))
}

func (s *Service) sign(payload jsonx.Ordered) string {
	js, _ := jsonx.Dumps(payload, jsonx.Options{EnsureASCII: true, ItemSep: ",", KeySep: ":"})
	body := pyx.B64URL([]byte(js))
	return body + "." + s.mac(body)
}

// unsign = _unsign(token): nil nếu sai chữ ký / quá 10 phút / hỏng.
func (s *Service) unsign(token string) jsonx.Ordered {
	body, sig, ok := strings.Cut(token, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(s.mac(body))) || !isASCII(sig) {
		return nil
	}
	raw, err := pyx.B64URLDecode(body)
	if err != nil {
		return nil
	}
	v, err := jsonx.Loads(raw)
	if err != nil {
		return nil
	}
	o, ok := v.(jsonx.Ordered)
	if !ok {
		return nil
	}
	t := 0.0
	if tv, ok := o.Get("t"); ok {
		if t, ok = pyFloat(tv); !ok {
			return nil
		}
	}
	if s.now()-t > StateMaxAge {
		return nil
	}
	return o
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// pyFloat = float(v) cho giá trị JSON (chuỗi số / "inf" / "nan" như Python).
func pyFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case jsonx.PyFloat:
		return float64(x), true
	case float64:
		return x, true
	case int64:
		return float64(x), true
	case string:
		t := pyx.Strip(x)
		if strings.Contains(t, "__") || strings.HasPrefix(t, "_") || strings.HasSuffix(t, "_") {
			return 0, false
		}
		f, err := strconv.ParseFloat(strings.ReplaceAll(t, "_", ""), 64)
		if err != nil {
			var ne *strconv.NumError
			if errors.As(err, &ne) && errors.Is(ne.Err, strconv.ErrRange) {
				return f, true
			}
			return 0, false
		}
		return f, true
	}
	if n, ok := v.(interface{ Float64() (float64, error) }); ok {
		f, _ := n.Float64() // số quá lớn → ±Inf
		return f, true
	}
	return 0, false
}

// Start = start(base_url, remember): (URL tới nhà cung cấp, giá trị cookie state).
func (s *Service) Start(ctx context.Context, baseURL string, remember bool) (string, string, error) {
	cfg := s.Config()
	if !truthy(cfg, "enabled") {
		return "", "", errf("SSO is turned off")
	}
	d, err := s.Discover(ctx, cfg, false)
	if err != nil {
		return "", "", err
	}
	state, nonce, verifier := s.RandToken(24), s.RandToken(24), s.RandToken(48)
	sum := sha256.Sum256([]byte(verifier))
	scope, _ := EffectiveScopes(cfg, d)
	q := pyx.URLEncode([][2]string{{"response_type", "code"}, {"client_id", str(cfg, "client_id")},
		{"redirect_uri", RedirectURI(baseURL, cfg)}, {"scope", scope}, {"state", state}, {"nonce", nonce},
		{"code_challenge", pyx.B64URL(sum[:])}, {"code_challenge_method", "S256"}})
	ep := str(d, "authorization_endpoint")
	sep := "?"
	if strings.Contains(ep, "?") {
		sep = "&"
	}
	cookie := s.sign(jsonx.Ordered{{Key: "s", Val: state}, {Key: "n", Val: nonce}, {Key: "v", Val: verifier},
		{Key: "t", Val: s.Now().Unix()}, {Key: "r", Val: remember}, {Key: "b", Val: baseURL}})
	return ep + sep + q, cookie, nil
}
