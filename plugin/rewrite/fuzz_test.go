package rewrite

import (
	"testing"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/plugin/pkg/fuzz"

	"github.com/miekg/dns"
)

// FuzzRewrite feeds arbitrary DNS messages to the rewrite plugin, configured
// with an edns0 subnet rule, so that `go test -fuzz=FuzzRewrite ./plugin/rewrite`
// works without go-fuzz.
func FuzzRewrite(f *testing.F) {
	c := caddy.NewTestController("dns", "rewrite edns0 subnet set 24 56")
	rules, err := rewriteParse(c)
	if err != nil {
		f.Fatalf("parsing the rewrite rule: %v", err)
	}
	r := Rewrite{Rules: rules}

	m := new(dns.Msg)
	m.SetQuestion("example.org.", dns.TypeA)
	m.SetEdns0(4096, false)
	if seed, err := m.Pack(); err == nil {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		fuzz.Do(r, data)
	})
}
