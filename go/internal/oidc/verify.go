package oidc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"math/big"
	"net/http"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

type digestInfo struct {
	h      func() hash.Hash
	prefix string
}

// tiền tố DER DigestInfo của EMSA-PKCS1-v1_5 (RFC 8017)
var digests = map[string]digestInfo{
	"RS256": {sha256.New, "3031300d060960864801650304020105000420"},
	"RS384": {sha512.New384, "3041300d060960864801650304020205000430"},
	"RS512": {sha512.New, "3051300d060960864801650304020305000440"},
}

// RSAVerify = rsa_verify(): PKCS#1 v1.5, khoá ≥ 2048 bit, e ≥ 3.
func RSAVerify(alg string, n, e *big.Int, message, signature []byte) bool {
	di, ok := digests[alg]
	if !ok || n.BitLen() < 2048 || e.Cmp(big.NewInt(3)) < 0 {
		return false
	}
	k := (n.BitLen() + 7) / 8
	if len(signature) != k {
		return false
	}
	m := new(big.Int).Exp(new(big.Int).SetBytes(signature), e, n).FillBytes(make([]byte, k))
	h := di.h()
	h.Write(message)
	prefix, _ := hex.DecodeString(di.prefix)
	t := append(prefix, h.Sum(nil)...)
	if k < len(t)+11 {
		return false
	}
	want := append([]byte{0, 1}, []byte(strings.Repeat("\xff", k-len(t)-3))...)
	want = append(append(want, 0), t...)
	return hmac.Equal(m, want)
}

var errBadToken = errf("The provider returned an invalid id_token")

// jsonEq = so bằng của Python cho giá trị JSON (số so theo giá trị; True == 1).
func jsonEq(a, b any) bool {
	fa, na := num(a)
	fb, nb := num(b)
	if na && nb {
		return fa == fb
	}
	if na != nb {
		return false
	}
	return pyx.Repr(a) == pyx.Repr(b) && fmt.Sprintf("%T", a) == fmt.Sprintf("%T", b)
}

func num(v any) (float64, bool) {
	switch v.(type) {
	case bool, int64, float64, jsonx.PyFloat:
		return pyFloat(v)
	}
	if n, ok := v.(interface{ Float64() (float64, error) }); ok {
		f, _ := n.Float64()
		return f, true
	}
	return 0, false
}

// checkSignature = _check_signature(): trả claims (đã kiểm chữ ký RS*, hoặc nhận qua HTTPS với thuật toán khác).
// FIX-15: header / payload / JWKS sai kiểu (không phải object / list) → "invalid id_token" thay vì lỗi 500.
func (s *Service) checkSignature(ctx context.Context, cfg, d jsonx.Ordered, idToken string, tokenHTTPS bool) (jsonx.Ordered, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, errBadToken
	}
	hraw, err1 := pyx.B64URLDecode(parts[0])
	praw, err2 := pyx.B64URLDecode(parts[1])
	sig, err3 := pyx.B64URLDecode(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, errBadToken
	}
	hv, err1 := jsonx.Loads(hraw)
	pv, err2 := jsonx.Loads(praw)
	header, ok1 := hv.(jsonx.Ordered)
	payload, ok2 := pv.(jsonx.Ordered)
	if err1 != nil || err2 != nil || !ok1 || !ok2 {
		return nil, errBadToken
	}
	algV := get(header, "alg")
	alg, isStr := algV.(string)
	if !pyx.Truthy(algV) || alg == "none" {
		return nil, errf("Unsigned id_token refused")
	}
	if _, rs := digests[alg]; isStr && rs {
		uri := str(d, "jwks_uri")
		kid := get(header, "kid")
		for attempt := 0; attempt < 2; attempt++ { // khoá mới (xoay khoá) → tải lại JWKS một lần
			s.mu.Lock()
			hit, ok := s.jwks[uri]
			s.mu.Unlock()
			jwks := hit.doc
			if !ok || hit.until < s.now() || attempt == 1 {
				if jwks, err1 = s.fetchJSON(ctx, cfg, uri, ""); err1 != nil {
					return nil, err1
				}
				s.mu.Lock()
				s.jwks[uri] = cached{s.now() + 3600, jwks}
				s.mu.Unlock()
			}
			keys, _ := get(jwks, "keys").([]any)
			for _, kv := range keys {
				k, ok := kv.(jsonx.Ordered)
				if !ok || !jsonEq(get(k, "kty"), "RSA") || (pyx.Truthy(kid) && !jsonEq(get(k, "kid"), kid)) {
					continue
				}
				ns, ok1 := get(k, "n").(string)
				es, ok2 := get(k, "e").(string)
				if !ok1 || !ok2 {
					continue
				}
				nb, err1 := pyx.B64URLDecode(ns)
				eb, err2 := pyx.B64URLDecode(es)
				if err1 != nil || err2 != nil {
					continue
				}
				if RSAVerify(alg, new(big.Int).SetBytes(nb), new(big.Int).SetBytes(eb), []byte(parts[0]+"."+parts[1]), sig) {
					return payload, nil
				}
			}
		}
		return nil, errf("id_token signature does not match the provider's keys")
	}
	if tokenHTTPS {
		return payload, nil // OIDC Core 3.1.3.7: nhận trực tiếp từ token endpoint qua TLS
	}
	return nil, errf(fmt.Sprintf("id_token is signed with %s, which AppManager can only accept over HTTPS. Use HTTPS for the provider or switch it to RS256.", pyx.Str(algV)))
}

// checkClaims = _check_claims(). Giá trị sai kiểu (Python lỗi 500) → câu lỗi tương ứng (FIX-15).
func (s *Service) checkClaims(cfg, d, claims jsonx.Ordered, nonce string) error {
	now := s.now()
	ci, ok1 := strOrEmpty(get(claims, "iss"))
	di, ok2 := strOrEmpty(get(d, "issuer"))
	if !ok1 || !ok2 || strings.TrimRight(ci, "/") != strings.TrimRight(di, "/") {
		return errf("id_token issuer does not match")
	}
	cid := get(cfg, "client_id")
	aud := get(claims, "aud")
	auds, isList := aud.([]any)
	if !isList {
		auds = []any{aud}
	}
	found := false
	for _, a := range auds {
		found = found || jsonEq(a, cid)
	}
	if !found {
		return errf("id_token was not issued for this Client ID")
	}
	if azp := get(claims, "azp"); len(auds) > 1 && azp != nil && !jsonEq(azp, cid) {
		return errf("id_token authorized party (azp) does not match")
	}
	exp, ok := pyFloat(get(claims, "exp"))
	if !pyx.Truthy(get(claims, "exp")) || !ok || exp < now-ClockSkew {
		return errf("id_token has expired — check the clock of AppManager and the provider")
	}
	if iat := get(claims, "iat"); pyx.Truthy(iat) {
		f, ok := pyFloat(iat)
		if !ok || f > now+ClockSkew {
			return errf("id_token is from the future — check the clock of AppManager and the provider")
		}
	}
	cn := orStr(get(claims, "nonce"))
	if !isASCII(cn) || !hmac.Equal([]byte(cn), []byte(nonce)) {
		return errf("id_token nonce does not match (sign-in started in another tab?) — try again")
	}
	if !pyx.Truthy(get(claims, "sub")) {
		return errf("id_token has no subject (sub)")
	}
	return nil
}

// Info = kết quả finish(): người dùng đã kiểm tra.
type Info struct {
	SubKey, Username, Email, Role string
	Groups                        []string
	Remember                      bool
}

// Finish = finish(code, state, cookie).
func (s *Service) Finish(ctx context.Context, code, state, cookie string) (*Info, error) {
	cfg := s.Config()
	if !truthy(cfg, "enabled") {
		return nil, errf("SSO is turned off")
	}
	st := s.unsign(cookie)
	sv := pyx.Str(get(st, "s"))
	if st == nil || state == "" || !isASCII(state) || !hmac.Equal([]byte(sv), []byte(state)) {
		return nil, errf("Sign-in expired or was started elsewhere — try again")
	}
	d, err := s.Discover(ctx, cfg, false)
	if err != nil {
		return nil, err
	}
	base := orStr(get(st, "b"))
	clientID, secret := str(cfg, "client_id"), str(cfg, "client_secret")
	form := [][2]string{{"grant_type", "authorization_code"}, {"code", code}, {"redirect_uri", RedirectURI(base, cfg)},
		{"code_verifier", pyx.Str(get(st, "v"))}, {"client_id", clientID}, {"client_secret", secret}}
	methods := get(d, "token_endpoint_auth_methods_supported")
	if !pyx.Truthy(methods) {
		methods = []any{"client_secret_basic"}
	}
	h := http.Header{"Accept": {"application/json"}, "Content-Type": {"application/x-www-form-urlencoded"}}
	if !contains(methods, "client_secret_post") { // mặc định của OIDC: Basic
		form = form[:5]
		raw := pyx.Quote(clientID, "", false) + ":" + pyx.Quote(secret, "", false)
		h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(raw)))
	}
	tokenEP := str(d, "token_endpoint")
	c := s.client(cfg)
	r, err := c.Do(ctx, &netx.Request{Method: "POST", URL: tokenEP, Header: h, Body: []byte(pyx.URLEncode(form))})
	c.Close()
	if err != nil {
		return nil, errf("Cannot reach the provider's token endpoint: " + pyx.Cut(err.Error(), 200))
	}
	tok := jsonx.Ordered{}
	if v, err := jsonx.Loads(r.Body); err == nil {
		if o, ok := v.(jsonx.Ordered); ok { // FIX-15: JSON không phải object → như không có id_token
			tok = o
		}
	}
	if r.Status != 200 || !truthy(tok, "id_token") {
		desc := get(tok, "error_description")
		if !pyx.Truthy(desc) {
			desc = get(tok, "error")
		}
		if !pyx.Truthy(desc) {
			desc = fmt.Sprintf("HTTP %d", r.Status)
		}
		return nil, errf(fmt.Sprintf("The provider refused the sign-in: %s (check the Client ID / Secret and the Redirect URI)", pyx.Str(desc)))
	}
	idt, ok := get(tok, "id_token").(string)
	if !ok {
		return nil, errBadToken
	}
	claims, err := s.checkSignature(ctx, cfg, d, idt, strings.HasPrefix(tokenEP, "https://"))
	if err != nil {
		return nil, err
	}
	if err := s.checkClaims(cfg, d, claims, pyx.Str(get(st, "n"))); err != nil {
		return nil, err
	}
	info := claims
	if truthy(d, "userinfo_endpoint") && truthy(tok, "access_token") {
		ui, err := s.fetchJSON(ctx, cfg, str(d, "userinfo_endpoint"), "Bearer "+pyx.Str(get(tok, "access_token")))
		if err == nil && jsonEq(get(ui, "sub"), get(claims, "sub")) { // userinfo phải đúng người
			merged := append(jsonx.Ordered{}, ui...)
			for _, kv := range claims {
				switch kv.Key {
				case "iss", "aud", "sub", "exp", "iat", "nonce":
					merged = merged.Set(kv.Key, kv.Val)
				}
			}
			info = merged
		}
	}
	username := get(info, str(cfg, "username_claim"))
	if !pyx.Truthy(username) {
		username = get(info, "preferred_username")
	}
	if !pyx.Truthy(username) {
		username = get(info, "email")
	}
	groupsRaw := get(info, str(cfg, "groups_claim"))
	var groups []string
	if l, ok := groupsRaw.([]any); ok {
		for _, g := range l {
			groups = append(groups, pyx.Str(g))
		}
	} else if pyx.Truthy(groupsRaw) {
		groups = []string{pyx.Str(groupsRaw)}
	}
	iss, _ := get(claims, "iss").(string)
	remember := true
	if v, ok := st.Get("r"); ok {
		remember = pyx.Truthy(v)
	}
	return &Info{SubKey: strings.TrimRight(iss, "/") + "|" + pyx.Str(get(claims, "sub")), Username: pyx.Strip(orStr(username)),
		Email: orStr(get(info, "email")), Groups: groups, Role: RoleFor(groups, cfg), Remember: remember}, nil
}
