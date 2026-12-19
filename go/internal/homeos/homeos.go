// Package homeos = app/core/homeos_link.py: đăng nhập một lần từ Home OS bằng vé ký HMAC-SHA256
// `v1.<b64url JSON {iss: homeos, user, iat, exp, nonce}>.<b64url HMAC(mã, "v1."+giữa)>` (≤ 120 s, lệch giờ 30 s,
// nonce dùng 1 lần). Cấu hình trong setting `homeos_link` (JSON giống `json.dumps` của Python).
package homeos

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

const (
	Setting     = "homeos_link"
	MaxLifetime = 120 // giây: exp - iat
	ClockSkew   = 30
)

// Error = LinkError; BadSignature = có thể là dò mã → tính vào khoá IP.
type Error struct {
	Msg          string
	BadSignature bool
}

func (e *Error) Error() string { return e.Msg }

// Link giữ cấu hình + các nonce đã dùng (trong bộ nhớ).
type Link struct {
	DB  *db.DB
	Now func() time.Time

	mu   sync.Mutex
	seen map[string]float64
}

// New tạo Link.
func New(d *db.DB) *Link { return &Link{DB: d, Now: time.Now, seen: map[string]float64{}} }

func defaults() jsonx.Ordered {
	return jsonx.Ordered{{Key: "enabled", Val: false}, {Key: "account", Val: ""}, {Key: "secret", Val: ""}, {Key: "created", Val: ""}}
}

// Config = config().
func (l *Link) Config() jsonx.Ordered {
	out := defaults()
	raw := l.DB.GetSetting(Setting, "{}")
	if raw == "" {
		raw = "{}"
	}
	if v, err := jsonx.Loads([]byte(raw)); err == nil {
		if o, ok := v.(jsonx.Ordered); ok {
			for _, kv := range o {
				out = out.Set(kv.Key, kv.Val)
			}
		}
	}
	return out
}

func get(o jsonx.Ordered, k string) any {
	v, _ := o.Get(k)
	return v
}

func str(o jsonx.Ordered, k string) string {
	v := get(o, k)
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return pyx.Str(v)
}

// PublicConfig = public_config().
func (l *Link) PublicConfig() jsonx.Ordered {
	c := l.Config()
	return jsonx.Ordered{{Key: "enabled", Val: pyx.Truthy(get(c, "enabled"))}, {Key: "account", Val: get(c, "account")},
		{Key: "has_secret", Val: pyx.Truthy(get(c, "secret"))}, {Key: "created", Val: get(c, "created")}}
}

func (l *Link) store(c jsonx.Ordered) error {
	js, err := jsonx.Dumps(c, jsonx.PyDefault)
	if err != nil {
		return err
	}
	return l.DB.SetSetting(Setting, js)
}

// Save = save(enabled, account): nil = giữ nguyên.
func (l *Link) Save(enabled *bool, account *string) (jsonx.Ordered, error) {
	c := l.Config()
	if enabled != nil {
		c = c.Set("enabled", *enabled)
	}
	if account != nil {
		c = c.Set("account", pyx.Strip(*account))
	}
	return c, l.store(c)
}

// NewSecret = new_secret(): mã liên kết mới "hos_…" (mã cũ hết hiệu lực).
func (l *Link) NewSecret() (string, error) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	c := l.Config()
	sec := "hos_" + base64.RawURLEncoding.EncodeToString(b)
	c = c.Set("secret", sec).Set("created", l.Now().Format("2006-01-02 15:04:05"))
	return sec, l.store(c)
}

func mac(secret, body string) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("v1." + body))
	return m.Sum(nil)
}

// Sign = sign(secret, payload) (dùng trong test; Home OS có bản tương đương).
func Sign(secret string, payload jsonx.Ordered) string {
	js, _ := jsonx.Dumps(payload, jsonx.Options{EnsureASCII: true, ItemSep: ",", KeySep: ":"})
	body := pyx.B64URL([]byte(js))
	return "v1." + body + "." + pyx.B64URL(mac(secret, body))
}

// pyInt = int(v) cho giá trị JSON (số thực cắt phần lẻ, chuỗi số nguyên, bool).
func pyInt(v any) (int64, bool) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		t := strings.ReplaceAll(pyx.Strip(x), "_", "")
		n, err := strconv.ParseInt(t, 10, 64)
		return n, err == nil && !strings.Contains(pyx.Strip(x), "__")
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, true
		}
		f, err := x.Float64()
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return 0, false
		}
		return int64(math.Trunc(f)), true
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return 0, false
		}
		return int64(math.Trunc(x)), true
	}
	return 0, false
}

// Result = kết quả verify(): tài khoản AppManager + tên người dùng Home OS.
type Result struct{ Account, User string }

// Verify = verify(ticket, now).
func (l *Link) Verify(ticket string) (*Result, error) {
	c := l.Config()
	if !pyx.Truthy(get(c, "enabled")) || !pyx.Truthy(get(c, "secret")) || !pyx.Truthy(get(c, "account")) {
		return nil, &Error{Msg: "Sign-in from Home OS is off"}
	}
	malformed := &Error{"Malformed ticket", true}
	parts := strings.Split(ticket, ".")
	if len(parts) != 3 || parts[0] != "v1" || len([]rune(ticket)) > 2048 {
		return nil, malformed
	}
	want := mac(str(c, "secret"), parts[1])
	got, err := pyx.B64URLDecode(parts[2])
	if err != nil {
		return nil, malformed
	}
	raw, err := pyx.B64URLDecode(parts[1])
	if err != nil {
		return nil, malformed
	}
	v, err := jsonx.Loads(raw)
	if err != nil {
		return nil, malformed
	}
	if !hmac.Equal(want, got) {
		return nil, &Error{"Bad ticket signature", true}
	}
	data, ok := v.(jsonx.Ordered)
	if !ok || !jsonEqStr(get(data, "iss"), "homeos") {
		return nil, &Error{Msg: "Wrong ticket issuer"}
	}
	t := l.Now()
	now := float64(t.Unix()) + float64(t.Nanosecond())/1e9
	iatV, ok1 := data.Get("iat")
	expV, ok2 := data.Get("exp")
	nonceV, ok3 := data.Get("nonce")
	iat, ok4 := pyInt(iatV)
	exp, ok5 := pyInt(expV)
	if !(ok1 && ok2 && ok3 && ok4 && ok5) {
		return nil, &Error{Msg: "Incomplete ticket"}
	}
	nonce := pyx.Str(nonceV)
	nl := len([]rune(nonce))
	if exp-iat > MaxLifetime || float64(iat) > now+ClockSkew || now > float64(exp)+ClockSkew || nl < 16 || nl > 128 {
		return nil, &Error{Msg: "Ticket expired"}
	}
	l.mu.Lock()
	for k, until := range l.seen {
		if until < now {
			delete(l.seen, k)
		}
	}
	if _, used := l.seen[nonce]; used {
		l.mu.Unlock()
		return nil, &Error{Msg: "Ticket already used"}
	}
	l.seen[nonce] = float64(exp + ClockSkew)
	l.mu.Unlock()
	user := get(data, "user")
	u := ""
	if pyx.Truthy(user) {
		u = pyx.Str(user)
	}
	return &Result{Account: str(c, "account"), User: pyx.Cut(u, 64)}, nil
}

func jsonEqStr(v any, s string) bool {
	x, ok := v.(string)
	return ok && x == s
}

// SafeNext = safe_next(raw): chỉ đường dẫn trong AppManager (không ra ngoài, không vào /api).
func SafeNext(raw string) string {
	n := raw
	if n == "" {
		n = "/"
	}
	n = pyx.Strip(n)
	if !strings.HasPrefix(n, "/") || strings.HasPrefix(n, "//") || strings.Contains(n, "\\") || strings.HasPrefix(n, "/api/") ||
		len([]rune(n)) > 1024 {
		return "/"
	}
	for _, r := range n {
		if r < 32 {
			return "/"
		}
	}
	return n
}
