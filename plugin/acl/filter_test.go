package acl

import (
	"net"
	"net/netip"
	"testing"
)

func TestIPFilter(t *testing.T) {
	f := newIPFilter()
	for _, s := range []string{"10.0.0.0/8", "10.1.0.0/16", "11.0.0.0/8", "192.168.1.1/32", "2001:db8::/32", "::ffff:172.16.0.0/108"} {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		f.insertNet(n)
	}
	tests := []struct {
		ip   string
		want bool
	}{
		{"10.1.2.3", true},
		{"11.1.2.3", true},
		{"12.0.0.0", false},
		{"192.168.1.1", true},
		{"192.168.1.2", false},
		{"2001:db8::1", true},
		{"2001:db9::1", false},
		// Nested and adjacent networks.
		{"10.255.255.255", true},
		{"192.168.1.0", false},
		// An IPv4-mapped address is matched as IPv4.
		{"::ffff:10.1.2.3", true},
		// An IPv4-mapped network is IPv6 and never matches: IPv4-mapped
		// addresses are matched as IPv4.
		{"172.16.0.1", false},
		{"::ffff:172.16.0.1", false},
	}
	for _, tc := range tests {
		if got := f.contains(netip.MustParseAddr(tc.ip)); got != tc.want {
			t.Errorf("contains(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}

	edges := newIPFilter()
	for _, p := range []string{"255.255.255.255/32", "0.0.0.0/32", "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128"} {
		edges.insert(netip.MustParsePrefix(p))
	}
	for ip, want := range map[string]bool{"255.255.255.255": true, "255.255.255.254": false, "0.0.0.0": true, "0.0.0.1": false, "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff": true, "::": false} {
		if got := edges.contains(netip.MustParseAddr(ip)); got != want {
			t.Errorf("edges: contains(%s) = %v, want %v", ip, got, want)
		}
	}

	all := newDefaultFilter()
	for _, ip := range []string{"0.0.0.0", "255.255.255.255", "::", "2001:db8::1", "::ffff:10.0.0.1"} {
		if !all.contains(netip.MustParseAddr(ip)) {
			t.Errorf("default filter does not contain %s", ip)
		}
	}
}
