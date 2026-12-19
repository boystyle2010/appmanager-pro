package servers

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

func headers(sv Server) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+sv.Token)
	h.Set("Accept", "application/json")
	h.Set("User-Agent", "AppManager-Pro (multi-server)")
	return h
}

func (s *Service) client(sv Server, timeout time.Duration) *netx.Client {
	return s.Net.Client(netx.Options{Timeout: timeout, Connect: 6 * time.Second, Insecure: !sv.Verify})
}

// pyText = resp.text của httpx (UTF-8, byte hỏng -> U+FFFD từng byte).
func pyText(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			sb.WriteRune(utf8.RuneError)
		} else {
			sb.Write(b[:n])
		}
		b = b[n:]
	}
	return sb.String()
}

// detail = _detail(resp).
func detail(body []byte) string {
	v, err := jsonx.Loads(body)
	if err != nil {
		return pyx.Cut(pyText(body), 200)
	}
	o, ok := v.(jsonx.Ordered)
	if !ok {
		return ""
	}
	d, _ := o.Get("detail")
	if !pyx.Truthy(d) {
		d, _ = o.Get("error")
	}
	if !pyx.Truthy(d) {
		return ""
	}
	return pyx.Cut(pyx.Str(d), 300)
}

// ErrorFor = error_for(s, resp): mã lỗi HTTP của máy phụ -> lời giải thích dễ hiểu.
func ErrorFor(sv Server, status int, hdr http.Header, body []byte) *Error {
	switch {
	case status >= 300 && status < 400:
		loc := hdr.Get("Location")
		if _, ok := hdr["Location"]; !ok {
			loc = "?"
		}
		return &Error{fmt.Sprintf("%s redirects to %s; enter that address instead", sv.URL, loc), 502}
	case status == 401:
		// không dùng 401: trình duyệt sẽ tưởng phiên đăng nhập của máy này hết hạn
		return &Error{"The API Token was refused (wrong, deleted or expired). Create a new one on that server.", 424}
	case status == 403:
		d := detail(body)
		if d == "" {
			d = "permission"
		}
		return &Error{fmt.Sprintf("Not allowed by the API Token on %s: %s", sv.Name, d), 403}
	case status == 404:
		return &Error{fmt.Sprintf("%s does not know this request (AppManager too old? Update it to the same version): %s", sv.Name, detail(body)), 404}
	}
	code := 502
	if status == 400 || status == 409 || status == 429 {
		code = status
	}
	d := detail(body)
	if d == "" {
		d = "HTTP " + strconv.Itoa(status)
	}
	return &Error{fmt.Sprintf("%s: %s", sv.Name, d), code}
}

func isCertErr(err error) bool {
	var ua x509.UnknownAuthorityError
	var ci x509.CertificateInvalidError
	var he x509.HostnameError
	var cv *tls.CertificateVerificationError
	var rh tls.RecordHeaderError
	var ae tls.AlertError
	return errors.As(err, &ua) || errors.As(err, &ci) || errors.As(err, &he) || errors.As(err, &cv) ||
		errors.As(err, &rh) || errors.As(err, &ae) || strings.Contains(strings.ToLower(err.Error()), "tls:") ||
		strings.Contains(err.Error(), "server gave HTTP response to HTTPS client") // httpx: [SSL: WRONG_VERSION_NUMBER]
}

// connError = _conn_error(s, exc).
func connError(sv Server, err error) *Error {
	var rl *netx.RateLimited
	if errors.As(err, &rl) {
		when := time.Unix(int64(rl.Until), 0).In(time.Local).Format("15:04")
		return &Error{fmt.Sprintf("%s refused for now (too many failed attempts from this server); try again after %s", sv.Name, when), 429}
	}
	var re *Error
	if errors.As(err, &re) {
		return re
	}
	if isCertErr(err) {
		return &Error{fmt.Sprintf("HTTPS certificate of %s is not trusted (self-signed?). Use a trusted certificate or turn off certificate checking for this server.", sv.URL), 502}
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return &Error{fmt.Sprintf("%s did not answer in time", sv.URL), 504}
	}
	var oe *net.OpError
	var de *net.DNSError
	if (errors.As(err, &oe) && oe.Op == "dial") || errors.As(err, &de) {
		return &Error{fmt.Sprintf("Cannot connect to %s: check the address, port, firewall / VPN and that AppManager is running there.", sv.URL), 504}
	}
	msg := err.Error()
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		msg = "Server disconnected without sending a response." // câu của httpx
	}
	return &Error{fmt.Sprintf("Connection to %s failed: %s", sv.URL, pyx.Cut(msg, 200)), 502}
}

// Call = call(s, method, path, body, timeout): gọi API của máy phụ; trả JSON đã đọc (giữ thứ tự khoá).
func (s *Service) Call(ctx context.Context, sv Server, method, path string, body any, timeout time.Duration) (any, *Error) {
	c := s.client(sv, timeout)
	defer c.Close()
	req := &netx.Request{Method: method, URL: sv.URL + path, Header: headers(sv)}
	if method != "GET" && body != nil {
		// httpx: json.dumps(ensure_ascii=False, separators=(",", ":"))
		txt, _ := jsonx.Dumps(body, jsonx.Options{ItemSep: ",", KeySep: ":"})
		req.Body = []byte(txt)
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(ctx, req)
	if err != nil {
		return nil, connError(sv, err)
	}
	if resp.Status >= 300 {
		return nil, ErrorFor(sv, resp.Status, resp.Header, resp.Body)
	}
	v, jerr := jsonx.Loads(resp.Body)
	if jerr != nil {
		return nil, &Error{fmt.Sprintf("%s did not answer like AppManager (is it the right address and port?)", sv.URL), 502}
	}
	return v, nil
}

// OpenStream = open_stream(s, path): GET dạng luồng (tải log). Người gọi đóng resp.Body.
func (s *Service) OpenStream(ctx context.Context, sv Server, path string) (*http.Response, *Error) {
	c := s.client(sv, 120*time.Second)
	resp, err := c.Stream(ctx, &netx.Request{Method: "GET", URL: sv.URL + path, Header: headers(sv)})
	if err != nil {
		return nil, connError(sv, err)
	}
	return resp, nil
}

var versionRe = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)`)

func versionTuple(v string) [3]int {
	m := versionRe.FindStringSubmatch(v)
	var out [3]int
	if m == nil {
		return out
	}
	for i := range out {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			n = 1 << 30
		}
		out[i] = n
	}
	return out
}

func less(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func or(o jsonx.Ordered, k string, def any) any {
	if v, ok := o.Get(k); ok && pyx.Truthy(v) {
		return v
	}
	return def
}

// Probe = probe(s): kết nối + Token + phiên bản + số app; lưu vào trạng thái khi máy đã có id.
func (s *Service) Probe(ctx context.Context, sv Server, store bool) jsonx.Ordered {
	t0 := s.now()
	st := jsonx.Ordered{{Key: "ok", Val: false}, {Key: "checked", Val: int64(t0)}}
	err := func() *Error {
		if _, e := s.Call(ctx, sv, "GET", "/api/jobs", nil, 10*time.Second); e != nil { // cần Token hợp lệ
			return e
		}
		hv, e := s.Call(ctx, sv, "GET", "/api/health", nil, 15*time.Second)
		if e != nil {
			return e
		}
		h, ok := hv.(jsonx.Ordered)
		if !ok { // FIX-17: bản Python lỗi 500
			return &Error{fmt.Sprintf("%s did not answer like AppManager (is it the right address and port?)", sv.URL), 502}
		}
		ver := ""
		if v, _ := h.Get("version"); pyx.Truthy(v) {
			ver = pyx.Str(v)
		}
		lc, ok := h.Get("last_checked")
		if !ok {
			lc = ""
		}
		scope, ok := h.Get("token_scope")
		if !ok {
			scope = ""
		}
		st = append(st, jsonx.KV{Key: "version", Val: ver}, jsonx.KV{Key: "apps", Val: or(h, "apps", jsonx.Ordered{})},
			jsonx.KV{Key: "updates", Val: or(h, "updates", []any{})}, jsonx.KV{Key: "last_checked", Val: lc},
			jsonx.KV{Key: "scope", Val: scope}, jsonx.KV{Key: "latency_ms", Val: int64((s.now() - t0) * 1000)})
		if less(versionTuple(ver), minVersion) {
			v := ver
			if v == "" {
				v = "?"
			}
			st = append(st, jsonx.KV{Key: "error", Val: fmt.Sprintf("AppManager %s on that server is too old; update it to 0.17.0 or newer", v)})
		} else {
			st = st.Set("ok", true)
		}
		return nil
	}()
	if err != nil {
		st = append(st, jsonx.KV{Key: "error", Val: err.Msg})
	}
	if store {
		s.smu.Lock()
		s.status[sv.ID] = st
		s.smu.Unlock()
	}
	return st
}

func (s *Service) probeMany(ctx context.Context, items []Server) []jsonx.Ordered {
	res := make([]jsonx.Ordered, len(items))
	var wg sync.WaitGroup
	for i, sv := range items {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i] = s.Probe(ctx, sv, true)
		}()
	}
	wg.Wait()
	return res
}

// ProbeAll = probe_all().
func (s *Service) ProbeAll(ctx context.Context) []any {
	items := s.load()
	s.probeMany(ctx, items)
	out := []any{}
	for _, sv := range items {
		out = append(out, s.Public(sv))
	}
	return out
}

// TrimApp = trim_app(a, base): bớt trường; biểu tượng đường dẫn tương đối nằm trên máy phụ.
func TrimApp(a jsonx.Ordered, base string) jsonx.Ordered {
	out := make(jsonx.Ordered, 0, len(AppFields))
	for _, k := range AppFields {
		v, _ := a.Get(k)
		if k == "icon" {
			if ic, ok := v.(string); ok && strings.HasPrefix(ic, "/") {
				v = base + ic
			}
		}
		out = append(out, jsonx.KV{Key: k, Val: v})
	}
	return out
}
