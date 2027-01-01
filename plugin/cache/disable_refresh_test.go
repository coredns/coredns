package cache

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/test"

	"github.com/miekg/dns"
)

// TestDisableZonesApplyToRefreshes verifies that the "disable success" and
// "disable denial" zone exceptions are honored when an entry is refreshed by
// prefetch or serve_stale, not only on an ordinary cache miss.
func TestDisableZonesApplyToRefreshes(t *testing.T) {
	modes := []string{
		"prefetch 1 1m 10%",
		"serve_stale 1h immediate",
		"serve_stale 1h verify",
	}

	for _, disable := range []string{"denial", "success"} {
		for _, mode := range modes {
			t.Run(fmt.Sprintf("disable=%s/%s", disable, mode), func(t *testing.T) {
				c, err := cacheParse(caddy.NewTestController("dns",
					fmt.Sprintf("cache . {\n%s\ndisable %s example.org\n}", mode, disable)))
				if err != nil {
					t.Fatalf("unexpected parse error: %v", err)
				}

				now := time.Now()
				c.now = func() time.Time { return now }

				// Start with the opposite kind of answer so that the first
				// answer does get cached (it is not in a disabled zone list).
				// After that the upstream flips, and the refresh produces the
				// answer type whose caching is disabled for example.org.
				exists := disable == "denial"
				c.Next = plugin.HandlerFunc(func(_ context.Context, w dns.ResponseWriter, q *dns.Msg) (int, error) {
					m := new(dns.Msg)
					m.SetReply(q)
					if !exists {
						m.Rcode = dns.RcodeNameError
						m.Ns = []dns.RR{test.SOA("example.org. 80 IN SOA ns.example.org. admin.example.org. 1 7200 3600 1209600 80")}
					} else {
						m.Answer = []dns.RR{test.A("host.example.org. 80 IN A 127.0.0.53")}
					}
					w.WriteMsg(m)
					return dns.RcodeSuccess, nil
				})

				query := func() string {
					req := new(dns.Msg)
					req.SetQuestion("host.example.org.", dns.TypeA)
					rec := dnstest.NewRecorder(&test.ResponseWriter{})
					c.ServeDNS(context.Background(), rec, req)
					time.Sleep(50 * time.Millisecond) // let a background refresh finish
					return dns.RcodeToString[rec.Rcode]
				}

				query()
				exists = !exists
				now = now.Add(75 * time.Second)
				if mode[:8] != "prefetch" {
					now = now.Add(15 * time.Second) // expired, for serve_stale
				}
				query() // refreshes the entry with the disabled answer type
				now = now.Add(20 * time.Second)
				if disable == "denial" && c.ncache.Len() != 0 {
					t.Errorf("denial cache has %d entries for a zone with denial caching disabled", c.ncache.Len())
				}
				if disable == "success" && c.pcache.Len() != 0 {
					t.Errorf("success cache has %d entries for a zone with success caching disabled", c.pcache.Len())
				}
			})
		}
	}
}
