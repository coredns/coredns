package parse

import (
	"testing"

	"github.com/coredns/coredns/plugin/pkg/transport"
)

func TestTransportCaseInsensitiveScheme(t *testing.T) {
	for _, test := range []struct {
		input    string
		expected string
		addr     string
	}{
		{"TLS://Example.org:853/KeepCase", transport.TLS, "Example.org:853/KeepCase"},
		{"DnS://Example.org:53/KeepCase", transport.DNS, "Example.org:53/KeepCase"},
		{"QuIc://Example.org:853/KeepCase", transport.QUIC, "Example.org:853/KeepCase"},
		{"GrPc://Example.org:1443/KeepCase", transport.GRPC, "Example.org:1443/KeepCase"},
		{"HtTpS3://Example.org:443/KeepCase", transport.HTTPS3, "Example.org:443/KeepCase"},
		{"HtTpS://Example.org:443/KeepCase", transport.HTTPS, "Example.org:443/KeepCase"},
		{"UnIx://./tmp/KeepCase.sock", transport.UNIX, "./tmp/KeepCase.sock"},
	} {
		actual, addr := Transport(test.input)
		if actual != test.expected || addr != test.addr {
			t.Errorf("Transport(%q) = (%q, %q), want (%q, %q)", test.input, actual, addr, test.expected, test.addr)
		}
	}
}

func TestTransport(t *testing.T) {
	for i, test := range []struct {
		input    string
		expected string
	}{
		{"dns://.:53", transport.DNS},
		{"2003::1/64.:53", transport.DNS},
		{"grpc://example.org:1443 ", transport.GRPC},
		{"tls://example.org ", transport.TLS},
		{"https://example.org ", transport.HTTPS},
	} {
		actual, _ := Transport(test.input)
		if actual != test.expected {
			t.Errorf("Test %d: Expected %s but got %s", i, test.expected, actual)
		}
	}
}
