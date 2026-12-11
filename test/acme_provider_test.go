package test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	tlsplugin "github.com/coredns/coredns/plugin/tls"

	"github.com/caddyserver/certmagic"
	"github.com/libdns/libdns"
	"github.com/miekg/dns"
)

const externalZone = "external.example."

var externalAuthority testACMEAuthority

func init() {
	tlsplugin.RegisterACMEDNSProvider("test-authority", func() (certmagic.DNSProvider, error) {
		return &externalAuthority, nil
	})
}

type testACMEAuthority struct {
	mu      sync.Mutex
	value   string
	cleaned chan struct{}
}

func (a *testACMEAuthority) AppendRecords(_ context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if zone != externalZone || len(records) != 1 {
		return nil, fmt.Errorf("unexpected publication in %s: %v", zone, records)
	}
	rr := records[0].RR()
	if rr.Type != "TXT" || rr.Name != "_acme-challenge.dns" || rr.Data == "" || a.value != "" {
		return nil, fmt.Errorf("unexpected challenge record: %v", rr)
	}
	a.value = rr.Data
	return records, nil
}

func (a *testACMEAuthority) DeleteRecords(_ context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if zone != externalZone || len(records) != 1 || a.value == "" || records[0].RR().Data != a.value {
		return nil, errors.New("cleanup did not identify the published TXT record")
	}
	a.value = ""
	select {
	case a.cleaned <- struct{}{}:
	default:
	}
	return records, nil
}

func (a *testACMEAuthority) ServeDNS(w dns.ResponseWriter, r *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(r)
	m.Authoritative = true
	q := r.Question[0]
	switch {
	case q.Name == externalZone && q.Qtype == dns.TypeSOA:
		m.Answer = []dns.RR{&dns.SOA{
			Hdr: dns.RR_Header{Name: externalZone, Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 60},
			Ns:  "ns." + externalZone, Mbox: "hostmaster." + externalZone, Serial: 1, Refresh: 60,
		}}
	case q.Name == "_acme-challenge.dns."+externalZone && q.Qtype == dns.TypeTXT:
		a.mu.Lock()
		if a.value != "" {
			m.Answer = []dns.RR{&dns.TXT{
				Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET},
				Txt: []string{a.value},
			}}
		}
		a.mu.Unlock()
	}
	w.WriteMsg(m)
}

func TestACMEExternalDNS01CertificateManagement(t *testing.T) {
	cleaned := make(chan struct{}, 1)
	externalAuthority.mu.Lock()
	externalAuthority.value, externalAuthority.cleaned = "", cleaned
	externalAuthority.mu.Unlock()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pc, err := net.ListenPacket("udp4", ln.Addr().String())
	if err != nil {
		ln.Close()
		t.Fatal(err)
	}
	for _, server := range []*dns.Server{{Listener: ln}, {PacketConn: pc}} {
		started := make(chan struct{})
		server.Handler = &externalAuthority
		server.NotifyStartedFunc = func() { close(started) }
		go server.ActivateAndServe()
		<-started
		t.Cleanup(func() { server.Shutdown() })
	}

	// Only the external authority serves plain DNS; the issuing CoreDNS has a DoT listener.
	testACMEManagedDoT(t, "dns.external.example", pc.LocalAddr().String(), "", "dns_provider test-authority")
	select {
	case <-cleaned:
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not clean up the challenge TXT record")
	}
}
