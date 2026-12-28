package file

import (
	"errors"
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

// A transfer that is given up halfway must not keep its connection open.
func TestTransferInClosesRejectedTransfer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to listen: %s", err)
	}
	defer ln.Close()

	primary := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			primary <- err
			return
		}
		defer conn.Close()

		co := &dns.Conn{Conn: conn}
		req, err := co.ReadMsg()
		if err != nil {
			primary <- err
			return
		}
		soa := test.SOA(testZone + " IN SOA bla. bla. 1 0 0 0 0")
		// The zone is rejected at the NSEC3PARAM, with more messages to come.
		nsec3param := &dns.NSEC3PARAM{Hdr: dns.RR_Header{Name: testZone, Rrtype: dns.TypeNSEC3PARAM, Class: dns.ClassINET}, Hash: dns.SHA1}
		for _, rrs := range [][]dns.RR{{soa, nsec3param}, {test.A("a." + testZone + " IN A 127.0.0.1")}, {test.A("b." + testZone + " IN A 127.0.0.1")}} {
			m := new(dns.Msg)
			m.SetReply(req)
			m.Answer = rrs
			if err := co.WriteMsg(m); err != nil {
				break // already closed by the secondary
			}
		}

		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, err = conn.Read(make([]byte, 1))
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			primary <- errors.New("connection is still open")
			return
		}
		primary <- nil
	}()

	z := NewZone(testZone, "stdin")
	z.TransferFrom = []string{ln.Addr().String()}
	if err := z.TransferIn(nil); err == nil {
		t.Error("Expected an error for a zone with NSEC3PARAM, got none")
	}
	if err := <-primary; err != nil {
		t.Errorf("Expected the secondary to close the connection, got: %s", err)
	}
}
