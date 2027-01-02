package dns64

import (
	"fmt"
	"testing"

	"github.com/coredns/caddy"
)

func TestSetupDns64PrefixLengths(t *testing.T) {
	for _, length := range []int{32, 40, 48, 56, 64, 72, 80, 88, 96} {
		prefix := fmt.Sprintf("2001:db8::/%d", length)
		for _, input := range []string{
			"dns64 " + prefix,
			"dns64 {\n prefix " + prefix + "\n}",
		} {
			t.Run(input, func(t *testing.T) {
				c := caddy.NewTestController("dns", input)
				_, err := dns64Parse(c)
				invalid := length == 72 || length == 80 || length == 88
				if (err != nil) != invalid {
					t.Errorf("prefix /%d: expected error %v, got %v", length, invalid, err)
				}
			})
		}
	}
}

func TestSetupDns64(t *testing.T) {
	tests := []struct {
		inputUpstreams   string
		shouldErr        bool
		wantPrefix       string
		wantAllowIpv4    bool
		wantTranslateAll bool
	}{
		{
			`dns64`,
			false,
			"64:ff9b::/96",
			false,
			false,
		},
		{
			`dns64 64:dead::/96`,
			false,
			"64:dead::/96",
			false,
			false,
		},
		{
			`dns64 {
				translate_all
			}`,
			false,
			"64:ff9b::/96",
			false,
			true,
		},
		{
			`dns64`,
			false,
			"64:ff9b::/96",
			false,
			false,
		},
		{
			`dns64 {
				prefix 64:ff9b::/96
			}`,
			false,
			"64:ff9b::/96",
			false,
			false,
		},
		{
			`dns64 {
				prefix 64:ff9b::/32
			}`,
			false,
			"64:ff9b::/32",
			false,
			false,
		},
		{
			`dns64 {
				prefix 64:ff9b::/52
			}`,
			true,
			"64:ff9b::/52",
			false,
			false,
		},
		{
			`dns64 64:ff9b:0:0:100::/96`,
			true,
			"64:ff9b::/96",
			false,
		},
		{
			`dns64 {
				prefix 64:ff9b:0:0:100::/96
			}`,
			true,
			"64:ff9b::/96",
			false,
		},
		{
			`dns64 {
				prefix 64:ff9b::/104
			}`,
			true,
			"64:ff9b::/104",
			false,
			false,
		},
		{
			`dns64 {
				prefix 8.8.8.8/24
			}`,
			true,
			"8.8.9.9/24",
			false,
			false,
		},
		{
			`dns64 {
				prefix 64:ff9b::/96
			}`,
			false,
			"64:ff9b::/96",
			false,
			false,
		},
		{
			`dns64 {
				prefix 2002:ac12:b083::/96
			}`,
			false,
			"2002:ac12:b083::/96",
			false,
			false,
		},
		{
			`dns64 {
				prefix 2002:c0a8:a88a::/48
			}`,
			false,
			"2002:c0a8:a88a::/48",
			false,
			false,
		},
		{
			`dns64 foobar {
				prefix 64:ff9b::/96
			}`,
			true,
			"64:ff9b::/96",
			false,
			false,
		},
		{
			`dns64 foobar`,
			true,
			"64:ff9b::/96",
			false,
			false,
		},
		{
			`dns64 {
				foobar
			}`,
			true,
			"64:ff9b::/96",
			false,
			false,
		},
		{
			`dns64 {
				allow_ipv4
			}`,
			false,
			"64:ff9b::/96",
			true,
			false,
		},
		{
			`dns64 64:dead::/96 {
				allow_ipv4
			}`,
			false,
			"64:dead::/96",
			true,
			false,
		},
		{
			`dns64 64:dead::/96 {
				translate_all
			}`,
			false,
			"64:dead::/96",
			false,
			true,
		},
		{
			`dns64 64:dead::/96 {
				allow_ipv4
				translate_all
			}`,
			false,
			"64:dead::/96",
			true,
			true,
		},
		{
			`dns64 64:dead::/96 {
				prefix 2001:db8::/96
			}`,
			false,
			"2001:db8::/96",
			false,
			false,
		},
		{
			`dns64 64:dead::/96 {
				foobar
			}`,
			true,
			"",
			false,
			false,
		},
		{
			`dns64 64:dead::/96 {
				prefix foobar
			}`,
			true,
			"",
			false,
			false,
		},
		{
			`dns64 64:dead::/96 {
				prefix
			}`,
			true,
			"",
			false,
			false,
		},
		{
			`dns64 64:dead::/96 2001:db8::/96`,
			true,
			"",
			false,
			false,
		},
	}

	for i, test := range tests {
		c := caddy.NewTestController("dns", test.inputUpstreams)
		dns64, err := dns64Parse(c)
		if (err != nil) != test.shouldErr {
			t.Errorf("Test %d expected %v error, got %v for %s", i+1, test.shouldErr, err, test.inputUpstreams)
		}
		if err == nil {
			if dns64.Prefix.String() != test.wantPrefix {
				t.Errorf("Test %d expected prefix %s, got %v", i+1, test.wantPrefix, dns64.Prefix.String())
			}
			if dns64.AllowIPv4 != test.wantAllowIpv4 {
				t.Errorf("Test %d expected prefix %v, got %v", i+1, test.wantAllowIpv4, dns64.AllowIPv4)
			}
			if dns64.TranslateAll != test.wantTranslateAll {
				t.Errorf("Test %d expected TranslateAll %v, got %v", i+1, test.wantTranslateAll, dns64.TranslateAll)
			}
		}
	}
}
