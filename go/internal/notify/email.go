package notify

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"os"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// SendEmail = _send_email(cfg, title, body): SMTP (starttls / ssl / none), đăng nhập nếu có tên. Lỗi → "SMTP: …".
func SendEmail(cfg jsonx.Ordered, title, body string) (ok bool, detail string) {
	ok, detail, err := sendEmail(cfg, title, body)
	if err != nil {
		return false, "SMTP: " + err.Error() // send() lọc bí mật rồi mới cắt 180
	}
	return ok, detail
}

func asProto(err error) (*textproto.Error, bool) {
	var te *textproto.Error
	ok := errors.As(err, &te)
	return te, ok
}

// dataErr = SMTPDataError(code, resp).
func dataErr(err error) error {
	if te, ok := asProto(err); ok {
		return fmt.Errorf("(%d, %s)", te.Code, pyBytesRepr(te.Msg))
	}
	return err
}

func fqdn() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "localhost"
	}
	return h
}

// buildMessage dựng thư giống EmailMessage của Python (Subject, From, To, Date, Message-ID, nội dung text/plain UTF-8).
func buildMessage(cfg jsonx.Ordered, title, body string, now time.Time) ([]byte, error) {
	subject := cut(strings.ReplaceAll(title, "\n", " "), 200)
	for _, v := range []string{subject, cfg.Str("sender"), strings.Join(split(cfg.Str("to")), ", ")} {
		if strings.ContainsAny(v, "\r\n") { // EmailMessage từ chối (chống chèn header)
			return nil, errors.New("Header values may not contain linefeed or carriage return characters")
		}
	}
	content := title + "\n\n" + body + "\n\n— AppManager Pro"
	cte, payload := encodeText(content)
	if needsEncoding(subject) {
		subject = mime.BEncoding.Encode("utf-8", subject)
	}
	r, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	var b strings.Builder
	w := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	w("Subject", subject)
	w("From", cfg.Str("sender"))
	w("To", strings.Join(split(cfg.Str("to")), ", "))
	w("Date", now.Format("Mon, 02 Jan 2006 15:04:05 -0700"))
	w("Message-ID", fmt.Sprintf("<%d.%d.%d@appmanager-pro>", now.UnixNano()/1e4, os.Getpid(), r.Int64()))
	w("Content-Type", `text/plain; charset="utf-8"`)
	w("Content-Transfer-Encoding", cte)
	w("MIME-Version", "1.0")
	b.WriteString("\r\n")
	b.WriteString(payload)
	return []byte(b.String()), nil
}

// encodeText = email.contentmanager._encode_text (policy mặc định: dòng ≤ 78 byte → 7bit / 8bit; dài hơn → quoted-printable
// hoặc base64, cái nào ngắn hơn trên 10 dòng đầu). Kết quả có xuống dòng CRLF.
func encodeText(content string) (string, string) {
	content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(content, "\n")
	if lines[len(lines)-1] == "" { // bytes.splitlines() không tạo dòng rỗng sau ký tự xuống dòng cuối
		lines = lines[:len(lines)-1]
	}
	maxLen := 0
	for _, l := range lines {
		maxLen = max(maxLen, len(l))
	}
	crlf := strings.Join(lines, "\r\n") + "\r\n"
	if maxLen <= 78 {
		if needsEncoding(content) {
			return "8bit", crlf
		}
		return "7bit", crlf
	}
	sniff := strings.Join(lines[:min(10, len(lines))], "\r\n") + "\r\n"

	if len(qpEncode(sniff)) > len(base64.StdEncoding.EncodeToString([]byte(sniff)))+1 {
		return "base64", b64Lines([]byte(crlf))
	}
	return "quoted-printable", qpEncode(crlf)
}

func qpEncode(s string) string {
	var b strings.Builder
	w := quotedprintable.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	out := strings.ReplaceAll(b.String(), "\r\n", "\n")
	out = strings.ReplaceAll(out, "\n", "\r\n")
	if !strings.HasSuffix(out, "\r\n") {
		out += "\r\n"
	}
	return out
}

func b64Lines(data []byte) string {
	enc := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return b.String()
}

func needsEncoding(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

func sendEmail(cfg jsonx.Ordered, title, body string) (bool, string, error) {
	msg, err := buildMessage(cfg, title, body, time.Now())
	if err != nil {
		return false, "", err
	}
	sec := cfg.Str("security")
	if sec == "" {
		sec = "starttls"
	}
	port := 587
	if p := cfg.Str("port"); p != "" {
		if !isDigits(p) {
			return false, "", fmt.Errorf("invalid literal for int() with base 10: '%s'", p)
		}
		port = digitsInt(p)
	}
	host := cfg.Str("host")
	addr := net.JoinHostPort(host, fmt.Sprint(port))
	tcfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	d := &net.Dialer{Timeout: 20 * time.Second}
	if sec == "ssl" {
		conn, err = tls.DialWithDialer(d, "tcp", addr, tcfg)
	} else {
		conn, err = d.Dial("tcp", addr)
	}
	if err != nil {
		return false, "", err
	}
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return false, "", err
	}
	defer func() { _ = c.Quit() }()
	if err := c.Hello(fqdn()); err != nil {
		return false, "", err
	}
	if sec == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return false, "", errors.New("STARTTLS extension not supported by server.")
		}
		if err := c.StartTLS(tcfg); err != nil {
			return false, "", err
		}
	}
	if user := cfg.Str("username"); user != "" {
		if err := login(c, user, cfg.Str("password")); err != nil {
			return false, "", err
		}
	}
	to := split(cfg.Str("to"))
	sender := cfg.Str("sender")
	if err := c.Mail(sender); err != nil {
		if te, ok := asProto(err); ok { // SMTPSenderRefused(code, resp, from)
			return false, "", fmt.Errorf("(%d, %s, %s)", te.Code, pyBytesRepr(te.Msg), pyRepr(sender))
		}
		return false, "", err
	}
	var refused, refusedErr []string
	for _, r := range to {
		if err := c.Rcpt(r); err != nil {
			te, ok := asProto(err)
			if !ok {
				return false, "", err
			}
			refused = append(refused, r)
			refusedErr = append(refusedErr, fmt.Sprintf("%s: (%d, %s)", pyRepr(r), te.Code, pyBytesRepr(te.Msg)))
		}
	}
	if len(refused) == len(to) { // SMTPRecipientsRefused({rcpt: (code, resp)})
		_ = c.Reset()
		return false, "", fmt.Errorf("{%s}", strings.Join(refusedErr, ", "))
	}
	wc, err := c.Data()
	if err != nil {
		return false, "", dataErr(err)
	}
	if _, err := wc.Write(msg); err != nil {
		return false, "", err
	}
	if err := wc.Close(); err != nil {
		return false, "", dataErr(err)
	}
	if len(refused) > 0 {
		return false, "refused: " + strings.Join(refused, ", "), nil
	}
	return true, "SMTP OK", nil
}

// login = smtplib.SMTP.login(): thử lần lượt CRAM-MD5, PLAIN, LOGIN trong số máy chủ quảng bá (cả khi không mã hoá,
// như Python); cách nào bị từ chối (mã khác 235 / 503) thì thử cách kế tiếp trên CÙNG kết nối.
func login(c *smtp.Client, user, pass string) error {
	ok, mechs := c.Extension("AUTH")
	if !ok {
		return errors.New("SMTP AUTH extension not supported by server.")
	}
	adv := map[string]bool{}
	for _, m := range strings.Fields(strings.ToUpper(mechs)) {
		adv[m] = true
	}
	var last error
	tried := false
	for _, m := range []string{"CRAM-MD5", "PLAIN", "LOGIN"} {
		if !adv[m] {
			continue
		}
		tried = true
		code, msg, err := authOnce(c, m, user, pass)
		if err != nil {
			return err
		}
		if code == 235 || code == 503 {
			return nil
		}
		last = fmt.Errorf("(%d, %s)", code, pyBytesRepr(msg))
	}
	if !tried {
		return errors.New("No suitable authentication method found.")
	}
	return last
}

// pyBytesRepr = repr(bytes) cho chữ ASCII của máy chủ (đủ cho thông báo lỗi).
func pyBytesRepr(s string) string {
	q := "'"
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		q = `"`
	}
	var b strings.Builder
	b.WriteString("b" + q)
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '\\':
			b.WriteString(`\\`)
		case string(ch) == q:
			b.WriteString(`\` + q)
		case ch == '\n':
			b.WriteString(`\n`)
		case ch == '\r':
			b.WriteString(`\r`)
		case ch == '\t':
			b.WriteString(`\t`)
		case ch < 0x20 || ch >= 0x7f:
			fmt.Fprintf(&b, `\x%02x`, ch)
		default:
			b.WriteByte(ch)
		}
	}
	b.WriteString(q)
	return b.String()
}

// authOnce = smtplib.SMTP.auth(mechanism, authobject, initial_response_ok=True).
func authOnce(c *smtp.Client, mech, user, pass string) (int, string, error) {
	enc := base64.StdEncoding
	step := 0
	answer := func(challenge []byte) string {
		switch mech {
		case "PLAIN":
			return "\x00" + user + "\x00" + pass
		case "LOGIN":
			if challenge == nil || step < 2 {
				return user
			}
			return pass
		}
		m := hmac.New(md5.New, []byte(pass))
		m.Write(challenge)
		return user + " " + hex.EncodeToString(m.Sum(nil))
	}
	line := "AUTH " + mech
	if mech != "CRAM-MD5" { // CRAM-MD5 không có câu trả lời đầu tiên (auth_cram_md5(None) = None)
		line += " " + enc.EncodeToString([]byte(answer(nil)))
		step = 1
	}
	code, msg, err := smtpCmd(c, line)
	for err == nil && code == 334 {
		step++
		ch, derr := enc.DecodeString(strings.TrimSpace(msg))
		if derr != nil {
			ch = []byte{}
		}
		code, msg, err = smtpCmd(c, enc.EncodeToString([]byte(answer(ch))))
		if step > 5 {
			return 0, "", errors.New("Server AUTH mechanism infinite loop. Last response: " + fmt.Sprintf("(%d, %s)", code, pyBytesRepr(msg)))
		}
	}
	return code, msg, err
}

func smtpCmd(c *smtp.Client, line string) (int, string, error) {
	id, err := c.Text.Cmd("%s", line)
	if err != nil {
		return 0, "", err
	}
	c.Text.StartResponse(id)
	defer c.Text.EndResponse(id)
	code, msg, err := c.Text.ReadResponse(0)
	var te *textproto.Error
	if errors.As(err, &te) {
		return te.Code, te.Msg, nil
	}
	return code, msg, err
}
