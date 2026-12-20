package dnsutil

import (
	"testing"
)

func TestExtractAddressFromReverse(t *testing.T) {
	tests := []struct {
		reverseName     string
		expectedAddress string
	}{
		{
			"54.119.58.176.in-addr.arpa.",
			"176.58.119.54",
		},
		{
			".58.176.in-addr.arpa.",
			"",
		},
		{
			"b.a.9.8.7.6.5.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.in-addr.arpa.",
			"",
		},
		{
			"b.a.9.8.7.6.5.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"2001:db8::567:89ab",
		},
		{
			"d.0.1.0.0.2.ip6.arpa.",
			"",
		},
		{
			"54.119.58.176.ip6.arpa.",
			"",
		},
		{
			// 33 nibbles: reverse6 grouped only the first 32 and answered with
			// the address of a different host instead of rejecting the name.
			"a.b.a.9.8.7.6.5.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"",
		},
		{
			"::.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"",
		},
		{
			// 32 labels, but one is empty, so its group is 3 nibbles short.
			".a.b.9.8.7.6.5.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"",
		},
		{
			// Uppercase nibbles are still a valid name.
			"B.A.9.8.7.6.5.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.B.D.0.1.0.0.2.ip6.arpa.",
			"2001:db8::567:89ab",
		},
		{
			// Uppercase and mixed-case reverse zone suffixes are valid DNS names.
			"54.119.58.176.IN-ADDR.ARPA.",
			"176.58.119.54",
		},
		{
			"54.119.58.176.In-Addr.Arpa.",
			"176.58.119.54",
		},
		{
			"B.A.9.8.7.6.5.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.B.D.0.1.0.0.2.IP6.ARPA.",
			"2001:db8::567:89ab",
		},
		{
			// IPv4-mapped IPv6 addresses disguised in in-addr.arpa. must be rejected.
			"1.0.0.::ffff:127.in-addr.arpa.",
			"",
		},
		{
			"::ffff:7f00:1.in-addr.arpa.",
			"",
		},
		{
			"1.0.0.0:0:0:0:0:ffff:127.in-addr.arpa.",
			"",
		},
		{
			"NONAME",
			"",
		},
		{
			"",
			"",
		},
	}
	for i, test := range tests {
		got := ExtractAddressFromReverse(test.reverseName)
		if got != test.expectedAddress {
			t.Errorf("Test %d, expected '%s', got '%s'", i, test.expectedAddress, got)
		}
	}
}

func TestIsReverse(t *testing.T) {
	tests := []struct {
		name     string
		expected int
	}{
		{"b.a.9.8.7.6.5.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.", 2},
		{"B.A.9.8.7.6.5.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.B.D.0.1.0.0.2.IP6.ARPA.", 2},
		{"d.0.1.0.0.2.in-addr.arpa.", 1},
		{"54.119.58.176.IN-ADDR.ARPA.", 1},
		{"54.119.58.176.In-Addr.Arpa.", 1},
		{"example.com.", 0},
		{"", 0},
		{"in-addr.arpa.example.com.", 0},
	}
	for i, tc := range tests {
		got := IsReverse(tc.name)
		if got != tc.expected {
			t.Errorf("Test %d, got %d, expected %d for %s", i, got, tc.expected, tc.name)
		}
	}
}
