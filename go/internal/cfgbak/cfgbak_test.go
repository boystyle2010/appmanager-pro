package cfgbak

import (
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/scrypt"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

const pw = "correct horse"

// Python thật (config_backup.py): giải mã các file Go tạo, tạo file cho Go giải mã, tóm tắt dữ liệu.
const pyCfg = `
from app.core import config_backup as cb
inp = json.load(sys.stdin)
def run(f):
    try:
        return {"ok": f()}
    except cb.ConfigError as e:
        return {"err": str(e)}
    except Exception as e:
        return {"exc": type(e).__name__}
out = {}
out["dec"] = [run(lambda: list(cb.decrypt(t, p))) for t, p in inp["dec"]]
out["enc"] = cb.encrypt(inp["data"], inp["pw"], "9.9.9")
out["sum"] = [run(lambda: cb.summary(d)) for d in inp["sum"]]
out["short"] = run(lambda: cb.encrypt({}, "1234567", "x"))
print(json.dumps(out))
`

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// seal dựng file với phần đầu / nội dung tuỳ ý, mã hoá bằng AAD của bản Go.
func seal(t *testing.T, header jsonx.Ordered, plain []byte, password string, compress bool) string {
	t.Helper()
	salt, nonce := make([]byte, 16), make([]byte, 12)
	_, _ = rand.Read(salt)
	_, _ = rand.Read(nonce)
	h := jsonx.Ordered{{Key: "format", Val: Format}, {Key: "version", Val: int64(1)},
		{Key: "kdf", Val: jsonx.Ordered{{Key: "name", Val: "scrypt"}, {Key: "n", Val: int64(1024)}, {Key: "r", Val: int64(8)},
			{Key: "p", Val: int64(1)}, {Key: "salt", Val: b64(salt)}}},
		{Key: "cipher", Val: "AES-256-GCM"}, {Key: "nonce", Val: b64(nonce)}}
	for _, kv := range header {
		h = h.Set(kv.Key, kv.Val)
	}
	kdf, _ := h.Get("kdf")
	sv, _ := kdf.(jsonx.Ordered).Get("salt")
	salt, _ = pyx.B64Decode(sv.(string))
	n, _ := kdf.(jsonx.Ordered).Get("n")
	ni := int64(1024)
	if x, ok := n.(json.Number); ok {
		f, _ := x.Float64()
		ni = int64(f)
	} else if x, ok := n.(int64); ok {
		ni = x
	} else if x, ok := n.(string); ok && x == "1024" {
		ni = 1024
	}
	aad, err := aadOf(h)
	if err != nil {
		t.Fatal(err)
	}
	if compress {
		var zb bytes.Buffer
		zw := zlib.NewWriter(&zb)
		_, _ = zw.Write(plain)
		_ = zw.Close()
		plain = zb.Bytes()
	}
	ri := int64(8)
	if x, ok := kdf.(jsonx.Ordered).Get("r"); ok {
		if v, ok := x.(int64); ok {
			ri = v
		}
	}
	key, _ := scrypt.Key([]byte(password), salt, int(ni), int(ri), 1, 32)
	g, _ := gcm(key)
	env := append(h, jsonx.KV{Key: "data", Val: b64(g.Seal(nil, nonce, plain, aad))})
	js, _ := jsonx.Dumps(env, jsonx.PyDefault)
	return js
}

func setKdf(k string, v any) jsonx.Ordered {
	kdf := jsonx.Ordered{{Key: "name", Val: "scrypt"}, {Key: "n", Val: int64(1024)}, {Key: "r", Val: int64(8)}, {Key: "p", Val: int64(1)},
		{Key: "salt", Val: b64([]byte("0123456789abcdef"))}}
	if v == nil {
		out := jsonx.Ordered{}
		for _, kv := range kdf {
			if kv.Key != k {
				out = append(out, kv)
			}
		}
		return out
	}
	return kdf.Set(k, v)
}

func TestConfigBackupMatchesPython(t *testing.T) {
	inner := []byte(`{"format":"appmanager-config","data":{"settings":{"a":"1"},"tokens":{}}}`)
	s := &Service{Now: time.Now, Host: func() string { return "máy-chủ ☃" }}
	data := jsonx.Ordered{{Key: "accounts", Val: []any{jsonx.Ordered{{Key: "username", Val: "ánh"}, {Key: "role", Val: "admin"}, {Key: "disabled", Val: int64(0)}}}},
		{Key: "settings", Val: jsonx.Ordered{{Key: "check_interval_hours", Val: "6"}, {Key: "notify_lang", Val: "vi"}}}}
	goFile, err := s.Encrypt(data, pw, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	mod := func(f func(o jsonx.Ordered) jsonx.Ordered) string {
		v, _ := jsonx.Loads([]byte(goFile))
		js, _ := jsonx.Dumps(f(v.(jsonx.Ordered)), jsonx.PyDefault)
		return js
	}
	type tc struct {
		name, text, pw string
		fix            bool // FIX-16: Python 500
	}
	cases := []tc{
		{"go file", goFile, pw, false},
		{"go file wrong pw", goFile, "wrong password", false},
		{"extra header keys + odd numbers", seal(t, jsonx.Ordered{{Key: "zz", Val: "é☃"}, {Key: "Z", Val: jsonx.Ordered{{Key: "b", Val: json.Number("1e2")},
			{Key: "a", Val: []any{json.Number("1.50"), json.Number("-0"), json.Number("123456789012345678901234567890")}}}},
			{Key: "version", Val: json.Number("1.0")}, {Key: "host", Val: "\U0001F600"}}, inner, pw, true), pw, false},
		{"kdf n string", seal(t, jsonx.Ordered{{Key: "kdf", Val: setKdf("n", "1024")}}, inner, pw, true), pw, false},
		{"kdf n float", seal(t, jsonx.Ordered{{Key: "kdf", Val: setKdf("n", json.Number("1024.0"))}}, inner, pw, true), pw, false},
		{"valid n 2^18 r 8 (over OpenSSL 256 MiB)", seal(t, jsonx.Ordered{{Key: "kdf", Val: setKdf("n", int64(1<<18))}}, inner, pw, true), pw, false},
		{"valid n 2^15 r 16", seal(t, jsonx.Ordered{{Key: "kdf", Val: setKdf("n", int64(1<<15)).Set("r", int64(16))}}, inner, pw, true), pw, false},
		{"version string 1", seal(t, jsonx.Ordered{{Key: "version", Val: "1"}}, inner, pw, true), pw, false},
		{"version 0", seal(t, jsonx.Ordered{{Key: "version", Val: int64(0)}}, inner, pw, true), pw, false},
		{"empty", "", pw, false},
		{"not json", "{nope", pw, false},
		{"list", "[1]", pw, false},
		{"format other", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("format", "x") }), pw, false},
		{"version 2", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("version", int64(2)) }), pw, false},
		{"version '2'", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("version", "2") }), pw, false},
		{"version abc", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("version", "abc") }), pw, true},
		{"cipher", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("cipher", "AES-128-CBC") }), pw, false},
		{"no kdf", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", nil) }), pw, false},
		{"kdf list", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", []any{"scrypt"}) }), pw, true},
		{"kdf name", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("name", "argon2")) }), pw, false},
		{"no salt", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("salt", nil)) }), pw, false},
		{"bad salt", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("salt", "abc")) }), pw, false},
		{"salt int", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("salt", int64(5))) }), pw, false},
		{"nonce bad", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("nonce", "a") }), pw, false},
		{"data int", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("data", int64(1)) }), pw, false},
		{"no data", mod(func(o jsonx.Ordered) jsonx.Ordered {
			out := jsonx.Ordered{}
			for _, kv := range o {
				if kv.Key != "data" {
					out = append(out, kv)
				}
			}
			return out
		}), pw, false},
		{"n missing", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("n", nil)) }), pw, true},
		{"n abc", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("n", "abc")) }), pw, false},
		{"n 2^21", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("n", int64(1<<21))) }), pw, false},
		{"r 17", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("r", int64(17))) }), pw, false},
		{"p 5", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("p", int64(5))) }), pw, false},
		{"n 3", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("n", int64(3))) }), pw, false},
		{"r 0", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("r", int64(0))) }), pw, false},
		{"n 2^16 r 1", mod(func(o jsonx.Ordered) jsonx.Ordered {
			return o.Set("kdf", setKdf("r", int64(1)).Set("n", int64(1<<16)))
		}), pw, false},
		{"n 2^19 r 4", mod(func(o jsonx.Ordered) jsonx.Ordered {
			return o.Set("kdf", setKdf("r", int64(4)).Set("n", int64(1<<19)))
		}), pw, false},
		{"r -1", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("kdf", setKdf("r", int64(-1))) }), pw, true},
		{"nonce 11", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("nonce", b64(make([]byte, 11))) }), pw, false},
		{"nonce 13", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("nonce", b64(make([]byte, 13))) }), pw, true},
		{"data short", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("data", b64([]byte("abc"))) }), pw, false},
		{"header changed", mod(func(o jsonx.Ordered) jsonx.Ordered { return o.Set("host", "other") }), pw, false},
		{"inner list", seal(t, nil, []byte(`[1]`), pw, true), pw, false},
		{"inner no format", seal(t, nil, []byte(`{"data":{}}`), pw, true), pw, false},
		{"inner data list", seal(t, nil, []byte(`{"format":"appmanager-config","data":[]}`), pw, true), pw, false},
		{"not zlib", seal(t, nil, inner, pw, false), pw, false},
		{"b64 with junk + padding", strings.Replace(goFile, `"data": "`, `"data": "  `, 1), pw, false},
	}
	sums := []any{
		jsonx.Ordered{},
		data,
		jsonx.Ordered{{Key: "accounts", Val: []any{jsonx.Ordered{}, jsonx.Ordered{{Key: "username", Val: nil}, {Key: "role", Val: ""},
			{Key: "disabled", Val: "x"}, {Key: "oidc_sub", Val: "iss|1"}}, jsonx.Ordered{{Key: "auth_source", Val: "oidc"}, {Key: "role", Val: "viewer"}}}},
			{Key: "sso", Val: jsonx.Ordered{{Key: "oidc_config", Val: `{"issuer": "https://x", "enabled": 1, "label": 5}`}}},
			{Key: "tokens", Val: jsonx.Ordered{{Key: "api_tokens", Val: `[{"name": "ci", "scope": "read"}, {}]`}}},
			{Key: "notify", Val: jsonx.Ordered{{Key: "notify_channels", Val: `[{"type": "ntfy"}, {"name": "n", "type": "email"}, {"name": 1.5}]`}}},
			{Key: "servers", Val: jsonx.Ordered{{Key: "remote_servers", Val: `[{"name": "pi", "url": "http://pi"}]`}}},
			{Key: "registry", Val: jsonx.Ordered{{Key: "registry_logins", Val: `{"not": "list"}`}}},
			{Key: "app_rules", Val: []any{jsonx.Ordered{{Key: "container_name", Val: "a"}}, jsonx.Ordered{{Key: "x", Val: int64(1)}}}},
			{Key: "settings", Val: jsonx.Ordered{{Key: "z", Val: "1"}, {Key: "a", Val: "2"}, {Key: "É", Val: "3"}}}},
		jsonx.Ordered{{Key: "sso", Val: jsonx.Ordered{{Key: "oidc_config", Val: "not json"}}}, {Key: "tokens", Val: jsonx.Ordered{{Key: "api_tokens", Val: int64(5)}}},
			{Key: "notify", Val: jsonx.Ordered{}}, {Key: "settings", Val: jsonx.Ordered{}}},
	}
	var in struct {
		Dec  [][2]string `json:"dec"`
		Data any         `json:"data"`
		PW   string      `json:"pw"`
		Sum  []any       `json:"sum"`
	}
	for _, c := range cases {
		in.Dec = append(in.Dec, [2]string{c.text, c.pw})
	}
	in.Data, in.PW, in.Sum = data, pw, sums
	var py struct {
		Dec   []map[string]any `json:"dec"`
		Enc   string           `json:"enc"`
		Sum   []map[string]any `json:"sum"`
		Short map[string]any   `json:"short"`
	}
	pyref.Run(t, pyCfg, in, &py)
	canon := func(v any) string {
		js, _ := json.Marshal(v)
		var x any
		_ = json.Unmarshal(js, &x)
		out, _ := json.Marshal(x)
		return string(out)
	}
	for i, c := range cases {
		want := py.Dec[i]
		h, d, err := Decrypt(c.text, c.pw)
		switch {
		case want["exc"] != nil:
			if !c.fix {
				t.Errorf("%s: python %v (not marked FIX-16)", c.name, want["exc"])
			}
			if err == nil {
				t.Errorf("%s: python %v, go accepted", c.name, want["exc"])
			}
		case want["err"] != nil:
			if err == nil || err.Error() != want["err"] {
				t.Errorf("%s: go %v python %v", c.name, err, want["err"])
			}
		default:
			if err != nil {
				t.Errorf("%s: go %v python ok", c.name, err)
				continue
			}
			got := canon([]any{h, d})
			if got != canon(want["ok"]) {
				t.Errorf("%s:\n go %s\npy %s", c.name, got, canon(want["ok"]))
			}
		}
	}
	// file do Python tạo → Go mở
	h, d, err := Decrypt(py.Enc, pw)
	if err != nil || canon(d) != canon(data) {
		t.Errorf("python file: %v %s", err, canon(d))
	}
	sec, _ := h.Get("sections")
	if canon(sec) != `["accounts","settings"]` || !strings.HasPrefix(py.Enc, "{\n \"format\": \"appmanager-config\",\n \"version\": 1,\n") {
		t.Errorf("python header %s / %q", canon(h), py.Enc[:80])
	}
	// cùng cách viết file (indent=1): thay phần ngẫu nhiên rồi so
	norm := func(s string) string {
		v, _ := jsonx.Loads([]byte(s))
		o := v.(jsonx.Ordered)
		for _, k := range []string{"created", "host", "nonce", "data", "app_version"} {
			o = o.Set(k, "X")
		}
		o = o.Set("kdf", setKdf("salt", "X"))
		var b strings.Builder
		_ = indent1(&b, normNumbers(o), 0)
		return b.String()
	}
	gv, _ := jsonx.Loads([]byte(goFile))
	var b strings.Builder
	_ = indent1(&b, gv, 0)
	if b.String()+"\n" != goFile {
		t.Errorf("indent1 does not round-trip the Go file")
	}
	if norm(goFile) != norm(py.Enc) {
		t.Errorf("file layout differs:\n go %s\npy %s", norm(goFile), norm(py.Enc))
	}
	if _, err := s.Encrypt(nil, "1234567", "x"); err == nil || err.Error() != py.Short["err"] {
		t.Errorf("short password: go %v python %v", err, py.Short)
	}
	for i, x := range sums {
		got := canon(Summary(x.(jsonx.Ordered)))
		if want := py.Sum[i]; want["ok"] == nil || got != canon(want["ok"]) {
			t.Errorf("summary #%d:\n go %s\npy %v", i, got, want)
		}
	}
}
