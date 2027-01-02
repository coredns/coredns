package proxy

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/pkg/transport"
	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

const (
	// Long enough that a random case never is the original one.
	name0x20   = "www.A-Long-Name-With-Many-Letters-For-DNS0x20.Example.org."
	domain0x20 = "A-Long-Name-With-Many-Letters-For-DNS0x20.Example.org."
)

func isUDP(w dns.ResponseWriter) bool { return w.LocalAddr().Network() == "udp" }

// reply0x20 returns a reply with names that are compressed with pointers to the question.
func reply0x20(r *dns.Msg) *dns.Msg {
	ret := new(dns.Msg)
	ret.SetReply(r)
	ret.Compress = r.Question[0].Qtype == dns.TypeA
	name := r.Question[0].Name
	domain := name[strings.Index(name, ".")+1:]
	ret.Answer = []dns.RR{
		&dns.CNAME{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: 60}, Target: domain},
		test.A(domain + " 60 IN A 127.0.0.1"),
	}
	return ret
}

func newProxy0x20(t *testing.T, handler dns.HandlerFunc) *Proxy {
	t.Helper()
	s := dnstest.NewServer(handler)
	t.Cleanup(s.Close)
	p := NewProxy("TestDNS0x20", s.Addr, transport.DNS)
	p.readTimeout = 500 * time.Millisecond
	p.Start(5 * time.Second)
	t.Cleanup(p.Stop)
	return p
}

func connect0x20(t *testing.T, p *Proxy, qtype uint16, opts Options) *dns.Msg {
	t.Helper()
	m := new(dns.Msg)
	m.SetQuestion(name0x20, qtype)
	id := m.Id

	resp, _, _, err := p.Connect(context.Background(), request.Request{Req: m, W: &test.ResponseWriter{}}, opts)
	if err != nil {
		t.Fatalf("Failed to connect to testdnsserver: %s", err)
	}
	if m.Id != id || m.Question[0].Name != name0x20 {
		t.Errorf("Expected the request to stay the same, got %v", m)
	}
	if resp.Id != id {
		t.Errorf("Expected ID %d, got %d", id, resp.Id)
	}
	return resp
}

func TestDNS0x20(t *testing.T) {
	var name atomic.Value
	p := newProxy0x20(t, func(w dns.ResponseWriter, r *dns.Msg) {
		name.Store(r.Question[0].Name)
		w.WriteMsg(reply0x20(r))
	})

	resp := connect0x20(t, p, dns.TypeAAAA, Options{DNS0x20: true}) // Without compression.
	if x := resp.Answer[0].Header().Name; x != name0x20 {
		t.Errorf("Expected owner %s, got %s", name0x20, x)
	}

	resp = connect0x20(t, p, dns.TypeA, Options{DNS0x20: true})
	sent := name.Load().(string)
	if sent == name0x20 || !strings.EqualFold(sent, name0x20) {
		t.Errorf("Expected %s with a random case, got %s", name0x20, sent)
	}
	if x := resp.Question[0].Name; x != name0x20 {
		t.Errorf("Expected question %s, got %s", name0x20, x)
	}
	if x := resp.Answer[0].Header().Name; x != name0x20 {
		t.Errorf("Expected owner %s, got %s", name0x20, x)
	}
	if x := resp.Answer[0].(*dns.CNAME).Target; x != domain0x20 {
		t.Errorf("Expected target %s, got %s", domain0x20, x)
	}

	connect0x20(t, p, dns.TypeA, Options{})
	if x := name.Load().(string); x != name0x20 {
		t.Errorf("Expected %s without dns0x20, got %s", name0x20, x)
	}
	connect0x20(t, p, dns.TypeA, Options{DNS0x20: true, ForceTCP: true})
	if x := name.Load().(string); x != name0x20 {
		t.Errorf("Expected %s over TCP, got %s", name0x20, x)
	}
}

func TestDNS0x20OtherQuestion(t *testing.T) {
	p := newProxy0x20(t, func(w dns.ResponseWriter, r *dns.Msg) {
		other := r.Copy()
		other.Question[0].Name = strings.Replace(name0x20, "www", "ftp", 1)
		w.WriteMsg(reply0x20(other))
		other.Question[0].Name = "example.org."
		w.WriteMsg(reply0x20(other))
		w.WriteMsg(reply0x20(r))
	})

	if x := connect0x20(t, p, dns.TypeA, Options{DNS0x20: true}).Question[0].Name; x != name0x20 {
		t.Errorf("Expected question %s, got %s", name0x20, x)
	}
}

func TestDNS0x20SpoofedResponse(t *testing.T) {
	var udp, tcp atomic.Int32
	p := newProxy0x20(t, func(w dns.ResponseWriter, r *dns.Msg) {
		if !isUDP(w) {
			tcp.Add(1)
			w.WriteMsg(reply0x20(r))
			return
		}
		udp.Add(1)
		spoofed := r.Copy()
		spoofed.Question[0].Name = strings.ToLower(name0x20)
		ret := reply0x20(spoofed)
		ret.Answer[1].(*dns.A).A[3] = 66
		w.WriteMsg(ret)
	})

	for i := int32(1); i <= 2; i++ {
		resp := connect0x20(t, p, dns.TypeA, Options{DNS0x20: true})
		if x := resp.Answer[1].(*dns.A).A.String(); x != "127.0.0.1" {
			t.Errorf("Expected the address from the response over TCP, got %s", x)
		}
		// The upstream keeps the case over TCP, so DNS 0x20 stays on.
		if udp.Load() != i || tcp.Load() != i {
			t.Errorf("Expected %d queries over UDP and TCP, got %d and %d", i, udp.Load(), tcp.Load())
		}
	}
}

func TestDNS0x20UpstreamChangesCase(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tcp      bool
		udp, all int32
	}{
		{name: "with TCP", tcp: true, udp: 2, all: 3},
		{name: "without TCP", udp: 3, all: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var udp, all atomic.Int32
			p := newProxy0x20(t, func(w dns.ResponseWriter, r *dns.Msg) {
				all.Add(1)
				if isUDP(w) {
					udp.Add(1)
				} else if !tc.tcp {
					w.Close()
					return
				}
				r.Question[0].Name = strings.ToLower(r.Question[0].Name)
				w.WriteMsg(reply0x20(r))
			})

			for range 2 {
				resp := connect0x20(t, p, dns.TypeA, Options{DNS0x20: true})
				if len(resp.Answer) != 2 {
					t.Errorf("Expected 2 records, got %d", len(resp.Answer))
				}
			}
			// Only the first query is sent more than once.
			if udp.Load() != tc.udp || all.Load() != tc.all {
				t.Errorf("Expected %d queries, %d over UDP, got %d and %d", tc.all, tc.udp, all.Load(), udp.Load())
			}
		})
	}
}

func TestRandomizeCase(t *testing.T) {
	for _, name := range []string{".", "123.", name0x20, strings.Repeat("a.", 127), strings.Repeat(strings.Repeat("z", 61)+".", 4)} {
		m := new(dns.Msg)
		m.SetQuestion(name, dns.TypeA)
		wire, err := m.Pack()
		if err != nil {
			t.Fatal(err)
		}
		if q := randomizeCase(wire); q == nil || !equalFold(q.orig, q.sent) {
			t.Errorf("Expected a question for %s, got %v", name, q)
		}
		if err := m.Unpack(wire); err != nil || !strings.EqualFold(m.Question[0].Name, name) || m.Question[0].Qtype != dns.TypeA {
			t.Errorf("Expected %s, got %v, %v", name, m.Question, err)
		}
		for i := range wire {
			if q := randomizeCase(wire[:i]); q != nil && i < len(wire) {
				t.Errorf("Expected no question for %d of %d bytes", i, len(wire))
			}
		}
	}
}
