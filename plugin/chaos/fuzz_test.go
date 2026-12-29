package chaos

import (
	"testing"

	"github.com/coredns/coredns/plugin/pkg/fuzz"

	"github.com/miekg/dns"
)

// FuzzChaos feeds arbitrary DNS messages to the chaos plugin, so that
// `go test -fuzz=FuzzChaos ./plugin/chaos` works without go-fuzz.
func FuzzChaos(f *testing.F) {
	f.Add(seedQuery("version.bind.", "TXT"))
	f.Add(seedQuery("authors.bind.", "TXT"))
	c := Chaos{}
	f.Fuzz(func(t *testing.T, data []byte) {
		fuzz.Do(c, data)
	})
}

func seedQuery(name, qtype string) []byte {
	m := new(dns.Msg)
	m.SetQuestion(name, dns.StringToType[qtype])
	m.SetEdns0(4096, false)
	b, _ := m.Pack()
	return b
}
