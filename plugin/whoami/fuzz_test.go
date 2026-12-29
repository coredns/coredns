package whoami

import (
	"testing"

	"github.com/coredns/coredns/plugin/pkg/fuzz"

	"github.com/miekg/dns"
)

// FuzzWhoami feeds arbitrary DNS messages to the whoami plugin, so that
// `go test -fuzz=FuzzWhoami ./plugin/whoami` works without go-fuzz.
func FuzzWhoami(f *testing.F) {
	f.Add(seedQuery("example.org.", "A"))
	f.Add(seedQuery("example.org.", "AAAA"))
	w := Whoami{}
	f.Fuzz(func(t *testing.T, data []byte) {
		fuzz.Do(w, data)
	})
}

func seedQuery(name, qtype string) []byte {
	m := new(dns.Msg)
	m.SetQuestion(name, dns.StringToType[qtype])
	m.SetEdns0(4096, false)
	b, _ := m.Pack()
	return b
}
