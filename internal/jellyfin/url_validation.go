package jellyfin

import (
	"encoding/hex"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

var (
	prefixIPv4Zero      = netip.MustParsePrefix("0.0.0.0/8")
	prefixIPv4CGNAT     = netip.MustParsePrefix("100.64.0.0/10")
	prefixIPv4IETF      = netip.MustParsePrefix("192.0.0.0/24")
	prefixIPv4Benchmark = netip.MustParsePrefix("198.18.0.0/15")
	prefixIPv4Reserved  = netip.MustParsePrefix("240.0.0.0/4")

	prefixIPv6Discard    = netip.MustParsePrefix("100::/64")
	prefixIPv6SiteLocal  = netip.MustParsePrefix("fec0::/10")
	prefixIPv6NAT64      = netip.MustParsePrefix("64:ff9b::/96")
	prefixIPv6NAT64Local = netip.MustParsePrefix("64:ff9b:1::/48")
	prefixIPv66to4       = netip.MustParsePrefix("2002::/16")
)

// ValidateExternalHTTPURL validates that raw is a well-formed http:// or https://
// URL targeting an external public host rather than localhost, internal/LAN
// domains, cloud metadata endpoints, wildcard DNS rebinding domains, or
// private/loopback/link-local/reserved IP literals. It performs purely
// deterministic lexical and address checks with zero live DNS lookups.
func ValidateExternalHTTPURL(raw, fieldName string) (string, error) {
	if fieldName == "" {
		fieldName = "url"
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%s is required", fieldName)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%s must be a valid http:// or https:// URL without control characters", fieldName)
		}
	}
	if hasAuthorityBackslash(trimmed) {
		return "", fmt.Errorf("%s must be a valid http:// or https:// URL", fieldName)
	}

	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Opaque != "" {
		return "", fmt.Errorf("%s must be a valid http:// or https:// URL", fieldName)
	}
	if u.User != nil {
		return "", fmt.Errorf("%s must not include embedded credentials", fieldName)
	}
	if strings.Contains(u.Host, "%") {
		return "", fmt.Errorf("%s must not include an IPv6 zone identifier", fieldName)
	}
	if port := u.Port(); port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return "", fmt.Errorf("%s has invalid port %q", fieldName, port)
		}
	}

	host := strings.ToLower(strings.TrimRight(u.Hostname(), "."))
	if host == "" {
		return "", fmt.Errorf("%s must be a valid http:// or https:// URL with a hostname", fieldName)
	}

	if addr, ok := parseHostIP(host); ok {
		if isBlockedExternalIP(addr) {
			return "", fmt.Errorf("%s cannot target loopback, link-local, private, or reserved IP addresses", fieldName)
		}
		return trimmed, nil
	}

	if reason := blockedExternalHostnameReason(host); reason != "" {
		return "", fmt.Errorf("%s cannot target %s", fieldName, reason)
	}

	return trimmed, nil
}

func hasAuthorityBackslash(s string) bool {
	idx := strings.Index(s, "://")
	if idx < 0 {
		return strings.ContainsRune(s, '\\')
	}
	rest := s[idx+3:]
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '/', '?', '#':
			return false
		case '\\':
			return true
		}
	}
	return false
}

func parseHostIP(host string) (netip.Addr, bool) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr, true
	}
	return parseLooseIPv4(host)
}

// parseLooseIPv4 catches non-canonical numeric IPv4 forms accepted by OS
// resolvers (such as single-integer 2130706433, 2-part 127.1, octal 0177.0.0.1,
// or hex 0x7f.0.0.1) so they cannot bypass netip.ParseAddr.
func parseLooseIPv4(host string) (netip.Addr, bool) {
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, p := range parts {
		if p == "" {
			return netip.Addr{}, false
		}
		var (
			v   uint64
			err error
		)
		switch {
		case strings.HasPrefix(p, "0x"):
			v, err = strconv.ParseUint(p[2:], 16, 32)
		case len(p) > 1 && p[0] == '0':
			v, err = strconv.ParseUint(p[1:], 8, 32)
		default:
			v, err = strconv.ParseUint(p, 10, 32)
		}
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = v
	}

	var ip uint32
	switch len(vals) {
	case 1:
		ip = uint32(vals[0])
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}), true
}

func isBlockedExternalIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.Is6() {
		b := addr.As16()
		// IPv4-compatible IPv6 ::w.x.y.z (deprecated, excluding :: and ::1 handled below).
		if b[0] == 0 && b[1] == 0 && b[2] == 0 && b[3] == 0 &&
			b[4] == 0 && b[5] == 0 && b[6] == 0 && b[7] == 0 &&
			b[8] == 0 && b[9] == 0 && b[10] == 0 && b[11] == 0 &&
			(b[12] != 0 || b[13] != 0 || b[14] != 0 || b[15] > 1) {
			return isBlockedExternalIP(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
		}
		if prefixIPv6NAT64.Contains(addr) || prefixIPv6NAT64Local.Contains(addr) {
			return isBlockedExternalIP(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
		}
		if prefixIPv66to4.Contains(addr) {
			return isBlockedExternalIP(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}))
		}
	}

	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}

	if addr.Is4() {
		return prefixIPv4Zero.Contains(addr) ||
			prefixIPv4CGNAT.Contains(addr) ||
			prefixIPv4IETF.Contains(addr) ||
			prefixIPv4Benchmark.Contains(addr) ||
			prefixIPv4Reserved.Contains(addr)
	}
	return prefixIPv6Discard.Contains(addr) || prefixIPv6SiteLocal.Contains(addr)
}

func blockedExternalHostnameReason(host string) string {
	switch host {
	case "localhost", "metadata", "instance-data", "metadata.google.internal":
		return "localhost, internal, or metadata hosts"
	}
	if !strings.Contains(host, ".") {
		return "single-label internal hostnames"
	}
	for _, suffix := range []string{
		".localhost",
		".local",
		".internal",
		".home.arpa",
		".lan",
		".localdomain",
	} {
		if strings.HasSuffix(host, suffix) {
			return "localhost, internal, or LAN domains"
		}
	}
	for _, rebind := range []string{"localtest.me", "lvh.me", "vcap.me", "lacolhost.com"} {
		if host == rebind || strings.HasSuffix(host, "."+rebind) {
			return "loopback wildcard DNS domains"
		}
	}
	for _, wildcardSvc := range []string{"nip.io", "sslip.io", "xip.io"} {
		if host == wildcardSvc {
			return "wildcard DNS rebinding domains"
		}
		if prefix, ok := strings.CutSuffix(host, "."+wildcardSvc); ok {
			addr, parsed := extractWildcardDNSIP(prefix)
			if !parsed || isBlockedExternalIP(addr) {
				return "wildcard DNS domains resolving to internal or reserved IPs"
			}
		}
	}
	return ""
}

// extractWildcardDNSIP extracts the embedded IPv4 or IPv6 address from a
// nip.io / sslip.io / xip.io subdomain prefix (dotted 1.2.3.4 or app.1.2.3.4,
// dashed 1-2-3-4 or app-1-2-3-4 / app.1-2-3-4, 8-hex 7f000001, or dashed IPv6).
func extractWildcardDNSIP(prefix string) (netip.Addr, bool) {
	if prefix == "" {
		return netip.Addr{}, false
	}
	labels := strings.Split(prefix, ".")
	if len(labels) >= 4 {
		tail4 := strings.Join(labels[len(labels)-4:], ".")
		if addr, err := netip.ParseAddr(tail4); err == nil && addr.Is4() {
			return addr, true
		}
		if addr, ok := parseLooseIPv4(tail4); ok {
			return addr, true
		}
	}
	last := labels[len(labels)-1]
	if len(last) == 8 {
		if b, err := hex.DecodeString(last); err == nil && len(b) == 4 {
			return netip.AddrFrom4([4]byte{b[0], b[1], b[2], b[3]}), true
		}
	}
	for _, candidate := range []string{last, prefix} {
		dashParts := strings.Split(candidate, "-")
		if len(dashParts) >= 4 {
			tailDash4 := strings.Join(dashParts[len(dashParts)-4:], ".")
			if addr, err := netip.ParseAddr(tailDash4); err == nil && addr.Is4() {
				return addr, true
			}
		}
		if strings.Contains(candidate, "-") {
			v6Candidate := strings.ReplaceAll(candidate, "-", ":")
			if addr, err := netip.ParseAddr(v6Candidate); err == nil && addr.Is6() {
				return addr, true
			}
		}
	}
	return netip.Addr{}, false
}
