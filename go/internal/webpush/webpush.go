package webpush

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/logs"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
	"github.com/boystyle2010/appmanager-pro/go/internal/redact"
)

const (
	VapidSetting   = "webpush_vapid"
	SubsSetting    = "webpush_subs"
	MaxSubs        = 50
	RecordSize     = 4096
	MaxPayload     = 3000
	DefaultSubject = "mailto:appmanager-pro@users.noreply.github.com"
)

// B64u / B64uDec = b64u / b64u_dec.
func B64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// B64uDec giải base64url (có hoặc không có "=", như urlsafe_b64decode + bù "=").
func B64uDec(s string) ([]byte, error) {
	s = strings.TrimRight(s, "=")
	return base64.RawURLEncoding.DecodeString(s)
}

// Store = phần lưu / gửi của webpush.py.
type Store struct {
	DB  *db.DB
	Net *netx.Net
	Now func() time.Time
	// RandHex = secrets.token_hex (test thay).
	RandHex func(n int) string
	mu      sync.Mutex
}

// New tạo Store.
func New(d *db.DB, n *netx.Net) *Store {
	return &Store{DB: d, Net: n, Now: time.Now, RandHex: func(k int) string {
		b := make([]byte, k)
		_, _ = rand.Read(b)
		return hex.EncodeToString(b)
	}}
}

func dumps(v any) string {
	s, _ := jsonx.Dumps(v, jsonx.PyDefault)
	return s
}

// Vapid = vapid(): khoá VAPID (tạo một lần; đổi khoá = mọi thiết bị đăng ký lại). Trả (d, public b64u).
func (s *Store) Vapid() (*big.Int, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, err := jsonx.Loads([]byte(orDef(s.DB.GetSetting(VapidSetting, ""), "{}"))); err == nil {
		if o, ok := v.(jsonx.Ordered); ok {
			d, _ := o.Get("d")
			pub, _ := o.Get("public")
			ds, ok1 := d.(string)
			ps, ok2 := pub.(string)
			if ok1 && ok2 && ds != "" && ps != "" {
				if dv, ok := new(big.Int).SetString(ds, 16); ok {
					return dv, ps, nil
				}
				// int(d, 16) của Python báo lỗi khi ký → coi như hỏng, không tạo khoá mới (giữ như Python: lỗi khi gửi)
				return nil, ps, errors.New("invalid literal for int() with base 16: " + pyRepr(ds))
			}
		}
	}
	d, pub, err := Keypair()
	if err != nil {
		return nil, "", err
	}
	ps := B64u(pub)
	v := jsonx.Ordered{{Key: "d", Val: d.Text(16)}, {Key: "public", Val: ps}, {Key: "created", Val: s.Now().Unix()}}
	if err := s.DB.SetSetting(VapidSetting, dumps(v)); err != nil {
		return nil, "", err
	}
	return d, ps, nil
}

func pyRepr(s string) string { return "'" + strings.ReplaceAll(s, "'", `\'`) + "'" }

func orDef(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// PublicKey = public_key().
func (s *Store) PublicKey() (string, error) {
	_, p, err := s.Vapid()
	return p, err
}

// origin = f"{p.scheme}://{p.netloc}" của urlparse.
func origin(endpoint string) string {
	scheme, rest := "", endpoint
	if i := strings.Index(endpoint, "://"); i > 0 {
		scheme, rest = endpoint[:i], endpoint[i+3:]
	} else if i := strings.Index(endpoint, ":"); i > 0 {
		return endpoint[:i] + "://"
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return strings.ToLower(scheme) + "://" + rest
}

// VapidHeader = vapid_headers(endpoint)["Authorization"].
func (s *Store) VapidHeader(endpoint string, now int64) (string, error) {
	d, pub, err := s.Vapid()
	if err != nil {
		return "", err
	}
	claims := jsonx.Ordered{{Key: "aud", Val: origin(endpoint)}, {Key: "exp", Val: now + 12*3600}, {Key: "sub", Val: DefaultSubject}}
	cj, _ := jsonx.Dumps(claims, jsonx.Options{EnsureASCII: true, ItemSep: ",", KeySep: ":"})
	signing := B64u([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + B64u([]byte(cj))
	sig, err := Sign(d, []byte(signing))
	if err != nil {
		return "", err
	}
	return "vapid t=" + signing + "." + B64u(sig) + ", k=" + pub, nil
}

func hkdf(salt, ikm, info []byte, n int) []byte {
	prk := mac(salt, ikm)
	return mac(prk, info, []byte{1})[:n]
}

// Encrypt = encrypt(): một bản ghi aes128gcm. asPriv / salt = nil → ngẫu nhiên (chỉ test truyền vào).
func Encrypt(payload, uaPublic, authSecret []byte, asPriv *big.Int, salt []byte) ([]byte, error) {
	if len(payload) > MaxPayload {
		return nil, errors.New("Push message too large")
	}
	if len(authSecret) != 16 {
		return nil, errors.New("Invalid auth secret")
	}
	if err := DecodePoint(uaPublic); err != nil {
		return nil, err
	}
	var asPublic []byte
	var err error
	if asPriv == nil {
		asPriv, asPublic, err = Keypair()
	} else {
		asPublic, err = PublicFromPrivate(asPriv)
	}
	if err != nil {
		return nil, err
	}
	if salt == nil {
		salt = make([]byte, 16)
		_, _ = rand.Read(salt)
	}
	secret, err := ECDH(asPriv, uaPublic)
	if err != nil {
		return nil, err
	}
	ikm := hkdf(authSecret, secret, append(append([]byte("WebPush: info\x00"), uaPublic...), asPublic...), 32)
	cek := hkdf(salt, ikm, []byte("Content-Encoding: aes128gcm\x00"), 16)
	nonce := hkdf(salt, ikm, []byte("Content-Encoding: nonce\x00"), 12)
	blk, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(blk)
	header := append([]byte{}, salt...)
	header = binary.BigEndian.AppendUint32(header, RecordSize)
	header = append(header, byte(len(asPublic)))
	header = append(header, asPublic...)
	return append(header, gcm.Seal(nil, nonce, append(append([]byte{}, payload...), 2), nil)...), nil
}

// ---- thiết bị

// Subscriptions = subscriptions().
func (s *Store) Subscriptions() []jsonx.Ordered {
	v, err := jsonx.Loads([]byte(orDef(s.DB.GetSetting(SubsSetting, "[]"), "[]")))
	if err != nil {
		return nil
	}
	arr, _ := v.([]any)
	out := make([]jsonx.Ordered, 0, len(arr))
	for _, x := range arr {
		o, _ := x.(jsonx.Ordered)
		out = append(out, o)
	}
	return out
}

func (s *Store) save(items []jsonx.Ordered) {
	arr := make([]any, len(items))
	for i, x := range items {
		arr[i] = x
	}
	_ = s.DB.SetSetting(SubsSetting, dumps(arr))
}

func get(o jsonx.Ordered, k string) any {
	v, _ := o.Get(k)
	return v
}

func hostname(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func orInt(v any) any {
	if v == nil {
		return int64(0)
	}
	return v
}

// PublicSub = public_sub(s).
func PublicSub(sub jsonx.Ordered) jsonx.Ordered {
	ep := sub.Str("endpoint")
	host := hostname(ep)
	service := host
	switch {
	case strings.HasSuffix(host, "push.apple.com"):
		service = "Apple"
	case strings.Contains(host, "googleapis.com"):
		service = "Google"
	case strings.Contains(host, "mozilla"):
		service = "Mozilla"
	case strings.Contains(host, "notify.windows.com"):
		service = "Microsoft"
	}
	sum := sha256.Sum256([]byte(ep))
	def := func(k string, d any) any {
		if v, ok := sub.Get(k); ok {
			return v
		}
		return d
	}
	return jsonx.Ordered{{Key: "id", Val: get(sub, "id")}, {Key: "name", Val: def("name", "")}, {Key: "user", Val: def("user", "")},
		{Key: "service", Val: service}, {Key: "ep", Val: hex.EncodeToString(sum[:])[:16]}, {Key: "created", Val: def("created", int64(0))},
		{Key: "last_ok", Val: def("last_ok", int64(0))}, {Key: "last_error", Val: redact.Text(sub.Str("last_error"), sub.Str("endpoint"), sub.Str("auth"))}}
}

func isSpace(r rune) bool { return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) }

func cut(s string, n int) string {
	i := 0
	for p := range s {
		if i == n {
			return s[:p]
		}
		i++
	}
	return s
}

// cleanName = re.sub(r"\s+", " ", name.strip())[:60] or "Device".
func cleanName(name string) string {
	name = strings.TrimFunc(name, isSpace)
	var b strings.Builder
	space := false
	for _, r := range name {
		if isSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	out := cut(b.String(), 60)
	if out == "" {
		return "Device"
	}
	return out
}

func pyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return ""
	}
	return fmt.Sprint(v)
}

// Add = add(subscription, name, user): lỗi = ValueError (400).
func (s *Store) Add(sub jsonx.Ordered, name, user string) (jsonx.Ordered, error) {
	endpoint := pyStr(get(sub, "endpoint"))
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || len([]rune(endpoint)) > 2048 {
		return nil, errors.New("Invalid push subscription (endpoint must be HTTPS)")
	}
	keys, _ := get(sub, "keys").(jsonx.Ordered) // không phải dict → khoá rỗng → lỗi bên dưới (như Python)
	bad := errors.New("Invalid push subscription keys")
	p256, _ := get(keys, "p256dh").(string)
	auth, _ := get(keys, "auth").(string)
	if pk, err := B64uDec(p256); err != nil || DecodePoint(pk) != nil {
		return nil, bad
	}
	if a, err := B64uDec(auth); err != nil || len(a) != 16 {
		return nil, bad
	}
	name = cleanName(name)
	s.mu.Lock()
	defer s.mu.Unlock()
	var items []jsonx.Ordered
	for _, x := range s.Subscriptions() {
		if x.Str("endpoint") != endpoint {
			items = append(items, x)
		}
	}
	if len(items) >= MaxSubs {
		return nil, fmt.Errorf("At most %d devices", MaxSubs)
	}
	rec := jsonx.Ordered{{Key: "id", Val: s.RandHex(5)}, {Key: "endpoint", Val: endpoint}, {Key: "p256dh", Val: get(keys, "p256dh")},
		{Key: "auth", Val: get(keys, "auth")}, {Key: "name", Val: name}, {Key: "user", Val: user}, {Key: "created", Val: s.Now().Unix()},
		{Key: "last_ok", Val: int64(0)}, {Key: "last_error", Val: ""}}
	s.save(append(items, rec))
	return rec, nil
}

// Remove = remove(id): bản ghi đã xoá (nil nếu không có).
func (s *Store) Remove(id string) jsonx.Ordered {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := s.Subscriptions()
	var rec jsonx.Ordered
	var keep []jsonx.Ordered
	for _, x := range items {
		if v, _ := x.Get("id"); v == id {
			if rec == nil {
				rec = x
			}
			continue
		}
		keep = append(keep, x)
	}
	if rec != nil {
		s.save(keep)
	}
	return rec
}

func (s *Store) mark(id any, ok bool, msg string, drop bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := s.Subscriptions()
	if drop {
		var keep []jsonx.Ordered
		for _, x := range items {
			if v, _ := x.Get("id"); v != id {
				keep = append(keep, x)
			}
		}
		s.save(keep)
		return
	}
	for i, x := range items {
		if v, _ := x.Get("id"); v == id {
			if ok {
				items[i] = x.Set("last_ok", s.Now().Unix()).Set("last_error", "")
			} else {
				items[i] = x.Set("last_error", cut(msg, 200))
			}
		}
	}
	s.save(items)
}

// ---- gửi

func sendOne(ctx context.Context, s *Store, cl *netx.Client, sub jsonx.Ordered, message jsonx.Ordered, urgent bool) (bool, string) {
	name := pyStr(get(sub, "name"))
	if _, has := sub.Get("name"); !has {
		name = "None"
	}
	id := get(sub, "id")
	msg, _ := jsonx.Dumps(message, jsonx.Options{ItemSep: ",", KeySep: ":"})
	pk, _ := B64uDec(sub.Str("p256dh"))
	au, _ := B64uDec(sub.Str("auth"))
	body, err := Encrypt([]byte(msg), pk, au, nil, nil)
	if err != nil {
		return false, err.Error()
	}
	auth, err := s.VapidHeader(sub.Str("endpoint"), s.Now().Unix())
	if err != nil {
		return false, err.Error()
	}
	urg := "normal"
	if urgent {
		urg = "high"
	}
	h := http.Header{}
	h.Set("Authorization", auth)
	h.Set("TTL", "86400")
	h.Set("Content-Encoding", "aes128gcm")
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Urgency", urg)
	r, err := cl.Do(ctx, &netx.Request{Method: "POST", URL: sub.Str("endpoint"), Header: h, Body: body})
	if err != nil {
		var rl *netx.RateLimited
		if !errors.As(err, &rl) {
			s.mark(id, false, "connection: "+cut(redact.Text(err.Error(), sub.Str("endpoint")), 150), false)
			return false, name + ": cannot reach the push service"
		}
		return false, err.Error()
	}
	switch r.Status {
	case 200, 201, 202, 204:
		s.mark(id, true, "", false)
		return true, name + ": OK"
	case 404, 410:
		s.mark(id, false, "", true)
		return false, name + ": subscription expired — removed (turn notifications on again on that device)"
	}
	detail := strings.TrimFunc(cut(redact.Text(cut(logs.DecodeReplace(r.Body), 4000), sub.Str("endpoint"), sub.Str("auth")), 150), isSpace)
	code := fmt.Sprint(r.Status)
	s.mark(id, false, "HTTP "+code+" "+detail, false)
	return false, strings.TrimFunc(name+": push service answered HTTP "+code+" "+detail, isSpace)
}

// SendAll = send_all(): gửi tới mọi thiết bị (hoặc một — only). badge < 0 = không gửi badge.
func (s *Store) SendAll(ctx context.Context, title, body, urlPath, tag string, urgent bool, only string, badge *int64) (bool, string) {
	var targets []jsonx.Ordered
	for _, x := range s.Subscriptions() {
		if v, _ := x.Get("id"); only == "" || v == only {
			targets = append(targets, x)
		}
	}
	if len(targets) == 0 {
		return false, "No device has turned on push notifications yet"
	}
	if tag == "" {
		tag = "appmanager"
	}
	msg := jsonx.Ordered{{Key: "title", Val: cut(title, 200)}, {Key: "body", Val: cut(body, 1500)}, {Key: "url", Val: urlPath},
		{Key: "tag", Val: tag}, {Key: "ts", Val: s.Now().Unix()}}
	if badge != nil {
		msg = append(msg, jsonx.KV{Key: "badge", Val: max(0, *badge)})
	}
	cl := s.Net.Client(netx.Options{Timeout: 15 * time.Second})
	defer cl.Close()
	ok := false
	var parts []string
	for _, t := range targets {
		o, m := sendOne(ctx, s, cl, t, msg, urgent)
		ok = ok || o
		parts = append(parts, m)
	}
	return ok, cut(strings.Join(parts, "; "), 500)
}
