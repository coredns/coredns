package dnsutil

import (
	"net"
	"net/netip"
	"strings"
)

// ExtractAddressFromReverse turns a standard PTR reverse record name
// into an IP address. This works for ipv4 or ipv6.
//
// 54.119.58.176.in-addr.arpa. becomes 176.58.119.54. If the conversion
// fails the empty string is returned.
func ExtractAddressFromReverse(reverseName string) string {
	f := reverse
	var search string
	switch {
	case hasSuffixFold(reverseName, IP4arpa):
		search = reverseName[:len(reverseName)-len(IP4arpa)]
	case hasSuffixFold(reverseName, IP6arpa):
		search = reverseName[:len(reverseName)-len(IP6arpa)]
		f = reverse6
	default:
		return ""
	}

	// Reverse the segments and then combine them.
	return f(strings.Split(search, "."))
}

// IsReverse returns 0 is name is not in a reverse zone. Anything > 0 indicates
// name is in a reverse zone. The returned integer will be 1 for in-addr.arpa. (IPv4)
// and 2 for ip6.arpa. (IPv6).
func IsReverse(name string) int {
	if hasSuffixFold(name, IP4arpa) {
		return 1
	}
	if hasSuffixFold(name, IP6arpa) {
		return 2
	}
	return 0
}

func hasSuffixFold(s, suffix string) bool {
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
}

func reverse(slice []string) string {
	// A reverse IPv4 name carries exactly 4 decimal octet labels. Reject other
	// label counts and IPv4-mapped IPv6 forms (e.g. ::ffff:127.0.0.1) that
	// net.ParseIP(...).To4() would accept.
	if len(slice) != 4 {
		return ""
	}
	addr, err := netip.ParseAddr(slice[3] + "." + slice[2] + "." + slice[1] + "." + slice[0])
	if err != nil || !addr.Is4() {
		return ""
	}
	return addr.String()
}

// reverse6 reverse the segments and combine them according to RFC3596:
// b.a.9.8.7.6.5.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2
// is reversed to 2001:db8::567:89ab
func reverse6(slice []string) string {
	// A reverse IPv6 name carries exactly 32 single-hex-digit labels. Anything
	// else must be rejected: the grouping below reads len(slice)/4 groups, so a
	// longer name silently loses its tail labels, and a shorter or multi-character
	// label shifts the nibbles into a group that net.ParseIP still accepts. Both
	// answer with the address of a different host.
	if len(slice) != 32 {
		return ""
	}
	for _, nibble := range slice {
		if len(nibble) != 1 || !isHexDigit(nibble[0]) {
			return ""
		}
	}
	for i := range len(slice) / 2 {
		j := len(slice) - i - 1
		slice[i], slice[j] = slice[j], slice[i]
	}
	slice6 := make([]string, 0, len(slice)/4)
	for i := range len(slice) / 4 {
		slice6 = append(slice6, strings.Join(slice[i*4:i*4+4], ""))
	}
	ip := net.ParseIP(strings.Join(slice6, ":")).To16()
	if ip == nil {
		return ""
	}
	return ip.String()
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

const (
	// IP4arpa is the reverse tree suffix for v4 IP addresses.
	IP4arpa = ".in-addr.arpa."
	// IP6arpa is the reverse tree suffix for v6 IP addresses.
	IP6arpa = ".ip6.arpa."
)
