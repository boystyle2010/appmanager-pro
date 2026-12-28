package notify

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/i18n"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
	"github.com/boystyle2010/appmanager-pro/go/internal/redact"
)

// Notifier = module notify.py: kênh thông báo, giờ im lặng, hàng đợi gửi, nguồn sự kiện.
type Notifier struct {
	DB     *db.DB
	Net    *netx.Net
	Langs  *i18n.Store
	Docker *docker.Client
	// AppDataDir / DataDir: thư mục theo dõi ổ đĩa (check_disk).
	AppDataDir, DataDir string
	// Busy = tên các app đang được cập nhật (khoá _UPDATE_LOCKS) — gắn ở đợt 4.
	Busy func() map[string]bool
	// AfterUpdate = vulnscan.after_update(container) — gắn ở bước 3.7.
	AfterUpdate func(container string)
	// Email / WebPush: kênh không qua HTTP thường — gắn ở bước 3.3.
	Email   func(cfg jsonx.Ordered, title, body string) (bool, string)
	WebPush func(title, body string, urgent bool, tag, url string, badge any) (bool, string)

	Now   func() time.Time
	Sleep func(time.Duration)
	// RandHex / RandBytes: secrets.token_hex / token_bytes (test thay để so với Python).
	RandHex   func(nbytes int) string
	RandBytes func(n int) []byte

	// ListContainers = client.containers.list(all=True) (test thay bằng danh sách giả).
	ListContainers func(ctx context.Context) ([]docker.Obj, error)
	// notifyHook / enqueueHook: chỉ cho test (ghi lại lời gọi notify() / tin xếp hàng thay vì gửi).
	notifyHook  func(event, title, body string, data jsonx.Ordered)
	enqueueHook func(j job)

	mu sync.Mutex // đọc-sửa-ghi danh sách kênh

	qmu     sync.Mutex
	queues  map[string][]job // theo id kênh
	sending map[string]bool  // kênh đang có luồng gửi
	pending int

	hmu         sync.Mutex
	health      map[string]healthState
	healthReady bool
}

// New tạo Notifier.
func New(d *db.DB, n *netx.Net, langs *i18n.Store, dk *docker.Client, appData, data string) *Notifier {
	x := &Notifier{DB: d, Net: n, Langs: langs, Docker: dk, AppDataDir: appData, DataDir: data, Now: time.Now, Sleep: time.Sleep,
		RandHex: func(k int) string { return hex.EncodeToString(randBytes(k)) }, RandBytes: randBytes,
		health: map[string]healthState{}, queues: map[string][]job{}, sending: map[string]bool{}}
	x.ListContainers = func(ctx context.Context) ([]docker.Obj, error) { return x.Docker.Containers(ctx, true) }
	return x
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func dumps(v any) string {
	s, err := jsonx.Dumps(v, jsonx.PyDefault)
	if err != nil {
		return "[]"
	}
	return s
}

func loads(s string) (any, bool) {
	v, err := jsonx.Loads([]byte(s))
	return v, err == nil
}

func (n *Notifier) setting(key, def string) string {
	v := n.DB.GetSetting(key, def)
	if v == "" {
		return def
	}
	return v
}

// ---- kênh

// Channel helpers
func chStr(c jsonx.Ordered, k string) string { return c.Str(k) }

func chCfg(c jsonx.Ordered) jsonx.Ordered {
	cfg, _ := get(c, "config").(jsonx.Ordered)
	return cfg
}

// iterKeys = list(x) của Python cho giá trị JSON (list → phần tử, dict → khoá, chuỗi → ký tự).
func iterKeys(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case jsonx.Ordered:
		out := make([]any, len(x))
		for i, kv := range x {
			out[i] = kv.Key
		}
		return out, true
	case string:
		out := []any{}
		for _, r := range x {
			out = append(out, string(r))
		}
		return out, true
	}
	return nil, false
}

// Channels = channels(): kênh hợp lệ + tự bật sự kiện mới cho kênh đã có (một lần).
func (n *Notifier) Channels() []jsonx.Ordered {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.channelsLocked()
}

func (n *Notifier) channelsLocked() []jsonx.Ordered {
	v, ok := loads(n.setting("notify_channels", "[]"))
	if !ok {
		return nil
	}
	raw, ok := iterKeys(v)
	if !ok {
		return nil
	}
	var items []jsonx.Ordered
	for _, x := range raw {
		c, ok := x.(jsonx.Ordered)
		if !ok {
			continue
		}
		if t, ok := get(c, "type").(string); ok && contains(ChannelTypes, t) {
			items = append(items, c)
		}
	}
	known := map[string]bool{}
	if kv, ok := loads(n.setting("notify_known_events", "[]")); ok {
		if ks, ok := iterKeys(kv); ok {
			for _, k := range ks {
				if s, ok := k.(string); ok {
					known[s] = true
				} else if k != nil {
					known["\x00"] = true // phần tử khác chuỗi: tập không rỗng nhưng không khớp sự kiện nào
				}
			}
		}
	}
	if len(known) == 0 {
		for _, e := range baseEvents {
			known[e] = true
		}
	}
	var fresh []string
	for _, e := range Events {
		if !known[e] {
			fresh = append(fresh, e)
		}
	}
	if len(fresh) > 0 {
		for i, c := range items {
			cur, _ := iterKeys(get(c, "events"))
			if !truthy(get(c, "events")) {
				cur = nil
			}
			seen := map[any]bool{}
			out := []any{}
			for _, e := range append(append([]any{}, cur...), strsAny(fresh)...) {
				if k, ok := hashKey(e); ok && !seen[k] {
					seen[k] = true
					out = append(out, e)
				}
			}
			items[i] = c.Set("events", out)
		}
		if len(items) > 0 {
			n.saveChannelsLocked(items)
		}
		_ = n.DB.SetSetting("notify_known_events", dumps(strsAny(Events)))
	}
	return items
}

func hashKey(v any) (any, bool) {
	switch x := v.(type) {
	case string, bool, nil:
		return x, true
	case interface{ String() string }:
		return "#" + x.String(), true
	}
	return nil, false
}

func strsAny(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

func (n *Notifier) saveChannelsLocked(items []jsonx.Ordered) {
	arr := make([]any, len(items))
	for i, c := range items {
		arr[i] = c
	}
	_ = n.DB.SetSetting("notify_channels", dumps(arr))
}

// Masked = masked_channels(): ô bí mật thành "" + has_<ô> = true.
func (n *Notifier) Masked() []any {
	out := []any{}
	for _, c := range n.Channels() {
		cfg := append(jsonx.Ordered{}, chCfg(c)...)
		for _, f := range secretFields[chStr(c, "type")] {
			if truthy(get(cfg, f)) {
				cfg = cfg.Set(f, "")
				cfg = cfg.Set("has_"+f, true)
			}
		}
		row := append(jsonx.Ordered{}, c...).Set("config", cfg)
		if last, _ := get(c, "last").(jsonx.Ordered); truthy(get(last, "detail")) { // dòng lưu từ bản cũ có thể còn bí mật
			row = row.Set("last", append(jsonx.Ordered{}, last...).Set("detail", safeText(c, pyStr(get(last, "detail")), 200)))
		}
		out = append(out, row)
	}
	return out
}

// safeText = _safe(): câu lỗi đã bỏ URL + mọi bí mật của kênh. Lọc TRƯỚC rồi mới cắt (cắt trước sẽ để lại nửa Token).
func safeText(ch jsonx.Ordered, text string, limit int) string {
	cfg, t := chCfg(ch), chStr(ch, "type")
	var vals []string
	for _, f := range secretFields[t] {
		if v := get(cfg, f); truthy(v) {
			vals = append(vals, pyStr(v))
		}
	}
	if t == "email" && truthy(get(cfg, "password")) { // máy chủ SMTP có thể lặp lại lệnh AUTH
		pw := cfg.Str("password")
		for _, x := range []string{pw, "\x00" + cfg.Str("username") + "\x00" + pw} {
			vals = append(vals, base64.StdEncoding.EncodeToString([]byte(x)))
		}
	}
	return cut(redact.Text(text, vals...), limit)
}

// isDigits = str.isdigit() (chữ số Unicode).
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// digitsInt64 = int(s) cho chuỗi isdigit, trần 2^40 (cùng bản 64-bit).
// Nhân trước khi kẹp sẽ tràn int64 nếu chuỗi dài (v*10 bọc vòng thành số âm). Kẹp trước khi nhân.
func digitsInt64(s string) int64 {
	const cap = int64(1) << 40
	var v int64
	for _, r := range s {
		d := 0
		for _, rt := range unicode.Nd.R16 {
			if uint16(r) >= rt.Lo && uint16(r) <= rt.Hi && r <= 0xffff {
				d = int(uint16(r)-rt.Lo) % 10
				break
			}
		}
		if r > 0xffff {
			for _, rt := range unicode.Nd.R32 {
				if uint32(r) >= rt.Lo && uint32(r) <= rt.Hi {
					d = int(uint32(r)-rt.Lo) % 10
					break
				}
			}
		}
		if v > cap/10 {
			return cap
		}
		v = v*10 + int64(d)
		if v > cap {
			return cap
		}
	}
	return v
}

// digitsInt = digitsInt64 thu về int (armv7 int chỉ 32 bit — không tràn).
func digitsInt(s string) int {
	v := digitsInt64(s)
	if v > int64(math.MaxInt) {
		return math.MaxInt
	}
	return int(v)
}

// split = _split(v).
func split(v string) []string {
	v = strings.NewReplacer(";", ",", "\n", ",").Replace(v)
	var out []string
	for _, x := range strings.Split(v, ",") {
		if x = strip(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// title = str.title() cho tên loại kênh (chữ thường ASCII).
func title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// Upsert = upsert_channel(data): lỗi = ValueError (400 với câu lỗi).
func (n *Notifier) Upsert(data jsonx.Ordered) (jsonx.Ordered, error) {
	ctype, _ := get(data, "type").(string)
	if !contains(ChannelTypes, ctype) {
		return nil, errors.New("Unknown channel type")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	items := n.channelsLocked()
	cid := pyStrOr(get(data, "id"))
	if cid == "" {
		cid = n.RandHex(6)
	}
	var old jsonx.Ordered
	for _, c := range items {
		if v, _ := c.Get("id"); v == cid {
			old = c
			break
		}
	}
	cfg := jsonx.Ordered{}
	in, _ := get(data, "config").(jsonx.Ordered)
	for _, kv := range in {
		if strings.HasPrefix(kv.Key, "has_") || kv.Val == nil {
			continue
		}
		cfg = cfg.Set(kv.Key, strip(pyStr(kv.Val)))
	}
	if old != nil && get(old, "type") == ctype {
		oc := chCfg(old)
		// Apprise dùng Key HOẶC danh sách URL: nhập cái mới thì bỏ cái cũ (Key cũ còn lại sẽ thắng URL vừa nhập)
		other := map[string]string{}
		if ctype == "apprise" {
			switch {
			case truthy(get(cfg, "urls")):
				other["key"] = "urls"
			case truthy(get(cfg, "key")):
				other["urls"] = "key"
			}
		}
		for _, f := range secretFields[ctype] {
			if !truthy(get(cfg, f)) && other[f] == "" {
				v, ok := oc.Get(f)
				if !ok {
					v = ""
				}
				cfg = cfg.Set(f, v)
			}
		}
	}
	var missing []string
	for _, f := range requiredFields[ctype] {
		if !truthy(get(cfg, f)) {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return nil, errors.New("Missing: " + strings.Join(missing, ", "))
	}
	for _, k := range []string{"server", "url", "webhook_url"} {
		v := cfg.Str(k)
		if truthy(get(cfg, k)) && !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
			return nil, errors.New(k + " must start with http:// or https://")
		}
	}
	if ctype == "email" {
		sec := cfg.Str("security")
		if sec == "" {
			sec = "starttls"
		}
		cfg = cfg.Set("security", sec)
		if sec != "starttls" && sec != "ssl" && sec != "none" {
			return nil, errors.New("security must be starttls, ssl or none")
		}
		port := cfg.Str("port")
		if port == "" {
			port = "587"
			if sec == "ssl" {
				port = "465"
			}
		}
		if !isDigits(port) || digitsInt(port) <= 0 || digitsInt(port) >= 65536 {
			return nil, errors.New("Invalid SMTP port")
		}
		cfg = cfg.Set("port", port)
		ok := strings.Contains(cfg.Str("sender"), "@")
		for _, x := range split(cfg.Str("to")) {
			ok = ok && strings.Contains(x, "@")
		}
		if !ok {
			return nil, errors.New("Enter valid e-mail addresses")
		}
	}
	if ctype == "apprise" && !(truthy(get(cfg, "urls")) || truthy(get(cfg, "key"))) {
		return nil, errors.New("Enter Apprise URLs or a configuration key")
	}
	if get(cfg, "encrypt") == "1" {
		if ctype != "bark" && ctype != "webhook" {
			return nil, errors.New("Content encryption is only available for Bark and Webhook")
		}
		key := cfg.Str("enc_key")
		if ctype == "bark" {
			if l := len(key); (l != 16 && l != 24 && l != 32) || len(cfg.Str("enc_iv")) != 16 {
				return nil, errors.New("Bark encryption: the key must be 16, 24 or 32 characters (AES128/192/256) and the IV 16 characters")
			}
		} else if len([]rune(key)) < 16 {
			return nil, errors.New("Webhook encryption: use a key of at least 16 characters")
		}
	} else {
		cfg = del(cfg, "encrypt")
	}
	name := pyStrOr(get(data, "name"))
	if name == "" {
		name = title(ctype)
	}
	enabled := true
	if v, ok := data.Get("enabled"); ok {
		enabled = truthy(v)
	}
	evIn := get(data, "events")
	evList, _ := iterKeys(evIn)
	if !truthy(evIn) {
		evList = strsAny(Events)
	}
	events := []any{}
	for _, e := range evList {
		if s, ok := e.(string); ok && contains(Events, s) {
			events = append(events, s)
		}
	}
	last := any(jsonx.Ordered{})
	if old != nil && truthy(get(old, "last")) {
		last = get(old, "last")
	}
	ch := jsonx.Ordered{{Key: "id", Val: cid}, {Key: "type", Val: ctype}, {Key: "name", Val: cut(strip(name), 60)},
		{Key: "enabled", Val: enabled}, {Key: "private", Val: truthy(get(data, "private"))}, {Key: "events", Val: events},
		{Key: "config", Val: cfg}, {Key: "last", Val: last}}
	out := make([]jsonx.Ordered, 0, len(items)+1)
	for _, c := range items {
		if v, _ := c.Get("id"); v != cid {
			out = append(out, c)
		}
	}
	n.saveChannelsLocked(append(out, ch))
	return ch, nil
}

func pyStrOr(v any) string {
	if !truthy(v) {
		return ""
	}
	return pyStr(v)
}

func del(o jsonx.Ordered, k string) jsonx.Ordered {
	out := make(jsonx.Ordered, 0, len(o))
	for _, kv := range o {
		if kv.Key != k {
			out = append(out, kv)
		}
	}
	return out
}

// Delete = delete_channel(id).
func (n *Notifier) Delete(cid string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []jsonx.Ordered
	for _, c := range n.channelsLocked() {
		if v, _ := c.Get("id"); v != cid {
			out = append(out, c)
		}
	}
	n.saveChannelsLocked(out)
}

// ByID tìm kênh theo id (nil nếu không có).
func (n *Notifier) ByID(cid string) jsonx.Ordered {
	for _, c := range n.Channels() {
		if v, _ := c.Get("id"); v == cid {
			return c
		}
	}
	return nil
}

func (n *Notifier) setLast(cid any, ok bool, detail string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	items := n.channelsLocked()
	for i, c := range items {
		if v, _ := c.Get("id"); v == cid {
			items[i] = c.Set("last", jsonx.Ordered{{Key: "ok", Val: ok}, {Key: "detail", Val: cut(detail, 200)},
				{Key: "at", Val: n.Now().Unix()}})
		}
	}
	n.saveChannelsLocked(items)
}

// ---- cài đặt

// Settings = settings().
func (n *Notifier) Settings() jsonx.Ordered {
	disk := int64(90)
	if v := n.DB.GetSetting("notify_disk_pct", "90"); v != "" {
		if i, ok := pyInt(v); ok {
			disk = i
		}
	}
	return jsonx.Ordered{{Key: "quiet_enabled", Val: n.DB.GetSetting("notify_quiet_enabled", "false") == "true"},
		{Key: "quiet_start", Val: n.DB.GetSetting("notify_quiet_start", "22:00")},
		{Key: "quiet_end", Val: n.DB.GetSetting("notify_quiet_end", "07:00")},
		{Key: "disk_pct", Val: disk}, {Key: "lang", Val: n.Lang()}}
}

// pyInt = int(str) đơn giản (khoảng trắng hai đầu, dấu, chữ số, _ giữa các số).
func pyInt(s string) (int64, bool) {
	s = strip(s)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg, s = s[0] == '-', s[1:]
	}
	if !isDigits(strings.ReplaceAll(s, "_", "")) || strings.HasPrefix(s, "_") || strings.HasSuffix(s, "_") || strings.Contains(s, "__") {
		return 0, false
	}
	v := digitsInt64(strings.ReplaceAll(s, "_", ""))
	if neg {
		v = -v
	}
	return v, true
}

// SaveSettings = save_settings(data) (data đã bỏ trường None).
func (n *Notifier) SaveSettings(data map[string]any) {
	if v, ok := data["quiet_enabled"]; ok {
		s := "false"
		if truthy(v) {
			s = "true"
		}
		_ = n.DB.SetSetting("notify_quiet_enabled", s)
	}
	for _, key := range []string{"quiet_start", "quiet_end"} {
		v, _ := data[key].(string)
		r := []rune(v)
		if len(r) == 5 && r[2] == ':' && isDigits(string(r[:2])+string(r[3:])) {
			_ = n.DB.SetSetting("notify_"+key, v)
		}
	}
	if v, ok := data["disk_pct"].(int64); ok && v != 0 {
		_ = n.DB.SetSetting("notify_disk_pct", itoa(max(50, min(99, v))))
	}
	if v, ok := data["lang"].(string); ok && n.codes()[v] {
		_ = n.DB.SetSetting("notify_lang", v)
	}
}

func hhmm(s string) (int, bool) {
	r := []rune(s)
	if len(r) < 4 {
		return 0, false
	}
	h, m := string(r[:2]), string(r[3:])
	if !isDigits(h) || !isDigits(m) {
		return 0, false
	}
	return digitsInt(h)*60 + digitsInt(m), true
}

// InQuietHours = in_quiet_hours(now).
func (n *Notifier) InQuietHours() bool {
	s := n.Settings()
	if v, _ := s.Get("quiet_enabled"); v != true {
		return false
	}
	now := n.Now()
	cur := now.Hour()*60 + now.Minute()
	a, ok1 := hhmm(s.Str("quiet_start"))
	b, ok2 := hhmm(s.Str("quiet_end"))
	if !ok1 || !ok2 {
		return false
	}
	if a < b {
		return a <= cur && cur < b
	}
	return cur >= a || cur < b
}

// ---- giờ im lặng: để dành rồi gửi gộp

func (n *Notifier) deferMsg(event, title, body string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var items []any
	if v, ok := loads(n.setting("notify_deferred", "[]")); ok {
		items, _ = v.([]any)
	}
	items = append(items, jsonx.Ordered{{Key: "event", Val: event}, {Key: "title", Val: title}, {Key: "body", Val: body},
		{Key: "at", Val: n.Now().Unix()}})
	if len(items) > 100 {
		items = items[len(items)-100:]
	}
	_ = n.DB.SetSetting("notify_deferred", dumps(items))
}

// FlushDeferred = flush_deferred(): hết giờ im lặng → MỘT tin gộp cho mỗi kênh. Trả số kênh.
func (n *Notifier) FlushDeferred() int {
	if n.InQuietHours() {
		return 0
	}
	var items []any
	if v, ok := loads(n.setting("notify_deferred", "[]")); ok {
		items, _ = v.([]any)
	}
	if len(items) == 0 {
		return 0
	}
	_ = n.DB.SetSetting("notify_deferred", "[]")
	cnt := 0
	for _, ch := range n.Channels() {
		if !truthy(get(ch, "enabled")) {
			continue
		}
		evs, _ := iterKeys(get(ch, "events"))
		var parts []string
		for _, x := range items {
			it, _ := x.(jsonx.Ordered)
			if !anyIn(get(it, "event"), evs) {
				continue
			}
			parts = append(parts, strip(it.Str("title")+"\n"+it.Str("body")))
		}
		if len(parts) == 0 {
			continue
		}
		body := cut(strings.Join(parts, "\n\n"), 3800)
		n.enqueue(job{ch, n.Tr("digest"), body, "digest", jsonx.Ordered{{Key: "count", Val: int64(len(parts))}}})
		cnt++
	}
	return cnt
}

func anyIn(v any, xs []any) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}
