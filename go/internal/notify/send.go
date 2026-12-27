package notify

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/logs"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
)

// IconURL = ICON_URL (Bark trên iPhone tải ảnh từ địa chỉ công khai).
const IconURL = "https://raw.githubusercontent.com/boystyle2010/appmanager-pro/main/assets/icon.png"

var nativeStyle = map[string]bool{"webpush": true, "bark": true}

func isCritical(event string) bool { return contains(Critical, event) }

// OutRequest là một yêu cầu HTTP gửi ra (dựng riêng để test so từng byte với bản Python).
type OutRequest struct {
	Method string
	URL    string
	Header [][2]string // theo thứ tự (Content-Type do httpx tự thêm cũng có ở đây)
	Body   []byte
}

// special: kênh không gửi qua HTTP thường (email / webpush).
type special struct {
	kind        string
	title, body string
	urgent      bool
	tag, url    string
	badge       any
	cfg         jsonx.Ordered
}

// httpxJSON = json= của httpx 0.28: gọn, không ép ASCII.
func httpxJSON(v any) []byte {
	s, _ := jsonx.Dumps(v, jsonx.Options{ItemSep: ",", KeySep: ":"})
	return []byte(s)
}

func jsonReq(method, u string, v any, h ...[2]string) *OutRequest {
	return &OutRequest{Method: method, URL: u, Header: append(h, [2]string{"Content-Type", "application/json"}), Body: httpxJSON(v)}
}

// pyQuote = urllib.parse.quote(s, safe="") (UTF-8, chỉ giữ chữ / số / _.-~).
func pyQuote(s string, plus bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '.', c == '-', c == '~':
			b.WriteByte(c)
		case c == ' ' && plus:
			b.WriteByte('+')
		default:
			b.WriteString("%" + strings.ToUpper(hex.EncodeToString([]byte{c})))
		}
	}
	return b.String()
}

// htmlEscape = html.escape(s) (quote=True).
func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;").Replace(s)
}

func rstripSlash(s string) string { return strings.TrimRight(s, "/") }

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Build = phần dựng yêu cầu của _send(ch, title, body, event, data). nowUnix / nowMs: giờ dùng trong tin (webhook / Matrix).
func (n *Notifier) Build(ch jsonx.Ordered, title, body, event string, data jsonx.Ordered, nowUnix int64, nowMs int64) (*OutRequest, *special) {
	cfg := chCfg(ch)
	t := chStr(ch, "type")
	private := truthy(get(ch, "private")) && event != "test"
	if private {
		body, data = n.Tr("private_body"), jsonx.Ordered{}
	}
	if nativeStyle[t] {
		if private {
			title = plain(title)
		} else {
			title, body = n.Native(event, title, body, data)
		}
	}
	enc := cfg.Str("encrypt") == "1" && (t == "bark" || t == "webhook")
	text := strip(title + "\n" + body)
	c := func(k string) string { return cfg.Str(k) }
	crit := isCritical(event)
	switch t {
	case "email":
		return nil, &special{kind: "email", title: title, body: body, cfg: cfg}
	case "webpush":
		sp := &special{kind: "webpush", title: title, body: body, urgent: crit, tag: orStr(event, "appmanager"), url: "/"}
		if event == "update_available" {
			sp.url = "/?filter=updates"
			sp.badge = get(data, "pending")
		}
		return nil, sp
	case "telegram":
		return jsonReq("POST", "https://api.telegram.org/bot"+c("bot_token")+"/sendMessage", jsonx.Ordered{
			{Key: "chat_id", Val: c("chat_id")}, {Key: "text", Val: cut(text, 4000)}, {Key: "disable_web_page_preview", Val: true}}), nil
	case "discord":
		color := int64(0x0EA5E9)
		if crit {
			color = 0xE11D48
		} else if event == "update_success" {
			color = 0x10B981
		}
		return jsonReq("POST", c("webhook_url"), jsonx.Ordered{{Key: "username", Val: "AppManager Pro"}, {Key: "embeds", Val: []any{
			jsonx.Ordered{{Key: "title", Val: cut(title, 250)}, {Key: "description", Val: cut(body, 4000)}, {Key: "color", Val: color}}}}}), nil
	case "ntfy":
		server := rstripSlash(orStr(c("server"), "https://ntfy.sh"))
		var h [][2]string
		if c("token") != "" {
			h = append(h, [2]string{"Authorization", "Bearer " + c("token")})
		}
		prio := int64(3)
		if crit {
			prio = 4
		}
		return jsonReq("POST", server, jsonx.Ordered{{Key: "topic", Val: c("topic")}, {Key: "title", Val: title},
			{Key: "message", Val: orStr(body, title)}, {Key: "priority", Val: prio}, {Key: "tags", Val: []any{"appmanager"}}}, h...), nil
	case "gotify":
		prio := int64(4)
		if crit {
			prio = 8
		}
		return jsonReq("POST", rstripSlash(c("server"))+"/message?token="+pyQuote(c("app_token"), true), jsonx.Ordered{
			{Key: "title", Val: title}, {Key: "message", Val: orStr(body, title)}, {Key: "priority", Val: prio}}), nil
	case "slack", "mattermost":
		mark := "*"
		if t == "mattermost" {
			mark = "**"
		}
		return jsonReq("POST", c("webhook_url"), jsonx.Ordered{{Key: "text", Val: strip(mark + title + mark + "\n" + body)},
			{Key: "username", Val: "AppManager Pro"}}), nil
	case "googlechat":
		return jsonReq("POST", c("webhook_url"), jsonx.Ordered{{Key: "text", Val: strip("*" + title + "*\n" + body)}}), nil
	case "teams":
		color := "Default"
		if crit {
			color = "Attention"
		}
		card := jsonx.Ordered{{Key: "$schema", Val: "http://adaptivecards.io/schemas/adaptive-card.json"}, {Key: "type", Val: "AdaptiveCard"},
			{Key: "version", Val: "1.4"}, {Key: "body", Val: []any{
				jsonx.Ordered{{Key: "type", Val: "TextBlock"}, {Key: "text", Val: title}, {Key: "weight", Val: "Bolder"},
					{Key: "size", Val: "Medium"}, {Key: "wrap", Val: true}, {Key: "color", Val: color}},
				jsonx.Ordered{{Key: "type", Val: "TextBlock"}, {Key: "text", Val: orStr(body, " ")}, {Key: "wrap", Val: true}}}}}
		return jsonReq("POST", c("webhook_url"), jsonx.Ordered{{Key: "type", Val: "message"}, {Key: "attachments", Val: []any{
			jsonx.Ordered{{Key: "contentType", Val: "application/vnd.microsoft.card.adaptive"}, {Key: "contentUrl", Val: nil},
				{Key: "content", Val: card}}}}}), nil
	case "matrix":
		u := rstripSlash(c("server")) + "/_matrix/client/v3/rooms/" + pyQuote(c("room_id"), false) +
			"/send/m.room.message/amp" + itoa(nowMs) + n.RandHex(3)
		return jsonReq("PUT", u, jsonx.Ordered{{Key: "msgtype", Val: "m.text"}, {Key: "body", Val: text},
			{Key: "format", Val: "org.matrix.custom.html"},
			{Key: "formatted_body", Val: "<b>" + htmlEscape(title) + "</b><br>" + strings.ReplaceAll(htmlEscape(body), "\n", "<br>")}},
			[2]string{"Authorization", "Bearer " + c("access_token")}), nil
	case "signal":
		rec := []any{}
		for _, x := range split(c("recipients")) {
			rec = append(rec, x)
		}
		return jsonReq("POST", rstripSlash(c("server"))+"/v2/send", jsonx.Ordered{{Key: "message", Val: text},
			{Key: "number", Val: c("number")}, {Key: "recipients", Val: rec}}), nil
	case "bark":
		server := rstripSlash(orStr(c("server"), "https://api.day.app"))
		level := "active"
		if crit {
			level = "timeSensitive"
		}
		var payload jsonx.Ordered
		if enc {
			pl, _ := jsonx.Dumps(jsonx.Ordered{{Key: "title", Val: title}, {Key: "body", Val: orStr(body, title)},
				{Key: "group", Val: "AppManager Pro"}, {Key: "level", Val: level}, {Key: "icon", Val: IconURL}},
				jsonx.Options{ItemSep: ", ", KeySep: ": "})
			ct := cbcEncrypt([]byte(c("enc_key")), []byte(c("enc_iv")), []byte(pl))
			payload = jsonx.Ordered{{Key: "device_key", Val: c("device_key")}, {Key: "ciphertext", Val: base64.StdEncoding.EncodeToString(ct)},
				{Key: "iv", Val: c("enc_iv")}, {Key: "group", Val: "AppManager Pro"}, {Key: "level", Val: level}}
		} else {
			payload = jsonx.Ordered{{Key: "device_key", Val: c("device_key")}, {Key: "title", Val: title}, {Key: "body", Val: orStr(body, title)},
				{Key: "group", Val: "AppManager Pro"}, {Key: "level", Val: level}, {Key: "icon", Val: IconURL}}
		}
		return jsonReq("POST", server+"/push", payload), nil
	case "pushover":
		prio := "0"
		if crit {
			prio = "1"
		}
		form := [][2]string{{"token", c("app_token")}, {"user", c("user_key")}, {"title", cut(title, 250)},
			{"message", cut(orStr(body, title), 1024)}, {"priority", prio}}
		parts := make([]string, len(form))
		for i, p := range form {
			parts[i] = pyQuote(p[0], true) + "=" + pyQuote(p[1], true)
		}
		return &OutRequest{Method: "POST", URL: "https://api.pushover.net/1/messages.json",
			Header: [][2]string{{"Content-Type", "application/x-www-form-urlencoded"}}, Body: []byte(strings.Join(parts, "&"))}, nil
	case "pushbullet":
		return jsonReq("POST", "https://api.pushbullet.com/v2/pushes", jsonx.Ordered{{Key: "type", Val: "note"}, {Key: "title", Val: title},
			{Key: "body", Val: body}}, [2]string{"Access-Token", c("access_token")}), nil
	case "apprise":
		server := rstripSlash(c("server"))
		kind := "info"
		if crit {
			kind = "failure"
		} else if event == "update_success" {
			kind = "success"
		}
		payload := jsonx.Ordered{{Key: "title", Val: title}, {Key: "body", Val: orStr(body, title)}, {Key: "type", Val: kind}}
		if c("key") != "" {
			return jsonReq("POST", server+"/notify/"+c("key"), payload), nil
		}
		return jsonReq("POST", server+"/notify", append(payload, jsonx.KV{Key: "urls", Val: c("urls")})), nil
	}
	// webhook
	if data == nil {
		data = jsonx.Ordered{}
	}
	payload := jsonx.Ordered{{Key: "event", Val: event}, {Key: "title", Val: title}, {Key: "message", Val: body}, {Key: "data", Val: data},
		{Key: "time", Val: nowUnix}, {Key: "source", Val: "appmanager-pro"}}
	pyDump := func(v any) string {
		s, _ := jsonx.Dumps(v, jsonx.Options{ItemSep: ", ", KeySep: ": "})
		return s
	}
	if enc {
		nonce := n.RandBytes(12)
		key := sha256.Sum256([]byte(c("enc_key")))
		blk, _ := aes.NewCipher(key[:])
		gcm, _ := cipher.NewGCM(blk)
		ct := gcm.Seal(nil, nonce, []byte(pyDump(payload)), nil)
		payload = jsonx.Ordered{{Key: "encrypted", Val: base64.StdEncoding.EncodeToString(append(append([]byte{}, nonce...), ct...))},
			{Key: "alg", Val: "AES-256-GCM"}, {Key: "source", Val: "appmanager-pro"}}
	}
	raw := []byte(pyDump(payload))
	h := [][2]string{{"Content-Type", "application/json"}}
	if c("secret") != "" {
		m := hmac.New(sha256.New, []byte(c("secret")))
		m.Write(raw)
		h = append(h, [2]string{"X-AppManager-Signature", "sha256=" + hex.EncodeToString(m.Sum(nil))})
	}
	return &OutRequest{Method: "POST", URL: c("url"), Header: h, Body: raw}, nil
}

// cbcEncrypt = aes.cbc_encrypt (PKCS7).
func cbcEncrypt(key, iv, plain []byte) []byte {
	blk, err := aes.NewCipher(key)
	if err != nil || len(iv) != aes.BlockSize {
		return nil
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	buf := append(append([]byte{}, plain...), make([]byte, pad)...)
	for i := len(plain); i < len(buf); i++ {
		buf[i] = byte(pad)
	}
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(buf, buf)
	return buf
}

// send = _send(): gửi 1 lần → (ok, chi tiết).
func (n *Notifier) send(ctx context.Context, ch jsonx.Ordered, title, body, event string, data jsonx.Ordered) (bool, string) {
	now := n.Now()
	req, sp := n.Build(ch, title, body, event, data, now.Unix(), now.UnixMilli())
	if sp != nil {
		switch sp.kind {
		case "email":
			if n.Email == nil {
				return false, "SMTP: e-mail is not available in this build yet"
			}
			ok, detail := n.Email(sp.cfg, sp.title, sp.body)
			if rest, found := strings.CutPrefix(detail, "SMTP: "); found && !ok {
				detail = "SMTP: " + safeText(ch, rest, 180)
			}
			return ok, detail
		default:
			if n.WebPush == nil {
				return false, "Web Push is not available in this build yet"
			}
			return n.WebPush(sp.title, sp.body, sp.urgent, sp.tag, sp.url, sp.badge)
		}
	}
	cl := n.Net.Client(netx.Options{Timeout: 15 * time.Second})
	defer cl.Close()
	h := http.Header{}
	for _, p := range req.Header {
		h.Add(p[0], p[1])
	}
	if _, err := url.Parse(req.URL); err != nil {
		return false, safeText(ch, err.Error(), 200)
	}
	resp, err := cl.Do(ctx, &netx.Request{Method: req.Method, URL: req.URL, Header: h, Body: req.Body})
	if err != nil {
		return false, safeText(ch, err.Error(), 200)
	}
	ok := resp.Status >= 200 && resp.Status < 300
	detail := "HTTP " + itoa(int64(resp.Status))
	if !ok {
		detail += ": " + safeText(ch, cut(logs.DecodeReplace(resp.Body), 4000), 150)
	}
	return ok, detail
}

// deliver = _deliver(): thử 3 lần (trừ khi 4xx khác 429), nghỉ 2 / 4 / 6 giây, ghi kết quả cuối vào kênh.
func (n *Notifier) deliver(ch jsonx.Ordered, title, body, event string, data jsonx.Ordered) (bool, string) {
	ok, detail := false, ""
	for attempt := 0; attempt < 3; attempt++ {
		ok, detail = n.sendSafe(ch, title, body, event, data)
		if ok || (strings.HasPrefix(detail, "HTTP 4") && !strings.HasPrefix(detail, "HTTP 429")) {
			break
		}
		n.Sleep(time.Duration(2*(attempt+1)) * time.Second)
	}
	id, _ := ch.Get("id")
	n.setLast(id, ok, detail)
	return ok, detail
}

func (n *Notifier) sendSafe(ch jsonx.Ordered, title, body, event string, data jsonx.Ordered) (ok bool, detail string) {
	defer func() {
		if r := recover(); r != nil {
			ok, detail = false, safeText(ch, fmt.Sprint(r), 200)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	return n.send(ctx, ch, title, body, event, data)
}

// ---- hàng đợi (mỗi kênh một luồng, như _run_worker)

type job struct {
	ch          jsonx.Ordered
	title, body string
	event       string
	data        jsonx.Ordered
}

// maxQueued: số tin chờ tối đa mỗi kênh. Quá thì bỏ tin thường cũ nhất (tin nghiêm trọng chỉ bị bỏ khi cả hàng đợi
// là tin nghiêm trọng).
const maxQueued = 200

// enqueue: mỗi kênh có hàng đợi và luồng gửi riêng (FIX-49) — kênh chậm / chết không giữ tin của kênh khác; trong một
// kênh, tin nghiêm trọng đi trước tin thường.
func (n *Notifier) enqueue(j job) {
	if n.enqueueHook != nil {
		n.enqueueHook(j)
		return
	}
	id := j.ch.Str("id")
	n.qmu.Lock()
	defer n.qmu.Unlock()
	q := n.queues[id]
	if isCritical(j.event) {
		at := 0
		for at < len(q) && isCritical(q[at].event) {
			at++
		}
		q = append(q[:at:at], append([]job{j}, q[at:]...)...)
	} else {
		q = append(q, j)
	}
	n.pending++
	if len(q) > maxQueued {
		drop := 0
		for i := range q {
			if !isCritical(q[i].event) {
				drop = i
				break
			}
		}
		slog.Warn("notification queue is full, dropped a message", "channel", id, "event", q[drop].event)
		q = append(q[:drop:drop], q[drop+1:]...)
		n.pending--
	}
	n.queues[id] = q
	if !n.sending[id] {
		n.sending[id] = true
		go n.worker(id)
	}
}

// worker gửi lần lượt tin của một kênh rồi tự kết thúc khi hết tin.
func (n *Notifier) worker(id string) {
	for {
		n.qmu.Lock()
		q := n.queues[id]
		if len(q) == 0 {
			delete(n.queues, id)
			delete(n.sending, id)
			n.qmu.Unlock()
			return
		}
		j := q[0]
		n.queues[id] = q[1:]
		n.qmu.Unlock()
		func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("notification crashed", "channel", id, "err", r)
				}
				n.qmu.Lock()
				n.pending--
				n.qmu.Unlock()
			}()
			n.deliver(j.ch, j.title, j.body, j.event, j.data)
		}()
	}
}

// WaitIdle = wait_idle(timeout) (cho test).
func (n *Notifier) WaitIdle(timeout time.Duration) {
	end := time.Now().Add(timeout)
	for {
		n.qmu.Lock()
		p := n.pending
		n.qmu.Unlock()
		if p == 0 || time.Now().After(end) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Notify = notify(event, title, body, data): gửi tới mọi kênh đang bật có chọn sự kiện. Trả số kênh xếp hàng.
func (n *Notifier) Notify(event, title, body string, data jsonx.Ordered) int {
	if n.notifyHook != nil {
		n.notifyHook(event, title, body, data)
		return 0
	}
	var targets []jsonx.Ordered
	for _, c := range n.Channels() {
		evs, _ := iterKeys(get(c, "events"))
		if truthy(get(c, "enabled")) && truthy(get(c, "events")) && anyIn(event, evs) {
			targets = append(targets, c)
		}
	}
	if len(targets) == 0 {
		return 0
	}
	if !isCritical(event) && n.InQuietHours() {
		n.deferMsg(event, title, body)
		return 0
	}
	if data == nil {
		data = jsonx.Ordered{}
	}
	for _, c := range targets {
		n.enqueue(job{c, title, body, event, data})
	}
	return len(targets)
}

// SendTest = send_test(ch): gửi tin thử ngay (đợi kết quả).
func (n *Notifier) SendTest(ch jsonx.Ordered) (bool, string) {
	return n.deliver(ch, n.Tr("test"), n.Tr("test_body"), "test", jsonx.Ordered{})
}
