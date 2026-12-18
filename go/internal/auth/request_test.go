package auth

import (
	"net/http/httptest"
	"testing"
)

// Bảng lấy theo hành vi của get_client_ip() bản Python (mặc định chỉ tin localhost).
func TestClientIP(t *testing.T) {
	cases := []struct {
		trusted, peer, xff, cf string
		trustCF                bool
		want                   string
	}{
		{"", "10.0.0.5", "1.2.3.4", "", false, "10.0.0.5"},             // không tin XFF từ máy lạ
		{"", "127.0.0.1", "1.2.3.4", "", false, "1.2.3.4"},             // tin localhost
		{"", "127.0.0.1", "1.2.3.4, 127.0.0.2", "", false, "1.2.3.4"},  // bỏ hop tin cậy từ phải sang
		{"", "127.0.0.1", "evil, 5.6.7.8", "", false, "5.6.7.8"},       // dừng ở hop không tin cậy đầu tiên
		{"", "127.0.0.1", "5.6.7.8, garbage", "", false, "127.0.0.1"},  // hop hỏng → dùng peer
		{"", "127.0.0.1", "", "9.9.9.9", false, "127.0.0.1"},           // CF chỉ khi bật
		{"", "127.0.0.1", "1.1.1.1", "9.9.9.9", true, "9.9.9.9"},       // bật CF
		{"172.17.0.1", "172.17.0.1", "8.8.8.8", "", false, "8.8.8.8"},  // proxy khai báo
		{"172.17.0.1", "127.0.0.1", "8.8.8.8", "", false, "127.0.0.1"}, // khai báo thay thế mặc định
		{"10.0.0.0/8, bad, ", "10.1.2.3", "2001:db8::1", "", false, "2001:db8::1"},
		{"10.0.0.1/8", "10.9.9.9", "4.4.4.4", "", false, "4.4.4.4"}, // strict=False
	}
	for i, c := range cases {
		p := NewProxies(c.trusted, c.trustCF, nil)
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer + ":5555"
		if c.peer == "2001:db8::1" {
			r.RemoteAddr = "[" + c.peer + "]:5555"
		}
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if c.cf != "" {
			r.Header.Set("CF-Connecting-IP", c.cf)
		}
		if got := p.ClientIP(r); got != c.want {
			t.Errorf("case %d: got %s want %s", i, got, c.want)
		}
	}
}

func TestOriginAllowed(t *testing.T) {
	p := NewProxies("", false, []string{"https://am.example.com", "192.168.1.10:8098"})
	cases := []struct {
		host, origin, referer, xfh string
		want                       bool
	}{
		{"h:8000", "", "", "", true},
		{"h:8000", "null", "", "", false},
		{"h:8000", "http://h:8000", "", "", true},
		{"h:8000", "http://H:8000", "", "", true},
		{"h:8000", "http://h:8001", "", "", false},
		{"h:8000", "", "http://h:8000/x?y", "", true},
		{"h:8000", "", "http://evil/x", "", false},
		{"h:8000", "https://am.example.com", "", "", true},
		{"h:8000", "http://192.168.1.10:8098", "", "", true},
		{"h:8000", "http://proxy.lan", "", "proxy.lan, other", true},
		{"h:8000", "not a url", "", "", false},
	}
	for i, c := range cases {
		r := httptest.NewRequest("POST", "/api/x", nil)
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.referer != "" {
			r.Header.Set("Referer", c.referer)
		}
		if c.xfh != "" {
			r.Header.Set("X-Forwarded-Host", c.xfh)
		}
		if got := p.OriginAllowed(r); got != c.want {
			t.Errorf("case %d (%v): got %v", i, c, got)
		}
	}
}
