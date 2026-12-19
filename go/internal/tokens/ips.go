package tokens

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

var ipSplit = regexp.MustCompile(`[\s,;]+`)

// ParseIPs = parse_ips(): "192.168.1.0/24, 10.0.0.5" → mạng đã chuẩn hoá (như str(ipaddress.ip_network(x, strict=False))).
func ParseIPs(raw string) ([]string, error) {
	var out []string
	for _, it := range ipSplit.Split(raw, -1) {
		it = pyStrip(it)
		if it == "" {
			continue
		}
		p, err := ParseNetwork(it)
		if err != nil {
			return nil, fmt.Errorf("Invalid IP address or network: %s", it)
		}
		n := FormatPrefix(p)
		if a, _, _ := strings.Cut(it, "/"); strings.Contains(a, "%") { // vùng IPv6 (fe80::1%eth0) giữ như Python
			addr, net, _ := strings.Cut(n, "/")
			n = addr + "%" + a[strings.Index(a, "%")+1:] + "/" + net
		}
		dup := false
		for _, o := range out {
			if o == n {
				dup = true
			}
		}
		if !dup {
			out = append(out, n)
		}
	}
	if len(out) > 20 {
		return nil, errors.New("At most 20 IP addresses / networks")
	}
	return out, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ParseNetwork = ipaddress.ip_network(s, strict=False) → Prefix đã bỏ bit host. IPv4 nhận cả mặt nạ dạng
// 255.255.255.0 / 0.0.0.255 như Python.
func ParseNetwork(s string) (netip.Prefix, error) {
	addrPart, maskPart, hasMask := strings.Cut(s, "/")
	if strings.Contains(maskPart, "/") {
		return netip.Prefix{}, errors.New("bad network")
	}
	addr, err := netip.ParseAddr(addrPart)
	if err != nil || (addr.Zone() != "" && addr.Is4()) {
		return netip.Prefix{}, errors.New("bad address")
	}
	addr = addr.WithZone("") // vùng chỉ giữ trong chữ hiển thị (ParseIPs)
	bits := addr.BitLen()
	if hasMask {
		if isDigits(maskPart) {
			n, err := strconv.Atoi(maskPart)
			if err != nil || n > addr.BitLen() {
				return netip.Prefix{}, errors.New("bad prefix")
			}
			bits = n
		} else if addr.Is4() {
			n, ok := v4MaskBits(maskPart)
			if !ok {
				return netip.Prefix{}, errors.New("bad netmask")
			}
			bits = n
		} else {
			return netip.Prefix{}, errors.New("bad prefix")
		}
	}
	return netip.PrefixFrom(addr, bits).Masked(), nil
}

// v4MaskBits: "255.255.255.0" (netmask) hoặc "0.0.0.255" (hostmask) → số bit (như Python _prefix_from_ip_string).
func v4MaskBits(s string) (int, bool) {
	m, err := netip.ParseAddr(s)
	if err != nil || !m.Is4() {
		return 0, false
	}
	b := m.As4()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	if n, ok := contiguous(v); ok {
		return n, true
	}
	if n, ok := contiguous(^v); ok { // hostmask
		return n, true
	}
	return 0, false
}

// contiguous: v = 1…10…0 → số bit 1.
func contiguous(v uint32) (int, bool) {
	n := 0
	for n < 32 && v&(1<<(31-n)) != 0 {
		n++
	}
	if n < 32 && v<<n != 0 {
		return 0, false
	}
	return n, true
}

// FormatPrefix viết như str() của ipaddress (IPv6 dạng nén kiểu Python: IPv4-mapped viết thành hextet).
func FormatPrefix(p netip.Prefix) string {
	a := p.Addr()
	if a.Is4() {
		return p.String()
	}
	if a.Is4In6() { // Python: ::ffff:1.2.3.4
		v4 := netip.AddrFrom4(a.As4())
		return "::ffff:" + v4.String() + "/" + strconv.Itoa(p.Bits())
	}
	b := a.As16()
	h := make([]uint16, 8)
	for i := range h {
		h[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	bestStart, bestLen, curStart, curLen := -1, 0, -1, 0
	for i, x := range h {
		if x == 0 {
			if curStart < 0 {
				curStart, curLen = i, 0
			}
			curLen++
			if curLen > bestLen {
				bestStart, bestLen = curStart, curLen
			}
		} else {
			curStart, curLen = -1, 0
		}
	}
	parts := make([]string, 8)
	for i, x := range h {
		parts[i] = strconv.FormatUint(uint64(x), 16)
	}
	var s string
	if bestLen > 1 {
		left := strings.Join(parts[:bestStart], ":")
		right := strings.Join(parts[bestStart+bestLen:], ":")
		s = left + "::" + right
	} else {
		s = strings.Join(parts, ":")
	}
	return s + "/" + strconv.Itoa(p.Bits())
}
