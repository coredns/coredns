package forward

import (
	"sync"
	"testing"

	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/pkg/fuzz"
	"github.com/coredns/coredns/plugin/pkg/proxy"

	"github.com/miekg/dns"
)

var (
	fuzzForwardOnce sync.Once
	fuzzForward     *Forward
)

// FuzzForward feeds arbitrary DNS messages to the forward plugin, pointed at a
// local server that reflects the query, so that
// `go test -fuzz=FuzzForward ./plugin/forward` works without go-fuzz.
func FuzzForward(f *testing.F) {
	fuzzForwardOnce.Do(func() {
		fuzzForward = New()
		s := dnstest.NewServer(reflector{}.reflectHandler)
		fuzzForward.SetProxy(proxy.NewProxy("FuzzForwardPlugin1", s.Addr, "tcp"))
		fuzzForward.SetProxy(proxy.NewProxy("FuzzForwardPlugin2", s.Addr, "udp"))
	})
	for _, q := range [][2]string{{"example.org.", "A"}, {"example.org.", "AAAA"}, {"example.org.", "TXT"}} {
		m := new(dns.Msg)
		m.SetQuestion(q[0], dns.StringToType[q[1]])
		m.SetEdns0(4096, true)
		if seed, err := m.Pack(); err == nil {
			f.Add(seed)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		fuzz.Do(fuzzForward, data)
	})
}

type reflector struct{}

func (r reflector) reflectHandler(w dns.ResponseWriter, req *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(req)
	w.WriteMsg(m)
}
