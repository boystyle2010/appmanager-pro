package netx

import (
	"encoding/json"
	"net/http"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"
)

// Bảng http_cache: cùng cột / khoá với bản Python.
type cacheRow struct {
	status  int
	headers map[string]string
	body    []byte
	etag    string
	expires float64
}

func (r *cacheRow) response(u string) *Response {
	h := http.Header{}
	for k, v := range r.headers {
		h.Set(k, v)
	}
	h.Set("X-Amp-Cache", "hit")
	return &Response{Status: r.status, Header: h, Body: r.body, URL: u, Cached: true}
}

func (n *Net) ensureTable() error {
	_, err := n.DB.Exec(`CREATE TABLE IF NOT EXISTS http_cache (
            key TEXT PRIMARY KEY, url TEXT, status INTEGER, headers TEXT, body BLOB, etag TEXT,
            expires REAL, stored REAL)`)
	return err
}

func (n *Net) ready() bool {
	n.mu.Lock()
	ok := n.tableReady
	n.mu.Unlock()
	if ok {
		return true
	}
	if n.ensureTable() != nil {
		return false
	}
	n.mu.Lock()
	n.tableReady = true
	n.mu.Unlock()
	return true
}

func (n *Net) cacheGet(key string) *cacheRow {
	if !n.ready() {
		return nil
	}
	row, err := n.DB.QueryRow1("SELECT * FROM http_cache WHERE key = ?", key)
	if err != nil || row == nil {
		return nil
	}
	r := &cacheRow{etag: row.Str("etag")}
	switch v := row["status"].(type) {
	case int64:
		r.status = int(v)
	case float64:
		r.status = int(v)
	}
	switch v := row["expires"].(type) {
	case float64:
		r.expires = v
	case int64:
		r.expires = float64(v)
	}
	switch v := row["body"].(type) {
	case string:
		r.body = []byte(v)
	case []byte:
		r.body = v
	}
	r.headers = map[string]string{}
	_ = json.Unmarshal([]byte(row.Str("headers")), &r.headers)
	return r
}

var keptHeaders = []string{"content-type", "etag", "docker-content-digest", "link"}

func (n *Net) cachePut(key, u string, resp *Response, ttl int) {
	if len(resp.Body) > maxBody || !n.ready() {
		return
	}
	var parts []string
	for _, k := range keptHeaders {
		if v := resp.Header.Get(k); v != "" {
			b, _ := json.Marshal(k)
			c, _ := json.Marshal(v)
			parts = append(parts, string(b)+": "+string(c))
		}
	}
	headers := "{" + strings.Join(parts, ", ") + "}"
	now := n.now()
	_, _ = n.DB.Exec("INSERT OR REPLACE INTO http_cache (key, url, status, headers, body, etag, expires, stored) VALUES (?,?,?,?,?,?,?,?)",
		key, pyCut(u, 500), resp.Status, headers, resp.Body, resp.Header.Get("Etag"), now+float64(ttl), now)
	if int64(now)%50 == 0 { // thỉnh thoảng dọn bản đã hết hạn lâu
		_, _ = n.DB.Exec("DELETE FROM http_cache WHERE expires < ?", now-7*86400)
	}
}

func (n *Net) cacheTouch(key string, ttl int) {
	_, _ = n.DB.Exec("UPDATE http_cache SET expires = ? WHERE key = ?", n.now()+float64(ttl), key)
}

// ClearCache = clear_cache(): số mục đã xoá.
func (n *Net) ClearCache() int {
	if n.ensureTable() != nil {
		return 0
	}
	res, err := n.DB.Exec("DELETE FROM http_cache")
	if err != nil {
		return 0
	}
	c, _ := res.RowsAffected()
	return int(c)
}

// ---- tiện ích nhỏ giống Python

type headerGetter interface{ Get(string) string }

// pyCut = s[:n] của Python (đếm ký tự, không đếm byte).
func pyCut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

// PyCut xuất ra cho gói khác.
func PyCut(s string, n int) string { return pyCut(s, n) }

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func parseHTTPDate(s string) (time.Time, error) { return mail.ParseDate(strings.TrimSpace(s)) }

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}
