package netx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Response là phản hồi đã đọc hết thân (mọi chỗ gọi của bản Python đều đọc hết).
type Response struct {
	Status int
	Header http.Header
	Body   []byte
	URL    string
	Cached bool
}

// JSON = resp.json(): số giữ dạng json.Number (để str() ra giống Python).
func (r *Response) JSON() (any, error) {
	dec := json.NewDecoder(bytes.NewReader(r.Body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("Extra data")
	}
	return v, nil
}

// Request là một yêu cầu ra ngoài.
type Request struct {
	Method string
	URL    string
	Header http.Header
	Body   []byte
	Follow *bool // nil = theo Client
	// TrustHost: nếu khác rỗng, URL này và mọi redirect phải qua CheckRealm(url, TrustHost).
	TrustHost string
}

// Client = net.client(): GuardedClient của httpx.
type Client struct {
	n       *Net
	hc      *http.Client
	Follow  bool
	Timeout time.Duration
}

// Options của Client (timeout mặc định 12 s / kết nối 6 s như httpx.Timeout(12.0, connect=6.0)).
type Options struct {
	Timeout        time.Duration
	FollowRedirect bool
	Insecure       bool
	Connect        time.Duration // 0 = theo Timeout (httpx.Timeout(t, connect=c))
}

// Client tạo client có bảo vệ.
func (n *Net) Client(o Options) *Client {
	if o.Timeout == 0 {
		o.Timeout = 12 * time.Second
	}
	connect := o.Timeout // httpx.Timeout(20) = mọi giai đoạn 20 s; mặc định (12, connect=6)
	if o.Timeout == 12*time.Second {
		connect = 6 * time.Second
	}
	if o.Connect > 0 {
		connect = o.Connect
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: connect, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   o.Timeout,
		ResponseHeaderTimeout: o.Timeout,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConnsPerHost:   8,
	}
	if o.Insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // người dùng tắt kiểm tra chứng chỉ (máy chủ phụ)
	}
	c := &Client{n: n, Follow: o.FollowRedirect, Timeout: o.Timeout}
	c.hc = &http.Client{Transport: tr}
	return c
}

// Close giải phóng kết nối.
func (c *Client) Close() { c.hc.CloseIdleConnections() }

// Get = client.get(url, headers=…).
func (c *Client) Get(ctx context.Context, u string, h http.Header) (*Response, error) {
	return c.Do(ctx, &Request{Method: "GET", URL: u, Header: h})
}

func (c *Client) raw(ctx context.Context, r *Request) (*Response, error) {
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout*5)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, body)
	if err != nil {
		return nil, err
	}
	for k, vs := range r.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "AppManager-Pro")
	}
	follow := c.Follow
	if r.Follow != nil {
		follow = *r.Follow
	}
	hc := *c.hc
	if r.TrustHost != "" {
		if err := CheckRealm(r.URL, r.TrustHost); err != nil {
			return nil, err
		}
		hc.Transport = realmTrip{base: c.hc.Transport, trust: r.TrustHost}
		hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("Exceeded maximum allowed redirects.")
			}
			return CheckRealm(req.URL.String(), r.TrustHost)
		}
	} else if follow {
		hc.CheckRedirect = func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 20 {
				return errors.New("Exceeded maximum allowed redirects.")
			}
			return nil
		}
	} else {
		hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	return &Response{Status: resp.StatusCode, Header: resp.Header, Body: data, URL: resp.Request.URL.String()}, nil
}

// Do = GuardedClient.send().
func (c *Client) Do(ctx context.Context, r *Request) (*Response, error) {
	n := c.n
	if r.Header == nil {
		r.Header = http.Header{}
	}
	if r.Header.Get("Accept") == "" { // httpx luôn gửi Accept: */* (và tính vào khoá bộ đệm)
		r.Header.Set("Accept", "*/*")
	}
	pu, err := url.Parse(r.URL)
	if err != nil {
		return nil, err
	}
	host := strings.ToLower(pu.Hostname())
	source := SourceOf(host)
	if until := n.BlockedUntil(source); until != 0 {
		noteLimited(ctx, source, until)
		return nil, &RateLimited{source, until}
	}

	// Thông tin đăng nhập: token registry (Basic) và API Docker Hub (JWT)
	if r.Header.Get("Authorization") == "" {
		if strings.Contains(pu.Path, "/token") && (strings.Contains(r.URL, "scope") || strings.Contains(r.URL, "service")) {
			if lg := n.LoginFor(host); lg != nil {
				r.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(lg.Username+":"+lg.Token)))
			}
		} else if host == "hub.docker.com" && !strings.HasPrefix(pu.Path, "/v2/users/login") {
			if jwt := c.hubJWTToken(ctx); jwt != "" {
				r.Header.Set("Authorization", "Bearer "+jwt)
			}
		}
	}

	ttl, useEtag := cachePolicy(r.Method, r.URL, host, pu.Path)
	key := ""
	var row *cacheRow
	if ttl > 0 {
		key = cacheKey(r)
		row = n.cacheGet(key)
	}
	if row != nil && row.expires > n.now() {
		n.countHit(source)
		return row.response(r.URL), nil
	}
	if row != nil && useEtag && row.etag != "" {
		r.Header.Set("If-None-Match", row.etag)
	}

	sem := n.sem(source)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	n.countRequest(source)
	resp, err := c.raw(ctx, r)
	<-sem
	if err != nil {
		return nil, err
	}
	n.observe(ctx, source, resp)
	if resp.Status == 429 || (resp.Status == 403 && n.BlockedUntil(source) != 0) {
		until := n.BlockedUntil(source)
		if until == 0 {
			until = n.now() + defaultBlock
		}
		return nil, &RateLimited{source, until}
	}
	if resp.Status == 304 && row != nil {
		n.cacheTouch(key, ttl)
		n.countHit(source)
		return row.response(r.URL), nil
	}
	if ttl > 0 && resp.Status == 200 {
		n.cachePut(key, r.URL, resp, ttl)
	}
	return resp, nil
}

// cachePolicy = _cache_policy(): (số giây lưu, dùng ETag). 0 = không lưu.
func cachePolicy(method, rawURL, host, path string) (int, bool) {
	if method != "GET" {
		return 0, false
	}
	switch {
	case strings.Contains(path, "/blobs/sha256:"):
		return 30 * 86400, false
	case strings.Contains(path, "/manifests/"):
		return 0, false
	case host == "api.github.com":
		if strings.Contains(path, "/releases/tags/") {
			return 7 * 86400, true
		}
		return 30 * 60, true
	case host == "raw.githubusercontent.com":
		return 3600, false
	case host == "hub.docker.com" && strings.Contains(path, "/tags"):
		return 3600, false
	case strings.HasSuffix(path, "/tags/list"):
		return 3600, false
	case strings.Contains(path, "/token") && (strings.Contains(rawURL, "scope=") || strings.Contains(rawURL, "service=")):
		return 240, false
	}
	return 0, false
}

// cacheKey = _cache_key().
func cacheKey(r *Request) string {
	auth := r.Header.Get("Authorization")
	ah := ""
	if auth != "" {
		s := sha256.Sum256([]byte(auth))
		ah = hex.EncodeToString(s[:])[:16]
	}
	raw := strings.Join([]string{r.Method, r.URL, r.Header.Get("Accept"), ah}, "|")
	s := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(s[:])
}

// WithParams = client.get(u, params=…) của httpx: THAY query sẵn có bằng params (giữ thứ tự, mã hoá kiểu quote_plus).
func WithParams(u string, params [][2]string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		u = u[:i]
	}
	if len(params) == 0 {
		return u
	}
	parts := make([]string, 0, len(params))
	for _, p := range params {
		parts = append(parts, url.QueryEscape(p[0])+"="+url.QueryEscape(p[1]))
	}
	return u + "?" + strings.Join(parts, "&")
}

func hostnameOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return strings.ToLower(p.Hostname())
}

func sortStrings(s []string, less func(a, b string) bool) {
	sort.SliceStable(s, func(i, j int) bool { return less(s[i], s[j]) })
}

// Net trả về Net của client.
func (c *Client) Net() *Net { return c.n }

// IsTransport: lỗi mạng (httpx.TransportError) — không phải RateLimited / lỗi dữ liệu.
func IsTransport(err error) bool {
	var rl *RateLimited
	if errors.As(err, &rl) {
		return false
	}
	var ue *url.Error
	var ne net.Error
	return errors.As(err, &ue) || errors.As(err, &ne)
}
