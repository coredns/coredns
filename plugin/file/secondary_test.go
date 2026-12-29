package file

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/plugin/transfer"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

func TestLess(t *testing.T) {
	const (
		min  = 0
		max  = 4294967295
		low  = 12345
		high = 4000000000
	)

	if less(min, max) {
		t.Fatalf("Less: should be false")
	}
	if !less(max, min) {
		t.Fatalf("Less: should be true")
	}
	if !less(high, low) {
		t.Fatalf("Less: should be true")
	}
	if !less(7, 9) {
		t.Fatalf("Less; should be true")
	}
}

type soa struct {
	serial uint32
}

func (s *soa) Handler(w dns.ResponseWriter, req *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(req)
	switch req.Question[0].Qtype {
	case dns.TypeSOA:
		m.Answer = make([]dns.RR, 1)
		m.Answer[0] = test.SOA(fmt.Sprintf("%s IN SOA bla. bla. %d 0 0 0 0 ", testZone, s.serial))
		w.WriteMsg(m)
	case dns.TypeAXFR:
		m.Answer = make([]dns.RR, 4)
		m.Answer[0] = test.SOA(fmt.Sprintf("%s IN SOA bla. bla. %d 0 0 0 0 ", testZone, s.serial))
		m.Answer[1] = test.A(fmt.Sprintf("%s IN A 127.0.0.1", testZone))
		m.Answer[2] = test.A(fmt.Sprintf("%s IN A 127.0.0.1", testZone))
		m.Answer[3] = test.SOA(fmt.Sprintf("%s IN SOA bla. bla. %d 0 0 0 0 ", testZone, s.serial))
		w.WriteMsg(m)
	}
}

func (s *soa) TransferHandler(w dns.ResponseWriter, req *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(req)
	m.Answer = make([]dns.RR, 1)
	m.Answer[0] = test.SOA(fmt.Sprintf("%s IN SOA bla. bla. %d 0 0 0 0 ", testZone, s.serial))
	w.WriteMsg(m)
}

const testZone = "secondary.miek.nl."

func TestShouldTransfer(t *testing.T) {
	soa := soa{250}

	s := dnstest.NewServer(soa.Handler)
	defer s.Close()

	z := NewZone("testzone", "test")
	z.origin = testZone
	z.TransferFrom = []string{s.Addr}

	// when we have a nil SOA (initial state)
	should, err := z.shouldTransfer()
	if err != nil {
		t.Fatalf("Unable to run shouldTransfer: %v", err)
	}
	if !should {
		t.Fatalf("ShouldTransfer should return true for serial: %d", soa.serial)
	}
	// Serial smaller
	z.SOA = test.SOA(fmt.Sprintf("%s IN SOA bla. bla. %d 0 0 0 0 ", testZone, soa.serial-1))
	should, err = z.shouldTransfer()
	if err != nil {
		t.Fatalf("Unable to run shouldTransfer: %v", err)
	}
	if !should {
		t.Fatalf("ShouldTransfer should return true for serial: %d", soa.serial-1)
	}
	// Serial equal
	z.SOA = test.SOA(fmt.Sprintf("%s IN SOA bla. bla. %d 0 0 0 0 ", testZone, soa.serial))
	should, err = z.shouldTransfer()
	if err != nil {
		t.Fatalf("Unable to run shouldTransfer: %v", err)
	}
	if should {
		t.Fatalf("ShouldTransfer should return false for serial: %d", soa.serial)
	}
	// Expired zone, serial equal and serial larger than the one of the primary
	z.Expired = true
	for _, serial := range []uint32{soa.serial, soa.serial + 1} {
		z.SOA = test.SOA(fmt.Sprintf("%s IN SOA bla. bla. %d 0 0 0 0 ", testZone, serial))
		should, err = z.shouldTransfer()
		if err != nil {
			t.Fatalf("Unable to run shouldTransfer: %v", err)
		}
		if !should {
			t.Fatalf("ShouldTransfer should return true for an expired zone with serial: %d", serial)
		}
	}
	// Expired zone, primary not reachable
	s.Close()
	if should, err = z.shouldTransfer(); should || err == nil {
		t.Fatalf("ShouldTransfer should fail without a primary, got: %t, %v", should, err)
	}
}

func TestExpiredZoneRecoversWithUnchangedSerial(t *testing.T) {
	soa := soa{250}

	s := dnstest.NewServer(soa.Handler)
	defer s.Close()

	// A NOTIFY is only accepted from the address of a primary.
	host, _, err := net.SplitHostPort(s.Addr)
	if err != nil {
		t.Fatalf("Unable to split server address: %v", err)
	}
	z := NewZone(testZone, "test")
	z.TransferFrom = []string{s.Addr}
	if err := z.TransferIn(nil); err != nil {
		t.Fatalf("Unable to run TransferIn: %v", err)
	}
	f := File{Zones: Zones{Z: map[string]*Zone{testZone: z}, Names: []string{testZone}}}

	query := func() int {
		m := new(dns.Msg)
		m.SetQuestion(testZone, dns.TypeA)
		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		rcode, err := f.ServeDNS(context.TODO(), rec, m)
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if rcode == dns.RcodeSuccess && len(rec.Msg.Answer) == 0 {
			t.Fatal("Expected an answer from the zone")
		}
		return rcode
	}

	z.Expired = true
	if rcode := query(); rcode != dns.RcodeServerFailure {
		t.Fatalf("Expected SERVFAIL from an expired zone, got %s", dns.RcodeToString[rcode])
	}

	notify := new(dns.Msg)
	notify.SetNotify(testZone)
	if _, err := f.ServeDNS(context.TODO(), &test.ResponseWriter{RemoteIP: host}, notify); err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if rcode := query(); rcode != dns.RcodeSuccess {
		t.Fatalf("Expected the zone to be served after the transfer, got %s", dns.RcodeToString[rcode])
	}
}

func TestTransferIn(t *testing.T) {
	soa := soa{250}

	s := dnstest.NewServer(soa.Handler)
	defer s.Close()

	z := new(Zone)
	z.origin = testZone
	z.TransferFrom = []string{s.Addr}

	if err := z.TransferIn(nil); err != nil {
		t.Fatalf("Unable to run TransferIn: %v", err)
	}
	if z.SOA.String() != fmt.Sprintf("%s	3600	IN	SOA	bla. bla. 250 0 0 0 0", testZone) {
		t.Fatalf("Unknown SOA transferred")
	}
}

func TestUpdateStopsBeforeInitialTransfer(t *testing.T) {
	z := NewZone(testZone, "test")
	updateShutdown := make(chan bool)
	done := make(chan struct{})

	go func() {
		if err := z.Update(updateShutdown, nil); err != nil {
			t.Errorf("Unexpected update error: %v", err)
		}
		close(done)
	}()

	close(updateShutdown)

	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Update did not stop while waiting for initial SOA")
	}
}

func TestIsNotify(t *testing.T) {
	z := new(Zone)
	z.origin = testZone
	state := newRequest(testZone, dns.TypeSOA)
	// need to set opcode
	state.Req.Opcode = dns.OpcodeNotify

	z.TransferFrom = []string{"10.240.0.1:53"} // IP from testing/responseWriter
	if !z.isNotify(state) {
		t.Fatal("Should have been valid notify")
	}
	z.TransferFrom = []string{"10.240.0.2:53"}
	if z.isNotify(state) {
		t.Fatal("Should have been invalid notify")
	}
}

func newRequest(_zone string, _qtype uint16) request.Request {
	m := new(dns.Msg)
	m.SetQuestion("example.com.", dns.TypeA)
	m.SetEdns0(4097, true)
	return request.Request{W: &test.ResponseWriter{}, Req: m}
}

func TestUpdateWithZeroSOATimers(t *testing.T) {
	z := NewZone(testZone, "test")
	z.SOA = test.SOA(
		fmt.Sprintf("%s IN SOA bla. bla. 1 0 0 0 0", testZone),
	)

	updateShutdown := make(chan bool)
	time.AfterFunc(10*time.Millisecond, func() {
		close(updateShutdown)
	})

	if err := z.UpdateWithTransfer(
		updateShutdown,
		nil,
		func(*Zone, *transfer.Transfer) error { return nil },
	); err != nil {
		t.Fatalf("Unexpected update error: %v", err)
	}
}

func TestTransferInDoesNotMergeRecordsFromFailedPrimary(t *testing.T) {
	const serial = 250
	injectedName := "evil." + testZone
	legitimateName := "www." + testZone

	soaRR := func() dns.RR {
		return test.SOA(fmt.Sprintf("%s IN SOA bla. bla. %d 0 0 0 0", testZone, serial))
	}

	// The first primary sends a valid first AXFR envelope containing an injected
	// record, but never sends the terminating SOA. Closing the connection makes
	// the transfer fail with EOF after those records have been delivered.
	malicious := dnstest.NewMultipleServer(func(w dns.ResponseWriter, req *dns.Msg) {
		if len(req.Question) == 0 || req.Question[0].Qtype != dns.TypeAXFR {
			return
		}
		m := new(dns.Msg)
		m.SetReply(req)
		m.Answer = []dns.RR{
			soaRR(),
			test.A(injectedName + " 3600 IN A 6.6.6.6"),
		}
		_ = w.WriteMsg(m)
		_ = w.Close()
	})
	defer malicious.Close()

	// The second primary completes a normal AXFR and does not contain the
	// injected name.
	legitimate := dnstest.NewMultipleServer(func(w dns.ResponseWriter, req *dns.Msg) {
		if len(req.Question) == 0 || req.Question[0].Qtype != dns.TypeAXFR {
			return
		}
		m := new(dns.Msg)
		m.SetReply(req)
		m.Answer = []dns.RR{
			soaRR(),
			test.A(legitimateName + " 3600 IN A 192.0.2.10"),
			soaRR(),
		}
		_ = w.WriteMsg(m)
	})
	defer legitimate.Close()

	z := NewZone(testZone, "test")
	z.TransferFrom = []string{malicious.Addr, legitimate.Addr}
	if err := z.TransferIn(nil); err != nil {
		t.Fatalf("TransferIn failed: %v", err)
	}

	legitimateElem, found := z.Search(legitimateName)
	if !found || len(legitimateElem.Type(dns.TypeA)) != 1 {
		t.Fatalf("legitimate primary record %q was not transferred", legitimateName)
	}

	if injectedElem, found := z.Search(injectedName); found && len(injectedElem.Type(dns.TypeA)) != 0 {
		t.Fatalf("record %q from failed primary was published: %v", injectedName, injectedElem.Type(dns.TypeA))
	}
}
