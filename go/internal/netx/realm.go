package netx

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// CheckRealm từ chối realm (và mọi redirect của nó) không phải http(s), hoặc trỏ vào
// địa chỉ nội bộ / metadata, trừ khi host đúng là registry mà người dùng đang gọi.
// Registry trong LAN vẫn xin token được; registry độc không chỉ realm vào 169.254.169.254.
func CheckRealm(raw, trustedHost string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return fmt.Errorf("refusing realm url")
	}
	host := u.Hostname()
	if host == "" || strings.ContainsRune(host, ' ') {
		return fmt.Errorf("refusing realm url")
	}
	trust := trustedHost
	if h, _, err := net.SplitHostPort(trustedHost); err == nil {
		trust = h
	}
	if strings.EqualFold(host, trust) {
		return nil
	}
	if blockedName(host) {
		return fmt.Errorf("refusing realm host %s", host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if blockedIP(ip) {
			return fmt.Errorf("refusing realm address %s", ip)
		}
		return nil
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return fmt.Errorf("refusing realm host %s", host)
	}
	for _, ip := range ips {
		if blockedIP(ip) {
			return fmt.Errorf("refusing realm address %s", ip)
		}
	}
	return nil
}

func blockedName(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	switch h {
	case "localhost", "metadata", "metadata.google.internal", "metadata.google.com":
		return true
	}
	return strings.HasSuffix(h, ".localhost")
}

func blockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast()
}

// realmTrip kiểm tra lại từng request, kể cả hop redirect, trước khi gửi.
type realmTrip struct {
	base  http.RoundTripper
	trust string
}

func (g realmTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := CheckRealm(req.URL.String(), g.trust); err != nil {
		return nil, err
	}
	base := g.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}
