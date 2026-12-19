package parse

import (
	"testing"

	"github.com/coredns/coredns/plugin/pkg/transport"
)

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

func TestTransportSchemeCaseInsensitive(t *testing.T) {
	for i, test := range []struct {
		input        string
		expectedTran string
		expectedAddr string
	}{
		{"TLS://example.org:853", transport.TLS, "example.org:853"},
		{"HTTPS://1.1.1.1", transport.HTTPS, "1.1.1.1"},
		{"Https3://example.org", transport.HTTPS3, "example.org"},
		{"UNIX:///var/run/G.sock", transport.UNIX, "/var/run/G.sock"},
		{"Dns://127.0.0.1", transport.DNS, "127.0.0.1"},
		{"tls://Example.org:853", transport.TLS, "Example.org:853"},
	} {
		tran, addr := Transport(test.input)
		if tran != test.expectedTran || addr != test.expectedAddr {
			t.Errorf("Test %d: Expected (%s, %s) but got (%s, %s)", i, test.expectedTran, test.expectedAddr, tran, addr)
		}
	}
}
