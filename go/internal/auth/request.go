// Package auth = app/core/auth.py: IP thật của người dùng (TRUSTED_PROXIES), kiểm tra Origin (chống CSRF),
// mật khẩu Argon2, cookie phiên, 2FA (các phần sau thêm ở bước 1.3–1.4).
package auth

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// defaultTrusted: mặc định CHỈ tin localhost. Dùng reverse proxy / Cloudflare Tunnel thì khai báo IP proxy trong
// TRUSTED_PROXIES (vd "172.17.0.1"). Không nên tin cả dải 172.16.0.0/12 (container khác có thể giả IP).
const defaultTrusted = "127.0.0.0/8,::1/128"

// Proxies giữ danh sách proxy tin cậy và cách đọc IP thật.
type Proxies struct {
	nets      []netip.Prefix
	trustCFIP bool
	allowed   []string // ALLOWED_ORIGINS (đã chuẩn hoá về host[:port])
}

// NewProxies phân tích TRUSTED_PROXIES (bỏ qua mục sai như bản Python), TRUST_CF_CONNECTING_IP, ALLOWED_ORIGINS.
func NewProxies(trusted string, trustCF bool, allowedOrigins []string) *Proxies {
	if strings.TrimSpace(trusted) == "" {
		trusted = defaultTrusted
	}
	p := &Proxies{trustCFIP: trustCF}
	for _, part := range strings.Split(trusted, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if pf, err := netip.ParsePrefix(part); err == nil {
			p.nets = append(p.nets, pf.Masked()) // strict=False: bỏ bit host
			continue
		}
		if a, err := netip.ParseAddr(part); err == nil {
			p.nets = append(p.nets, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	for _, h := range allowedOrigins {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		if strings.Contains(h, "://") {
			if u, err := url.Parse(h); err == nil && u.Host != "" {
				h = u.Host
			}
		}
		p.allowed = append(p.allowed, h)
	}
	return p
}

func (p *Proxies) isTrusted(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, n := range p.nets {
		if n.Contains(a) {
			return true
		}
	}
	return false
}

// validIP = _valid_ip(): IP chuẩn hoá ("" nếu không hợp lệ).
func validIP(v string) string {
	a, err := netip.ParseAddr(v)
	if err != nil || a.Zone() != "" {
		return ""
	}
	return a.String()
}

// PeerIP = request.client.host.
func PeerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ClientIP = get_client_ip(): header proxy chỉ được tin khi kết nối đến từ proxy tin cậy (chống giả IP).
func (p *Proxies) ClientIP(r *http.Request) string {
	peer := PeerIP(r)
	if !p.isTrusted(peer) {
		return peer
	}
	// CF-Connecting-IP chỉ được tin khi bật rõ ràng
	if p.trustCFIP {
		if ip := validIP(strings.TrimSpace(r.Header.Get("Cf-Connecting-Ip"))); ip != "" {
			return ip
		}
	}
	var hops []string
	for _, h := range strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",") {
		if h = strings.TrimSpace(h); h != "" {
			hops = append(hops, h)
		}
	}
	// Đi từ phải sang trái, bỏ qua proxy tin cậy → IP hợp lệ đầu tiên không tin cậy là client thật
	for i := len(hops) - 1; i >= 0; i-- {
		ip := validIP(hops[i])
		if ip == "" {
			break
		}
		if !p.isTrusted(ip) {
			return ip
		}
	}
	return peer
}

// IsHTTPS = is_https_request(): header X-Forwarded-Proto (từ bất kỳ đâu — chỉ dùng để bật cờ Secure của cookie,
// tin header không làm yếu bảo mật; proxy TLS chưa khai báo trong TRUSTED_PROXIES vẫn được cookie Secure), không có thì
// theo kết nối thật.
func IsHTTPS(r *http.Request) bool {
	proto := r.Header.Get("X-Forwarded-Proto")
	if _, ok := r.Header["X-Forwarded-Proto"]; !ok {
		proto = "http"
		if r.TLS != nil {
			proto = "https"
		}
	}
	return strings.ToLower(proto) == "https"
}

func (p *Proxies) allowedHosts(h http.Header, host string) map[string]bool {
	out := map[string]bool{
		strings.ToLower(host): true,
		strings.ToLower(strings.TrimSpace(strings.Split(h.Get("X-Forwarded-Host"), ",")[0])): true,
	}
	for _, a := range p.allowed {
		out[a] = true
	}
	delete(out, "")
	return out
}

// OriginAllowed = origin_allowed(): request từ trình duyệt phải đến từ chính trang của app (chống CSRF / WebSocket chéo trang).
// Không có Origin / Referer = không phải trình duyệt → cho qua; "null" = trang lạ (sandbox) → chặn.
func (p *Proxies) OriginAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = r.Header.Get("Referer")
	}
	if origin == "" || origin == "null" {
		return origin == ""
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	netloc := strings.ToLower(u.Host)
	if u.User != nil { // urlparse().netloc giữ cả "user@"
		netloc = strings.ToLower(u.User.String() + "@" + u.Host)
	}
	return netloc != "" && p.allowedHosts(r.Header, r.Host)[netloc]
}
