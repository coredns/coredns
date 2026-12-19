package parse

import (
	"strings"

	"github.com/coredns/coredns/plugin/pkg/transport"
)

// Transport returns the transport defined in s and a string where the
// transport prefix is removed (if there was any). If no transport is defined
// we default to TransportDNS
func Transport(s string) (trans string, addr string) {
	switch {
	case hasPrefixFold(s, transport.TLS+"://"):
		s = s[len(transport.TLS+"://"):]
		return transport.TLS, s

	case hasPrefixFold(s, transport.DNS+"://"):
		s = s[len(transport.DNS+"://"):]
		return transport.DNS, s

	case hasPrefixFold(s, transport.QUIC+"://"):
		s = s[len(transport.QUIC+"://"):]
		return transport.QUIC, s

	case hasPrefixFold(s, transport.GRPC+"://"):
		s = s[len(transport.GRPC+"://"):]
		return transport.GRPC, s

	case hasPrefixFold(s, transport.HTTPS3+"://"):
		s = s[len(transport.HTTPS3+"://"):]
		return transport.HTTPS3, s

	case hasPrefixFold(s, transport.HTTPS+"://"):
		s = s[len(transport.HTTPS+"://"):]
		return transport.HTTPS, s

	case hasPrefixFold(s, transport.UNIX+"://"):
		s = s[len(transport.UNIX+"://"):]
		return transport.UNIX, s
	}
	return transport.DNS, s
}

// hasPrefixFold reports whether s begins with prefix, ignoring ASCII case.
// Only the scheme is matched case-insensitively; the caller keeps the rest of s as is.
func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}
