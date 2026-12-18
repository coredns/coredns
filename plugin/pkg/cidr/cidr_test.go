package cidr

import (
	"net"
	"slices"
	"testing"
)

var tests = []struct {
	in       string
	expected []string
	zones    []string
}{
	{"10.0.0.0/15", []string{"10.0.0.0/16", "10.1.0.0/16"}, []string{"0.10.in-addr.arpa.", "1.10.in-addr.arpa."}},
	{"10.0.0.0/16", []string{"10.0.0.0/16"}, []string{"0.10.in-addr.arpa."}},
	{"192.168.1.1/23", []string{"192.168.0.0/24", "192.168.1.0/24"}, []string{"0.168.192.in-addr.arpa.", "1.168.192.in-addr.arpa."}},
	{"10.129.60.0/22", []string{"10.129.60.0/24", "10.129.61.0/24", "10.129.62.0/24", "10.129.63.0/24"}, []string{"60.129.10.in-addr.arpa.", "61.129.10.in-addr.arpa.", "62.129.10.in-addr.arpa.", "63.129.10.in-addr.arpa."}},
	{"2001:db8::/31", []string{"2001:db8::/32", "2001:db9::/32"}, []string{"8.b.d.0.1.0.0.2.ip6.arpa.", "9.b.d.0.1.0.0.2.ip6.arpa."}},
	{"192.168.8.0/21", []string{"192.168.8.0/24", "192.168.9.0/24", "192.168.10.0/24", "192.168.11.0/24", "192.168.12.0/24", "192.168.13.0/24", "192.168.14.0/24", "192.168.15.0/24"}, []string{"8.168.192.in-addr.arpa.", "9.168.192.in-addr.arpa.", "10.168.192.in-addr.arpa.", "11.168.192.in-addr.arpa.", "12.168.192.in-addr.arpa.", "13.168.192.in-addr.arpa.", "14.168.192.in-addr.arpa.", "15.168.192.in-addr.arpa."}},
	{"2001:db8:f0::/42", []string{"2001:db8:c0::/44", "2001:db8:d0::/44", "2001:db8:e0::/44", "2001:db8:f0::/44"}, []string{"c.0.0.8.b.d.0.1.0.0.2.ip6.arpa.", "d.0.0.8.b.d.0.1.0.0.2.ip6.arpa.", "e.0.0.8.b.d.0.1.0.0.2.ip6.arpa.", "f.0.0.8.b.d.0.1.0.0.2.ip6.arpa."}},
}

func TestSplit(t *testing.T) {
	for i, tc := range tests {
		_, n, _ := net.ParseCIDR(tc.in)
		nets := Split(n)
		if len(nets) != len(tc.expected) {
			t.Errorf("Test %d, expected %d subnets, got %d", i, len(tc.expected), len(nets))
			continue
		}
		for j := range nets {
			if nets[j] != tc.expected[j] {
				t.Errorf("Test %d, expected %s, got %s", i, tc.expected[j], nets[j])
			}
		}
	}
}

// TestSplitManualIPNet covers networks that don't come from net.ParseCIDR.
func TestSplitManualIPNet(t *testing.T) {
	tests := []struct {
		name     string
		in       *net.IPNet
		expected []string
	}{
		{"host bits", &net.IPNet{IP: net.IP{192, 168, 1, 1}, Mask: net.CIDRMask(23, 32)}, []string{"192.168.0.0/24", "192.168.1.0/24"}},
		{"16-byte IPv4", &net.IPNet{IP: net.ParseIP("192.168.0.0"), Mask: net.CIDRMask(23, 32)}, []string{"192.168.0.0/24", "192.168.1.0/24"}},
		{"16-byte IPv4 with host bits", &net.IPNet{IP: net.ParseIP("192.168.1.1"), Mask: net.CIDRMask(23, 32)}, []string{"192.168.0.0/24", "192.168.1.0/24"}},
		{"IPv6 host bits", &net.IPNet{IP: net.ParseIP("2001:db9::1"), Mask: net.CIDRMask(31, 128)}, []string{"2001:db8::/32", "2001:db9::/32"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Split(tc.in); !slices.Equal(got, tc.expected) {
				t.Errorf("Expected %v, got %v", tc.expected, got)
			}
		})
	}
}

func TestReverse(t *testing.T) {
	for i, tc := range tests {
		_, n, _ := net.ParseCIDR(tc.in)
		nets := Split(n)
		reverse := Reverse(nets)
		for j := range reverse {
			if reverse[j] != tc.zones[j] {
				t.Errorf("Test %d, expected %s, got %s", i, tc.zones[j], reverse[j])
			}
		}
	}
}
