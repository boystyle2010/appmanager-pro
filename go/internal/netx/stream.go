package netx

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Stream = GuardedClient.send(request, stream=True): cùng bảo vệ (tạm dừng nguồn, đếm, đọc header giới hạn) nhưng
// KHÔNG đọc thân — người gọi đọc và đóng resp.Body. Không dùng bộ đệm (chỉ dùng cho tải log từ máy phụ).
func (c *Client) Stream(ctx context.Context, r *Request) (*http.Response, error) {
	n := c.n
	if r.Header == nil {
		r.Header = http.Header{}
	}
	if r.Header.Get("Accept") == "" {
		r.Header.Set("Accept", "*/*")
	}
	pu, err := url.Parse(r.URL)
	if err != nil {
		return nil, err
	}
	source := SourceOf(strings.ToLower(pu.Hostname()))
	if until := n.BlockedUntil(source); until != 0 {
		noteLimited(ctx, source, until)
		return nil, &RateLimited{source, until}
	}
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, body)
	if err != nil {
		return nil, err
	}
	req.Header = r.Header.Clone()
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "AppManager-Pro")
	}
	hc := *c.hc
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	sem := n.sem(source)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	n.countRequest(source)
	resp, err := hc.Do(req)
	<-sem
	if err != nil {
		return nil, err
	}
	// _observe với luồng chưa đọc: resp.text lỗi -> gợi ý rỗng
	n.observe(ctx, source, &Response{Status: resp.StatusCode, Header: resp.Header, URL: r.URL})
	if resp.StatusCode == 429 || (resp.StatusCode == 403 && n.BlockedUntil(source) != 0) {
		resp.Body.Close()
		until := n.BlockedUntil(source)
		if until == 0 {
			until = n.now() + defaultBlock
		}
		return nil, &RateLimited{source, until}
	}
	return resp, nil
}
