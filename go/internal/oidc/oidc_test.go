package oidc

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

const now0 = 1800000000

// Python thật (oidc.py) với setting / thời gian / _get_json giả.
const pyOIDC = `
import asyncio, time
from app.core import oidc
store = {}
oidc.get_setting = lambda k, d=None: store.get(k, d)
oidc.set_setting = lambda k, v: store.__setitem__(k, v)
inp = json.load(sys.stdin)
NOW = inp["now"]
time.time = lambda: NOW
out = {}
def run(f):
    try:
        return {"ok": f()}
    except (ValueError, oidc.OIDCError) as e:
        return {"err": str(e)}
    except Exception as e:
        return {"exc": type(e).__name__}
out["issuers"] = [run(lambda: oidc.normalize_issuer(x)) for x in inp["issuers"]]
out["saves"] = []
for seq in inp["saves"]:
    store.clear()
    res = []
    for p in seq:
        r = run(lambda: oidc.save(p))
        res.append({"err": r["err"]} if "err" in r else {"stored": store.get(oidc.SETTING), "exc": r.get("exc")})
    out["saves"].append(res)
out["kinds"] = [oidc.provider_kind({**oidc.DEFAULT, **c}) for c in inp["kinds"]]
out["roles"] = [oidc.role_for(g, c) for g, c in inp["roles"]]
out["names"] = [oidc.safe_username(x) for x in inp["names"]]
out["scopes"] = [list(oidc.effective_scopes(c, d)) for c, d in inp["scopes"]]
def run_o(f):  # luồng thật: chỉ OIDCError thành câu lỗi; lỗi khác (ValueError…) = 500
    try:
        return {"ok": f()}
    except oidc.OIDCError as e:
        return {"err": str(e)}
    except Exception as e:
        return {"exc": type(e).__name__}
out["claims"] = [run_o(lambda: oidc._check_claims(c["cfg"], c["d"], c["claims"], c["nonce"]) or "ok") for c in inp["claims"]]
out["rsa"] = [oidc.rsa_verify(c["alg"], int(c["n"], 16), int(c["e"], 16), bytes.fromhex(c["m"]), bytes.fromhex(c["s"])) for c in inp["rsa"]]
sigs = []
for c in inp["sigs"]:
    oidc._JWKS_CACHE.clear()
    calls = [0]
    async def fake(cfg, url, headers=None, c=c):
        calls[0] += 1
        if c["jwks"] == "ERR":
            raise oidc.OIDCError("jwks down")
        return c["jwks"]
    oidc._get_json = fake
    r = run_o(lambda: asyncio.run(oidc._check_signature({}, {"jwks_uri": "https://idp.test/jwks"}, c["token"], c["https"])))
    r["calls"] = calls[0]
    sigs.append(r)
out["sigs"] = sigs
store["session_secret"] = inp["secret"]
out["unsign"] = [oidc._unsign(t) for t in inp["cookies"]]
out["signed"] = [oidc._sign(p) for p in inp["to_sign"]]
print(json.dumps(out))
`

type pyRes struct {
	OK     any    `json:"ok"`
	Err    string `json:"err"`
	Exc    string `json:"exc"`
	Stored any    `json:"stored"`
	Calls  int    `json:"calls"`
}

func newSvc(t *testing.T) *Service {
	d, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	s := New(d, nil)
	s.Now = func() time.Time { return time.Unix(now0, 0) }
	return s
}

func ord(t *testing.T, v any) jsonx.Ordered {
	b, _ := json.Marshal(v)
	x, err := jsonx.Loads(b)
	if err != nil {
		t.Fatal(err)
	}
	o, _ := x.(jsonx.Ordered)
	return o
}

func anyJSON(t *testing.T, v any) any {
	b, _ := json.Marshal(v)
	x, err := jsonx.Loads(b)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func canon(v any) string {
	b, _ := json.Marshal(v)
	var x any
	_ = json.Unmarshal(b, &x)
	b, _ = json.Marshal(x)
	return string(b)
}

type key struct {
	priv *rsa.PrivateKey
	kid  string
}

func jwk(k key) map[string]any {
	return map[string]any{"kty": "RSA", "kid": k.kid, "n": pyx.B64URL(k.priv.N.Bytes()),
		"e": pyx.B64URL(big.NewInt(int64(k.priv.E)).Bytes())}
}

func mkToken(t *testing.T, header any, payload any, alg string, k *rsa.PrivateKey) string {
	hb, _ := json.Marshal(header)
	pb, _ := json.Marshal(payload)
	signing := pyx.B64URL(hb) + "." + pyx.B64URL(pb)
	if k == nil {
		return signing + "." + pyx.B64URL([]byte("sig"))
	}
	var h crypto.Hash
	var sum []byte
	switch alg {
	case "RS384":
		x := sha512.Sum384([]byte(signing))
		h, sum = crypto.SHA384, x[:]
	case "RS512":
		x := sha512.Sum512([]byte(signing))
		h, sum = crypto.SHA512, x[:]
	default:
		x := sha256.Sum256([]byte(signing))
		h, sum = crypto.SHA256, x[:]
	}
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, h, sum)
	if err != nil {
		t.Fatal(err)
	}
	return signing + "." + pyx.B64URL(sig)
}

func TestOIDCMatchesPython(t *testing.T) {
	k1, _ := rsa.GenerateKey(rand.Reader, 2048)
	k2, _ := rsa.GenerateKey(rand.Reader, 2048)
	small, _ := rsa.GenerateKey(rand.Reader, 1024) //nolint:gosec // khoá nhỏ cố ý: phải bị từ chối
	rsa1, other, tiny := key{k1, "rsa1"}, key{k2, "other"}, key{small, "tiny"}
	jw := map[string]any{"keys": []any{jwk(other), jwk(rsa1), map[string]any{"kty": "EC", "kid": "ec1"}}}
	claims := map[string]any{"iss": "https://idp.test", "sub": "u1", "aud": "amp"}
	type sigCase struct {
		Token string `json:"token"`
		HTTPS bool   `json:"https"`
		JWKS  any    `json:"jwks"`
	}
	sigs := []sigCase{
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "rsa1"}, claims, "RS256", k1), false, jw},
		{mkToken(t, map[string]any{"alg": "RS384", "kid": "rsa1"}, claims, "RS384", k1), false, jw},
		{mkToken(t, map[string]any{"alg": "RS512"}, claims, "RS512", k1), false, jw},
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "other"}, claims, "RS256", k1), false, jw},
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "rsa1"}, claims, "RS256", k2), false, jw},
		{mkToken(t, map[string]any{"alg": "none"}, claims, "", nil), true, jw},
		{mkToken(t, map[string]any{"typ": "JWT"}, claims, "", nil), true, jw},
		{mkToken(t, map[string]any{"alg": "ES256"}, claims, "", nil), true, jw},
		{mkToken(t, map[string]any{"alg": "ES256"}, claims, "", nil), false, jw},
		{mkToken(t, map[string]any{"alg": 5}, claims, "", nil), false, jw},
		{mkToken(t, map[string]any{"alg": 5}, claims, "", nil), true, jw},
		{"a.b", false, jw}, {"!!.@@.##", false, jw}, {"e30.e30", false, jw},
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "tiny"}, claims, "RS256", small), false,
			map[string]any{"keys": []any{jwk(tiny)}}},
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "rsa1"}, claims, "RS256", k1), false, "ERR"},
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "rsa1"}, claims, "RS256", k1), false,
			map[string]any{"keys": []any{map[string]any{"kty": "rsa", "kid": "rsa1", "n": jwk(rsa1)["n"], "e": "AQAB"}}}},
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "rsa1"}, claims, "RS256", k1), false,
			map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "rsa1", "n": 5, "e": "AQAB"}, jwk(rsa1)}}},
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "rsa1"}, claims, "RS256", k1), false, map[string]any{}},
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "rsa1"}, claims, "RS256", k1), false, map[string]any{"keys": nil}},
		// FIX-15: Python lỗi 500 với các dạng sai kiểu dưới đây; bản Go báo lỗi id_token / bỏ qua khoá hỏng
		{mkToken(t, []any{"alg"}, claims, "", nil), false, jw},
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "rsa1"}, []any{1}, "RS256", k1), true, jw},
		{mkToken(t, map[string]any{"alg": "RS256", "kid": "rsa1"}, claims, "RS256", k1), false, map[string]any{"keys": []any{"x", jwk(rsa1)}}},
	}
	cfg := map[string]any{"client_id": "amp"}
	d := map[string]any{"issuer": "https://idp.test/"}
	base := func(over map[string]any, drop ...string) map[string]any {
		c := map[string]any{"iss": "https://idp.test", "aud": "amp", "exp": now0 + 10, "iat": now0, "nonce": "N1", "sub": "u"}
		for k, v := range over {
			c[k] = v
		}
		for _, k := range drop {
			delete(c, k)
		}
		return c
	}
	cl := []map[string]any{
		base(nil), base(map[string]any{"iss": "https://other"}), base(nil, "iss"),
		base(map[string]any{"aud": []any{"x", "amp"}, "azp": "x"}), base(map[string]any{"aud": []any{"x", "amp"}, "azp": "amp"}),
		base(map[string]any{"aud": []any{"x", "amp"}}), base(map[string]any{"aud": []any{"x"}}), base(map[string]any{"aud": 5}),
		base(nil, "exp"), base(map[string]any{"exp": now0 - 121}), base(map[string]any{"exp": now0 - 119}),
		base(map[string]any{"exp": "1900000000"}), base(map[string]any{"exp": true}), base(map[string]any{"exp": 0}),
		base(map[string]any{"exp": " 1.9e9 "}), base(map[string]any{"exp": "inf"}),
		base(map[string]any{"iat": now0 + 121}), base(map[string]any{"iat": now0 + 119}), base(map[string]any{"iat": 0}),
		base(map[string]any{"nonce": "N2"}), base(nil, "nonce"), base(map[string]any{"nonce": 5}),
		base(nil, "sub"), base(map[string]any{"sub": 0}), base(map[string]any{"sub": 5}),
		base(map[string]any{"aud": []any{"amp"}, "azp": "zzz"}),
		// FIX-15: Python lỗi 500
		base(map[string]any{"iss": 5}), base(map[string]any{"exp": "abc"}), base(map[string]any{"iat": "x"}),
		base(map[string]any{"nonce": "Ñ"}), base(map[string]any{"exp": []any{1}}),
	}
	type claimCase struct {
		Cfg    any    `json:"cfg"`
		D      any    `json:"d"`
		Claims any    `json:"claims"`
		Nonce  string `json:"nonce"`
	}
	var ccs []claimCase
	for _, c := range cl {
		ccs = append(ccs, claimCase{cfg, d, c, "N1"})
	}
	type rsaCase struct {
		Alg string `json:"alg"`
		N   string `json:"n"`
		E   string `json:"e"`
		M   string `json:"m"`
		S   string `json:"s"`
	}
	msg := []byte("hello")
	h := sha256.Sum256(msg)
	good, _ := rsa.SignPKCS1v15(rand.Reader, k1, crypto.SHA256, h[:])
	hx := func(b []byte) string { return fmt.Sprintf("%x", b) }
	rs := []rsaCase{
		{"RS256", k1.N.Text(16), "10001", hx(msg), hx(good)}, {"RS384", k1.N.Text(16), "10001", hx(msg), hx(good)},
		{"RS256", k1.N.Text(16), "3", hx(msg), hx(good)}, {"RS256", k1.N.Text(16), "2", hx(msg), hx(good)},
		{"RS256", k1.N.Text(16), "10001", hx([]byte("hellO")), hx(good)}, {"RS256", k1.N.Text(16), "10001", hx(msg), hx(good[1:])},
		{"HS256", k1.N.Text(16), "10001", hx(msg), hx(good)}, {"RS256", small.N.Text(16), "10001", hx(msg), hx(good[:128])},
	}
	issuers := []string{"", "  https://a.test/x/  ", "http://a.test", "https://a.test?x=1", "https://a.test#f", "ftp://a.test",
		"a.test", "https://:80", "https://@a.test", "https://u:p@a.test", "https://a.test/.well-known/openid-configuration/",
		"HTTPS://A.test/X", "https://[::1]:8443/r", "https://[::1", "https://a.test:99999", "https://a.test/realms/home///",
		"localhost:8080", "https://a.test/x;p", " \thttps://a.test/\n"}
	saves := [][]map[string]any{
		{
			{"label": "  Authentik  ", "issuer": "https://auth.example.com/application/o/amp/", "client_id": "amp",
				"client_secret": " s ", "admin_groups": "a, b\nc,,", "enabled": true},
			{"client_secret": ""}, {"default_role": "boss"}, {"scopes": "profile email"}, {"public_url": "https://amp.example.com/"},
			{"public_url": "ftp://x"}, {"issuer": ""}, {"enabled": false, "issuer": ""}, {"label": ""},
			{"label": strings.Repeat("x", 50)}, {"issuer": "https://user@host"}, {"issuer": "https://[::1"},
			{"issuer": "https://idp.test/.well-known/openid-configuration"}, {"scopes": ""}, {"verify_tls": false, "auto_create": false},
			{"viewer_groups": strings.Repeat("g,", 60)}, {"default_role": " viewer "}, {"public_url": "https://amp.test?x"},
			{"operator_groups": "  "}, {"username_claim": " email "},
		},
		{{"enabled": true, "client_id": "x"}},
		{{"issuer": "https://ü.test/x", "label": "Đăng nhập"}},
	}
	kinds := []map[string]any{
		{"label": "Google", "issuer": "https://accounts.google.com"}, {"issuer": "https://team.cloudflareaccess.com"},
		{"label": "Keycloak"}, {"issuer": "https://id.test/realms/home"}, {"issuer": "https://a.test/application/o/amp"},
		{"label": "My SSO", "issuer": "https://auth.test"}, {"label": "Pocket", "issuer": "https://gitlab.com"},
		{"label": nil, "issuer": nil}, {"label": "AUTHELIA"},
	}
	rc := map[string]any{"admin_groups": "Admins, /Ops", "operator_groups": "ops", "viewer_groups": "", "default_role": "viewer"}
	rc2 := map[string]any{"admin_groups": "", "operator_groups": "", "viewer_groups": "v", "default_role": ""}
	roles := [][2]any{{[]string{"/admins"}, rc}, {[]string{"OPS"}, rc}, {[]string{}, rc}, {[]string{" x "}, rc}, {[]string{"ops/"}, rc},
		{[]string{"v"}, rc2}, {[]string{"w"}, rc2}, {[]string{"Ops", "ops"}, rc}}
	names := []string{"alice", "Ál ice!!", "ab", "", "@@@", "-x-", strings.Repeat("a", 60), "用户", "john.doe@example.com", "_bob", "9x",
		".a", "a b c d"}
	sc := map[string]any{"scopes": "openid profile email groups"}
	scopes := [][2]any{{sc, map[string]any{}}, {sc, map[string]any{"scopes_supported": []any{}}},
		{sc, map[string]any{"scopes_supported": []any{"openid", "email"}}}, {sc, map[string]any{"scopes_supported": "openid email groups"}},
		{map[string]any{"scopes": ""}, map[string]any{"scopes_supported": []any{"email"}}},
		{map[string]any{"scopes": "email  profile"}, map[string]any{"scopes_supported": map[string]any{"email": 1}}}}

	s := newSvc(t)
	_ = s.DB.SetSetting("session_secret", "sekrit")
	goCookie := s.sign(jsonx.Ordered{{Key: "s", Val: "abc"}, {Key: "n", Val: "n"}, {Key: "v", Val: "v"}, {Key: "t", Val: now0 - 10},
		{Key: "r", Val: false}, {Key: "b", Val: "http://hé"}})
	oldCookie := s.sign(jsonx.Ordered{{Key: "t", Val: now0 - 700}})
	listBody := pyx.B64URL([]byte("[1]"))
	cookies := []string{goCookie, oldCookie, goCookie + "x", "nodot", listBody + "." + s.mac(listBody), "",
		s.sign(jsonx.Ordered{{Key: "x", Val: 1}}), s.sign(jsonx.Ordered{{Key: "t", Val: nil}}), s.sign(jsonx.Ordered{{Key: "t", Val: "123"}})}
	toSign := []map[string]any{{"s": "q", "t": now0, "b": "https://ü"}}

	in := map[string]any{"now": now0, "issuers": issuers, "saves": saves, "kinds": kinds, "roles": roles, "names": names,
		"scopes": scopes, "claims": ccs, "rsa": rs, "sigs": sigs, "secret": "sekrit", "cookies": cookies, "to_sign": toSign}
	var py struct {
		Issuers []pyRes   `json:"issuers"`
		Saves   [][]pyRes `json:"saves"`
		Kinds   []string  `json:"kinds"`
		Roles   []string  `json:"roles"`
		Names   []string  `json:"names"`
		Scopes  [][2]any  `json:"scopes"`
		Claims  []pyRes   `json:"claims"`
		RSA     []bool    `json:"rsa"`
		Sigs    []pyRes   `json:"sigs"`
		Unsign  []any     `json:"unsign"`
		Signed  []string  `json:"signed"`
	}
	pyref.Run(t, pyOIDC, in, &py)

	errStr := func(err error) string {
		if e, ok := err.(*Error); ok {
			return e.Msg
		}
		return err.Error()
	}
	// issuer
	for i, x := range issuers {
		got, err := NormalizeIssuer(x)
		want := py.Issuers[i]
		if err != nil {
			if want.Err != err.Error() {
				t.Errorf("issuer %q: go err %q, python %+v", x, err, want)
			}
		} else if want.OK != got {
			t.Errorf("issuer %q: go %q, python %+v", x, got, want)
		}
	}
	// save
	for si, seq := range saves {
		gs := newSvc(t)
		for i, p := range seq {
			_, err := gs.Save(ord(t, p))
			want := py.Saves[si][i]
			if err != nil {
				if want.Err != err.Error() {
					t.Errorf("save %d/%d %v: go err %q, python %+v", si, i, p, err, want)
				}
				continue
			}
			if want.Err != "" || want.Exc != "" || gs.DB.GetSetting(Setting, "") != want.Stored {
				t.Errorf("save %d/%d %v:\n go %s\npy %+v", si, i, p, gs.DB.GetSetting(Setting, ""), want)
			}
		}
	}
	for i, c := range kinds {
		cfg := Default()
		for _, kv := range ord(t, c) {
			cfg = cfg.Set(kv.Key, kv.Val)
		}
		if got := ProviderKind(cfg); got != py.Kinds[i] {
			t.Errorf("provider %v: go %s python %s", c, got, py.Kinds[i])
		}
	}
	for i, r := range roles {
		if got := RoleFor(r[0].([]string), ord(t, r[1])); got != py.Roles[i] {
			t.Errorf("role %v: go %s python %s", r, got, py.Roles[i])
		}
	}
	for i, n := range names {
		if got := SafeUsername(n); got != py.Names[i] {
			t.Errorf("name %q: go %q python %q", n, got, py.Names[i])
		}
	}
	for i, c := range scopes {
		a, b := EffectiveScopes(ord(t, c[0]), ord(t, c[1]))
		if canon([]any{a, b}) != canon(py.Scopes[i]) {
			t.Errorf("scopes %v: go %q %v python %v", c, a, b, py.Scopes[i])
		}
	}
	for i, c := range ccs {
		err := s.checkClaims(ord(t, c.Cfg), ord(t, c.D), ord(t, c.Claims), c.Nonce)
		want := py.Claims[i]
		switch {
		case want.Exc != "": // FIX-15: Python 500 → bản Go phải trả lỗi dễ hiểu
			if err == nil {
				t.Errorf("claims #%d %v: python %s, go accepted", i, c.Claims, want.Exc)
			}
		case err == nil && want.OK != "ok", err != nil && errStr(err) != want.Err:
			t.Errorf("claims #%d %v: go %v python %+v", i, c.Claims, err, want)
		}
	}
	for i, c := range rs {
		n, _ := new(big.Int).SetString(c.N, 16)
		e, _ := new(big.Int).SetString(c.E, 16)
		var m, sg []byte
		fmt.Sscanf(c.M, "%x", &m)
		fmt.Sscanf(c.S, "%x", &sg)
		if got := RSAVerify(c.Alg, n, e, m, sg); got != py.RSA[i] {
			t.Errorf("rsa #%d: go %v python %v", i, got, py.RSA[i])
		}
	}
	for i, c := range sigs {
		s.ClearCache()
		calls := 0
		jw := c.JWKS
		s.Fetch = func(context.Context, jsonx.Ordered, string, string) (jsonx.Ordered, error) {
			calls++
			if jw == "ERR" {
				return nil, errf("jwks down")
			}
			return ord(t, jw), nil
		}
		got, err := s.checkSignature(context.Background(), jsonx.Ordered{}, jsonx.Ordered{{Key: "jwks_uri", Val: "https://idp.test/jwks"}},
			c.Token, c.HTTPS)
		want := py.Sigs[i]
		switch {
		case want.Exc != "": // FIX-15: Python 500 → Go báo lỗi hoặc bỏ qua khoá hỏng và nhận đúng chữ ký
			if err == nil && canon(got) != canon(claims) {
				t.Errorf("sig #%d: python %s, go %v", i, want.Exc, got)
			}
		case err != nil && !strings.HasPrefix(canon(want.OK), "{") && want.OK != nil:
			// FIX-15: payload không phải object — Python nhận rồi lỗi 500 ở bước kiểm claims; Go từ chối ngay
		case err != nil:
			if errStr(err) != want.Err || calls != want.Calls {
				t.Errorf("sig #%d: go %q (%d calls) python %+v", i, err, calls, want)
			}
		default:
			if canon(want.OK) != canon(got) || calls != want.Calls {
				t.Errorf("sig #%d: go %v (%d calls) python %+v", i, got, calls, want)
			}
		}
	}
	for i, c := range cookies {
		got := s.unsign(c)
		var g any
		if got != nil {
			g = got
		}
		if canon(g) != canon(py.Unsign[i]) {
			t.Errorf("unsign #%d: go %v python %v", i, g, py.Unsign[i])
		}
	}
	if got := s.sign(ord(t, toSign[0])); got != py.Signed[0] {
		// thứ tự khoá của map Go khác dict Python → so sau khi giải
		if canon(s.unsign(got)) != canon(s.unsign(py.Signed[0])) || s.unsign(py.Signed[0]) == nil {
			t.Errorf("sign: go %s python %s", got, py.Signed[0])
		}
	}
	_ = anyJSON
}
