package request

import (
	"fmt"
	"net"
	"testing"

	"github.com/coredns/coredns/plugin/test"

	"github.com/miekg/dns"
)

func TestRequestDo(t *testing.T) {
	st := testRequest()

	st.Do()
	if !st.do {
		t.Errorf("Expected st.do to be set")
	}
}

func TestRequestRemote(t *testing.T) {
	st := testRequest()
	if st.IP() != "10.240.0.1" {
		t.Errorf("Wrong IP from request")
	}
	p := st.Port()
	if p == "" {
		t.Errorf("Failed to get Port from request")
	}
	if p != "40212" {
		t.Errorf("Wrong port from request")
	}
}

// TestRequestLocal tests LocalIP and LocalPort methods
func TestRequestLocal(t *testing.T) {
	st := testRequest()
	if st.LocalIP() != "127.0.0.1" {
		t.Errorf("Wrong LocalIP from request, got %s", st.LocalIP())
	}
	p := st.LocalPort()
	if p == "" {
		t.Errorf("Failed to get LocalPort from request")
	}
	if p != "53" {
		t.Errorf("Wrong LocalPort from request, got %s", p)
	}
}

// TestRequestAddrs tests RemoteAddr and LocalAddr methods
func TestRequestAddrs(t *testing.T) {
	st := testRequest()
	remote := st.RemoteAddr()
	if remote != "10.240.0.1:40212" {
		t.Errorf("Wrong RemoteAddr from request, got %s", remote)
	}
	local := st.LocalAddr()
	if local != "127.0.0.1:53" {
		t.Errorf("Wrong LocalAddr from request, got %s", local)
	}
}

// TestRequestProto tests Proto and Family methods together
func TestRequestProto(t *testing.T) {
	st := testRequest()
	proto := st.Proto()
	if proto != "udp" {
		t.Errorf("Expected proto to be udp, got %s", proto)
	}
	family := st.Family()
	if family != 1 {
		t.Errorf("Expected family to be 1 (IPv4), got %d", family)
	}
}

// unwrapAddrWriter is a ResponseWriter whose RemoteAddr wraps a real transport
// address behind Unwrap(), mirroring the proxyproto TLV address.
type unwrapAddrWriter struct {
	test.ResponseWriter
	addr net.Addr
}

func (w *unwrapAddrWriter) RemoteAddr() net.Addr { return w.addr }

// wrappedAddr implements net.Addr + Unwrap() net.Addr.
type wrappedAddr struct{ inner net.Addr }

func (a wrappedAddr) Network() string  { return a.inner.Network() }
func (a wrappedAddr) String() string   { return a.inner.String() }
func (a wrappedAddr) Unwrap() net.Addr { return a.inner }

// TestRequestProtoFamilyUnwrap ensures a RemoteAddr that wraps a real transport
// address (via Unwrap) is still classified by its underlying type, so a TCP
// connection is not misread as UDP (which would impose the 512-byte limit).
func TestRequestProtoFamilyUnwrap(t *testing.T) {
	tcp4 := &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 1234}
	w := &unwrapAddrWriter{addr: wrappedAddr{inner: tcp4}}
	m := new(dns.Msg)
	m.SetQuestion("example.com.", dns.TypeA)
	req := Request{W: w, Req: m}

	if got := req.Proto(); got != "tcp" {
		t.Errorf("Proto() = %q, want tcp (wrapped TCP addr misclassified)", got)
	}
	if got := req.Family(); got != 1 {
		t.Errorf("Family() = %d, want 1 (IPv4)", got)
	}
}

// TestRequestScrubTCPWrappedAddr is the P1 regression: a large reply over a
// connection whose RemoteAddr wraps a TCP address (as the proxyproto TLV
// address does) must NOT be truncated — the wrapped addr must still classify as
// TCP, not fall through to the UDP 512-byte limit. A UDP-wrapped addr still
// truncates, proving the transport is honored rather than bypassed.
func TestRequestScrubTCPWrappedAddr(t *testing.T) {
	largeReply := func(m *dns.Msg) *dns.Msg {
		reply := new(dns.Msg)
		reply.SetReply(m)
		for i := 1; i < 200; i++ {
			reply.Answer = append(reply.Answer, test.SRV(
				fmt.Sprintf("large.example.com. 10 IN SRV 0 0 80 10-0-0-%d.default.pod.k8s.example.com.", i)))
		}
		return reply
	}

	tcp := &net.TCPAddr{IP: net.ParseIP("10.240.0.1"), Port: 40212}
	udp := &net.UDPAddr{IP: net.ParseIP("10.240.0.1"), Port: 40212}

	tests := []struct {
		name          string
		w             dns.ResponseWriter
		wantTruncated bool
	}{
		{"plain tcp", &test.ResponseWriter{TCP: true}, false},
		{"tlv-wrapped tcp", &unwrapAddrWriter{addr: wrappedAddr{inner: tcp}}, false},
		{"tlv-wrapped udp", &unwrapAddrWriter{addr: wrappedAddr{inner: udp}}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := new(dns.Msg)
			m.SetQuestion("large.example.com.", dns.TypeSRV)
			req := Request{W: tc.w, Req: m}

			reply := largeReply(m)
			req.Scrub(reply)

			if reply.Truncated != tc.wantTruncated {
				t.Errorf("Truncated = %v, want %v", reply.Truncated, tc.wantTruncated)
			}
			if !tc.wantTruncated && len(reply.Answer) != 199 {
				t.Errorf("TCP reply lost answers: got %d, want 199 (unexpected truncation)", len(reply.Answer))
			}
		})
	}
}

// TestRequestSizeAndDo tests the SizeAndDo method
func TestRequestSizeAndDo(t *testing.T) {
	st := testRequest()
	m := new(dns.Msg)

	// Test with no OPT in the response
	modified := st.SizeAndDo(m)
	if !modified {
		t.Errorf("Expected SizeAndDo to return true")
	}
	if m.IsEdns0() == nil {
		t.Errorf("Expected OPT record to be added to response")
	}

	// Test with existing OPT in the response
	m = new(dns.Msg)
	opt := new(dns.OPT)
	opt.Hdr.Name = "."
	opt.Hdr.Rrtype = dns.TypeOPT
	opt.SetUDPSize(2048)
	m.Extra = append(m.Extra, opt)

	modified = st.SizeAndDo(m)
	if !modified {
		t.Errorf("Expected SizeAndDo to return true")
	}
	if m.IsEdns0() == nil {
		t.Errorf("Expected OPT record to remain in response")
	}
	if m.IsEdns0().UDPSize() != 4096 {
		t.Errorf("Expected UDP size to be updated to 4096, got %d", m.IsEdns0().UDPSize())
	}
}

func TestRequestSizeAndDoDoesNotEchoEDNSOptions(t *testing.T) {
	st := testRequest()
	requestOPT := st.Req.IsEdns0()
	requestOPT.Option = []dns.EDNS0{
		&dns.EDNS0_NSID{Code: dns.EDNS0NSID, Nsid: "request-nsid"},
		&dns.EDNS0_EXPIRE{Code: dns.EDNS0EXPIRE, Expire: 60},
		&dns.EDNS0_COOKIE{Code: dns.EDNS0COOKIE, Cookie: "abcdef0123456789"},
		&dns.EDNS0_TCP_KEEPALIVE{Code: dns.EDNS0TCPKEEPALIVE, Timeout: 10},
		&dns.EDNS0_PADDING{Padding: []byte{0, 0, 0, 0}},
	}

	response := new(dns.Msg)
	if !st.SizeAndDo(response) {
		t.Fatal("Expected SizeAndDo to add an OPT record")
	}
	responseOPT := response.IsEdns0()
	if responseOPT == nil {
		t.Fatal("Expected response to contain an OPT record")
	}
	if len(responseOPT.Option) != 0 {
		t.Errorf("Expected request EDNS options to be ignored, got %v", responseOPT.Option)
	}
}

// TestRequestNewWithQuestion tests the NewWithQuestion method
func TestRequestNewWithQuestion(t *testing.T) {
	st := testRequest()
	newReq := st.NewWithQuestion("example.org.", dns.TypeMX)

	if newReq.Name() != "example.org." {
		t.Errorf("Expected new request name to be example.org., got %s", newReq.Name())
	}
	if newReq.QType() != dns.TypeMX {
		t.Errorf("Expected new request type to be MX, got %d", newReq.QType())
	}

	// Original request should be unchanged
	if st.Name() != "example.com." {
		t.Errorf("Expected original request to be unchanged, got %s", st.Name())
	}
	if st.QType() != dns.TypeA {
		t.Errorf("Expected original request type to remain A, got %d", st.QType())
	}
}

func TestRequestMalformed(t *testing.T) {
	m := new(dns.Msg)
	st := Request{Req: m}

	if x := st.QType(); x != 0 {
		t.Errorf("Expected 0 Qtype, got %d", x)
	}

	if x := st.QClass(); x != 0 {
		t.Errorf("Expected 0 QClass, got %d", x)
	}

	if x := st.QName(); x != "." {
		t.Errorf("Expected . Qname, got %s", x)
	}

	if x := st.Name(); x != "." {
		t.Errorf("Expected . Name, got %s", x)
	}

	if x := st.Type(); x != "" {
		t.Errorf("Expected empty Type, got %s", x)
	}

	if x := st.Class(); x != "" {
		t.Errorf("Expected empty Class, got %s", x)
	}
}

func TestRequestScrubAnswer(t *testing.T) {
	m := new(dns.Msg)
	m.SetQuestion("large.example.com.", dns.TypeSRV)
	req := Request{W: &test.ResponseWriter{}, Req: m}

	reply := new(dns.Msg)
	reply.SetReply(m)
	for i := 1; i < 200; i++ {
		reply.Answer = append(reply.Answer, test.SRV(
			fmt.Sprintf("large.example.com. 10 IN SRV 0 0 80 10-0-0-%d.default.pod.k8s.example.com.", i)))
	}

	req.Scrub(reply)
	if want, got := req.Size(), reply.Len(); want < got {
		t.Errorf("Want scrub to reduce message length below %d bytes, got %d bytes", want, got)
	}
	if !reply.Truncated {
		t.Errorf("Want scrub to set truncated bit")
	}
}

func TestRequestScrubExtra(t *testing.T) {
	m := new(dns.Msg)
	m.SetQuestion("large.example.com.", dns.TypeSRV)
	req := Request{W: &test.ResponseWriter{}, Req: m}

	reply := new(dns.Msg)
	reply.SetReply(m)
	for i := 1; i < 200; i++ {
		reply.Extra = append(reply.Extra, test.SRV(
			fmt.Sprintf("large.example.com. 10 IN SRV 0 0 80 10-0-0-%d.default.pod.k8s.example.com.", i)))
	}

	req.Scrub(reply)
	if want, got := req.Size(), reply.Len(); want < got {
		t.Errorf("Want scrub to reduce message length below %d bytes, got %d bytes", want, got)
	}
	if !reply.Truncated {
		t.Errorf("Want scrub to set truncated bit")
	}
}

func TestRequestScrubExtraEdns0(t *testing.T) {
	m := new(dns.Msg)
	m.SetQuestion("large.example.com.", dns.TypeSRV)
	m.SetEdns0(4096, true)
	req := Request{W: &test.ResponseWriter{}, Req: m}

	reply := new(dns.Msg)
	reply.SetReply(m)
	for i := 1; i < 200; i++ {
		reply.Extra = append(reply.Extra, test.SRV(
			fmt.Sprintf("large.example.com. 10 IN SRV 0 0 80 10-0-0-%d.default.pod.k8s.example.com.", i)))
	}

	req.Scrub(reply)
	if want, got := req.Size(), reply.Len(); want < got {
		t.Errorf("Want scrub to reduce message length below %d bytes, got %d bytes", want, got)
	}
	if !reply.Truncated {
		t.Errorf("Want scrub to set truncated bit")
	}
}

func TestRequestScrubExtraRegression(t *testing.T) {
	m := new(dns.Msg)
	m.SetQuestion("large.example.com.", dns.TypeSRV)
	m.SetEdns0(2048, true)
	req := Request{W: &test.ResponseWriter{}, Req: m}

	reply := new(dns.Msg)
	reply.SetReply(m)
	for i := 1; i < 33; i++ {
		reply.Answer = append(reply.Answer, test.SRV(
			fmt.Sprintf("large.example.com. 10 IN SRV 0 0 80 10-0-0-%d.default.pod.k8s.example.com.", i)))
	}
	for i := 1; i < 33; i++ {
		reply.Extra = append(reply.Extra, test.A(
			fmt.Sprintf("10-0-0-%d.default.pod.k8s.example.com. 10 IN A 10.0.0.%d", i, i)))
	}

	reply = req.Scrub(reply)
	if want, got := req.Size(), reply.Len(); want < got {
		t.Errorf("Want scrub to reduce message length below %d bytes, got %d bytes", want, got)
	}
	if !reply.Truncated {
		t.Errorf("Want scrub to set truncated bit")
	}
}

func TestTruncation(t *testing.T) {
	for bufsize := 1024; bufsize <= 4096; bufsize += 12 {
		m := new(dns.Msg)
		m.SetQuestion("http.service.tcp.srv.k8s.example.org", dns.TypeSRV)
		m.SetEdns0(uint16(bufsize), true)
		req := Request{W: &test.ResponseWriter{}, Req: m}

		reply := new(dns.Msg)
		reply.SetReply(m)

		for i := range 61 {
			reply.Answer = append(reply.Answer, test.SRV(fmt.Sprintf("http.service.tcp.srv.k8s.example.org. 5 IN SRV 0 0 80 10-144-230-%d.default.pod.k8s.example.org.", i)))
		}

		for i := range 5 {
			reply.Extra = append(reply.Extra, test.A(fmt.Sprintf("ip-10-10-52-5%d.subdomain.example.org. 5 IN A 10.10.52.5%d", i, i)))
		}

		for i := range 5 {
			reply.Ns = append(reply.Ns, test.NS(fmt.Sprintf("srv.subdomain.example.org. 5 IN NS ip-10-10-33-6%d.subdomain.example.org.", i)))
		}

		req.Scrub(reply)
		want, got := req.Size(), reply.Len()
		if want < got {
			t.Fatalf("Want scrub to reduce message length below %d bytes, got %d bytes", want, got)
		}
	}
}

func TestRequestScrubAnswerExact(t *testing.T) {
	m := new(dns.Msg)
	m.SetQuestion("large.example.com.", dns.TypeSRV)
	m.SetEdns0(867, false) // Bit fiddly, but this hits the rl == size break clause in Scrub, 52 RRs should remain.
	req := Request{W: &test.ResponseWriter{}, Req: m}

	reply := new(dns.Msg)
	reply.SetReply(m)
	for i := 1; i < 200; i++ {
		reply.Answer = append(reply.Answer, test.A(fmt.Sprintf("large.example.com. 10 IN A 127.0.0.%d", i)))
	}

	req.Scrub(reply)
	if want, got := req.Size(), reply.Len(); want < got {
		t.Errorf("Want scrub to reduce message length below %d bytes, got %d bytes", want, got)
	}
}

func cnameChainReply(qname string, hops int) (*dns.Msg, *dns.Msg) {
	const suffix = "service.us-south-central.example.com."
	req := new(dns.Msg)
	req.SetQuestion(qname, dns.TypeA)

	reply := new(dns.Msg)
	reply.SetReply(req)
	owner := qname
	for i := 1; i <= hops; i++ {
		target := fmt.Sprintf("hop-%d.%s", i, suffix)
		reply.Answer = append(reply.Answer, &dns.CNAME{
			Hdr:    dns.RR_Header{Name: owner, Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: 60},
			Target: target,
		})
		owner = target
	}
	reply.Answer = append(reply.Answer, &dns.A{
		Hdr: dns.RR_Header{Name: owner, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
		A:   net.IPv4(10, 20, 30, 40),
	})
	return req, reply
}

func TestRequestScrubTCPCompress(t *testing.T) {
	const qname = "hop-0.service.us-south-central.example.com."

	t.Run("cname chain compresses below musl 768-byte buffer", func(t *testing.T) {
		m, reply := cnameChainReply(qname, 8)
		uncompressedWire, err := reply.Pack()
		if err != nil {
			t.Fatalf("Pack uncompressed reply: %v", err)
		}
		if len(uncompressedWire) <= 768 {
			t.Fatalf("test setup error: expected uncompressed wire size > 768, got %d", len(uncompressedWire))
		}

		req := Request{W: &test.ResponseWriter{TCP: true}, Req: m}
		got := req.Scrub(reply)
		if got != reply {
			t.Fatalf("Scrub returned unexpected message pointer")
		}
		if !reply.Compress {
			t.Fatalf("expected reply.Compress = true for TCP response")
		}
		if reply.Truncated {
			t.Errorf("expected reply.Truncated = false for TCP CNAME chain")
		}
		if len(reply.Answer) != 9 {
			t.Errorf("expected all 9 answer RRs preserved, got %d", len(reply.Answer))
		}

		wire, err := reply.Pack()
		if err != nil {
			t.Fatalf("Pack compressed reply: %v", err)
		}
		if len(wire) >= 768 {
			t.Errorf("expected compressed TCP wire size < 768 bytes, got %d (uncompressed %d)", len(wire), len(uncompressedWire))
		}
		if len(wire) >= len(uncompressedWire) {
			t.Errorf("expected compression to shrink wire size: compressed=%d uncompressed=%d", len(wire), len(uncompressedWire))
		}

		var unpacked dns.Msg
		if err := unpacked.Unpack(wire); err != nil {
			t.Fatalf("Unpack compressed reply: %v", err)
		}
		if len(unpacked.Answer) != len(reply.Answer) {
			t.Fatalf("unpacked answer count = %d, want %d", len(unpacked.Answer), len(reply.Answer))
		}
		aRec, ok := unpacked.Answer[len(unpacked.Answer)-1].(*dns.A)
		if !ok || !aRec.A.Equal(net.IPv4(10, 20, 30, 40)) {
			t.Errorf("unexpected final A record after unpack: %v", unpacked.Answer[len(unpacked.Answer)-1])
		}
	})

	t.Run("wrapped and ipv6 tcp addresses compress", func(t *testing.T) {
		writers := []struct {
			name string
			w    dns.ResponseWriter
		}{
			{"wrapped ipv4 tcp", &unwrapAddrWriter{addr: wrappedAddr{inner: &net.TCPAddr{IP: net.ParseIP("10.240.0.1"), Port: 40212}}}},
			{"plain ipv6 tcp", &test.ResponseWriter6{ResponseWriter: test.ResponseWriter{TCP: true}}},
			{"wrapped ipv6 tcp", &unwrapAddrWriter{addr: wrappedAddr{inner: &net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 40212}}}},
		}
		for _, tc := range writers {
			t.Run(tc.name, func(t *testing.T) {
				m, reply := cnameChainReply(qname, 8)
				uncompressedLen := reply.Len()
				req := Request{W: tc.w, Req: m}
				req.Scrub(reply)
				if !reply.Compress {
					t.Fatalf("expected reply.Compress = true for %s", tc.name)
				}
				if reply.Truncated {
					t.Errorf("expected reply.Truncated = false for %s", tc.name)
				}
				if gotLen := reply.Len(); gotLen >= 768 || gotLen >= uncompressedLen {
					t.Errorf("expected compressed length < 768 and < %d, got %d", uncompressedLen, gotLen)
				}
			})
		}
	})

	t.Run("small tcp reply enables compression", func(t *testing.T) {
		m := new(dns.Msg)
		m.SetQuestion("example.com.", dns.TypeA)
		reply := new(dns.Msg)
		reply.SetReply(m)
		reply.Answer = append(reply.Answer, test.A("example.com. 10 IN A 10.0.0.1"))

		uncompressedWire, err := reply.Pack()
		if err != nil {
			t.Fatalf("Pack uncompressed reply: %v", err)
		}

		req := Request{W: &test.ResponseWriter{TCP: true}, Req: m}
		req.Scrub(reply)
		if !reply.Compress {
			t.Fatalf("expected reply.Compress = true for small TCP reply")
		}
		if reply.Truncated {
			t.Errorf("expected reply.Truncated = false")
		}
		wire, err := reply.Pack()
		if err != nil {
			t.Fatalf("Pack compressed reply: %v", err)
		}
		if len(wire) >= len(uncompressedWire) {
			t.Errorf("expected compressed wire size < %d, got %d", len(uncompressedWire), len(wire))
		}
	})

	t.Run("already compressed tcp reply stays compressed", func(t *testing.T) {
		m, reply := cnameChainReply(qname, 4)
		reply.Compress = true

		req := Request{W: &test.ResponseWriter{TCP: true}, Req: m}
		req.Scrub(reply)
		if !reply.Compress {
			t.Fatalf("expected reply.Compress to remain true on TCP reply")
		}
		if reply.Truncated {
			t.Errorf("expected reply.Truncated = false")
		}
	})

	t.Run("tcp reply exceeding MaxMsgSize uncompressed fits when compressed", func(t *testing.T) {
		m := new(dns.Msg)
		m.SetQuestion("large.subdomain.k8s.example.com.", dns.TypeA)
		reply := new(dns.Msg)
		reply.SetReply(m)
		const count = 1500
		for i := range count {
			reply.Answer = append(reply.Answer, &dns.A{
				Hdr: dns.RR_Header{Name: "large.subdomain.k8s.example.com.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 10},
				A:   net.IPv4(10, byte(i>>8), byte(i&0xff), 1),
			})
		}
		if uncompressedLen := reply.Len(); uncompressedLen <= dns.MaxMsgSize {
			t.Fatalf("test setup error: expected uncompressed length > %d, got %d", dns.MaxMsgSize, uncompressedLen)
		}

		req := Request{W: &test.ResponseWriter{TCP: true}, Req: m}
		req.Scrub(reply)
		if !reply.Compress {
			t.Fatalf("expected reply.Compress = true")
		}
		if reply.Truncated {
			t.Errorf("expected reply.Truncated = false when compressed reply fits in MaxMsgSize")
		}
		if len(reply.Answer) != count {
			t.Errorf("expected all %d answers preserved, got %d", count, len(reply.Answer))
		}
		wire, err := reply.Pack()
		if err != nil {
			t.Fatalf("Pack compressed reply: %v", err)
		}
		if len(wire) > dns.MaxMsgSize {
			t.Errorf("expected wire size <= %d, got %d", dns.MaxMsgSize, len(wire))
		}
	})

	t.Run("tcp reply exceeding MaxMsgSize even compressed truncates", func(t *testing.T) {
		m := new(dns.Msg)
		m.SetQuestion("large.subdomain.k8s.example.com.", dns.TypeA)
		reply := new(dns.Msg)
		reply.SetReply(m)
		for i := range 5000 {
			reply.Answer = append(reply.Answer, &dns.A{
				Hdr: dns.RR_Header{Name: "large.subdomain.k8s.example.com.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 10},
				A:   net.IPv4(10, byte(i>>8), byte(i&0xff), 1),
			})
		}

		req := Request{W: &test.ResponseWriter{TCP: true}, Req: m}
		req.Scrub(reply)
		if !reply.Compress {
			t.Fatalf("expected reply.Compress = true")
		}
		if !reply.Truncated {
			t.Errorf("expected reply.Truncated = true when even compressed size exceeds MaxMsgSize")
		}
		wire, err := reply.Pack()
		if err != nil {
			t.Fatalf("Pack truncated TCP reply: %v", err)
		}
		if len(wire) > dns.MaxMsgSize {
			t.Errorf("expected wire size <= %d, got %d", dns.MaxMsgSize, len(wire))
		}
	})

	t.Run("nil reply returns nil", func(t *testing.T) {
		m := new(dns.Msg)
		m.SetQuestion("example.com.", dns.TypeA)
		req := Request{W: &test.ResponseWriter{TCP: true}, Req: m}
		if got := req.Scrub(nil); got != nil {
			t.Fatalf("expected nil reply, got %v", got)
		}
	})
}

func TestRequestScrubUDPCompressionUnchanged(t *testing.T) {
	const qname = "hop-0.service.us-south-central.example.com."

	t.Run("small udp reply stays uncompressed", func(t *testing.T) {
		m := new(dns.Msg)
		m.SetQuestion("example.com.", dns.TypeA)
		reply := new(dns.Msg)
		reply.SetReply(m)
		reply.Answer = append(reply.Answer, test.A("example.com. 10 IN A 10.0.0.1"))

		req := Request{W: &test.ResponseWriter{}, Req: m}
		req.Scrub(reply)
		if reply.Compress {
			t.Errorf("expected small UDP reply to stay uncompressed")
		}
		if reply.Truncated {
			t.Errorf("expected small UDP reply not to be truncated")
		}
	})

	t.Run("udp edns0 ipv4 below 1480 stays uncompressed", func(t *testing.T) {
		m, reply := cnameChainReply(qname, 8)
		m.SetEdns0(4096, false)
		if reply.Len() >= 1480 {
			t.Fatalf("test setup error: expected uncompressed length < 1480, got %d", reply.Len())
		}

		req := Request{W: &test.ResponseWriter{}, Req: m}
		req.Scrub(reply)
		if reply.Compress {
			t.Errorf("expected IPv4 UDP EDNS0 reply < 1480 bytes to stay uncompressed")
		}
		if reply.Truncated {
			t.Errorf("expected reply not to be truncated")
		}
	})

	t.Run("udp edns0 ipv4 above 1480 compresses without truncation", func(t *testing.T) {
		m, reply := cnameChainReply(qname, 16)
		m.SetEdns0(4096, false)
		if l := reply.Len(); l <= 1480 || l > 4096 {
			t.Fatalf("test setup error: expected uncompressed length in (1480, 4096], got %d", l)
		}

		req := Request{W: &test.ResponseWriter{}, Req: m}
		req.Scrub(reply)
		if !reply.Compress {
			t.Errorf("expected IPv4 UDP EDNS0 reply > 1480 bytes to be compressed")
		}
		if reply.Truncated {
			t.Errorf("expected reply not to be truncated")
		}
	})

	t.Run("udp edns0 ipv6 above 1220 compresses without truncation", func(t *testing.T) {
		m, reply := cnameChainReply(qname, 13)
		m.SetEdns0(4096, false)
		if l := reply.Len(); l <= 1220 || l > 1480 {
			t.Fatalf("test setup error: expected uncompressed length in (1220, 1480], got %d", l)
		}

		req := Request{W: &test.ResponseWriter6{}, Req: m}
		req.Scrub(reply)
		if !reply.Compress {
			t.Errorf("expected IPv6 UDP EDNS0 reply > 1220 bytes to be compressed")
		}
		if reply.Truncated {
			t.Errorf("expected reply not to be truncated")
		}
	})

	t.Run("udp without edns0 above 512 compresses to fit without truncation", func(t *testing.T) {
		m, reply := cnameChainReply(qname, 8)
		if reply.Len() <= dns.MinMsgSize {
			t.Fatalf("test setup error: expected uncompressed length > %d, got %d", dns.MinMsgSize, reply.Len())
		}

		req := Request{W: &test.ResponseWriter{}, Req: m}
		req.Scrub(reply)
		if !reply.Compress {
			t.Errorf("expected UDP reply > 512 bytes to be compressed")
		}
		if reply.Truncated {
			t.Errorf("expected compressed UDP reply fitting in 512 bytes not to be truncated")
		}
		wire, err := reply.Pack()
		if err != nil {
			t.Fatalf("Pack compressed UDP reply: %v", err)
		}
		if len(wire) > dns.MinMsgSize {
			t.Errorf("expected compressed UDP wire size <= %d, got %d", dns.MinMsgSize, len(wire))
		}
	})

	t.Run("udp exceeding buffer size even after compression sets TC", func(t *testing.T) {
		m := new(dns.Msg)
		m.SetQuestion("large.example.com.", dns.TypeA)
		reply := new(dns.Msg)
		reply.SetReply(m)
		for i := range 100 {
			reply.Answer = append(reply.Answer, test.A(fmt.Sprintf("large.example.com. 10 IN A 10.0.0.%d", i+1)))
		}

		req := Request{W: &test.ResponseWriter{}, Req: m}
		req.Scrub(reply)
		if !reply.Compress {
			t.Errorf("expected truncated UDP reply to be compressed")
		}
		if !reply.Truncated {
			t.Errorf("expected reply.Truncated = true")
		}
		wire, err := reply.Pack()
		if err != nil {
			t.Fatalf("Pack truncated UDP reply: %v", err)
		}
		if len(wire) > dns.MinMsgSize {
			t.Errorf("expected wire size <= %d, got %d", dns.MinMsgSize, len(wire))
		}
	})
}

func TestRequestMatch(t *testing.T) {
	st := testRequest()
	reply := new(dns.Msg)
	reply.Response = true

	reply.SetQuestion("example.com.", dns.TypeMX)
	if b := st.Match(reply); b {
		t.Errorf("Failed to match %s %d, got %t, expected %t", "example.com.", dns.TypeMX, b, false)
	}

	reply.SetQuestion("example.com.", dns.TypeA)
	if b := st.Match(reply); !b {
		t.Errorf("Failed to match %s %d, got %t, expected %t", "example.com.", dns.TypeA, b, true)
	}

	reply.Question[0].Qclass = dns.ClassCHAOS
	if b := st.Match(reply); b {
		t.Errorf("Matched response class %d with request class %d", reply.Question[0].Qclass, st.QClass())
	}

	reply.SetQuestion("example.org.", dns.TypeA)
	if b := st.Match(reply); b {
		t.Errorf("Failed to match %s %d, got %t, expected %t", "example.org.", dns.TypeA, b, false)
	}
}

func BenchmarkRequestDo(b *testing.B) {
	st := testRequest()

	for b.Loop() {
		st.Do()
	}
}

func BenchmarkRequestSize(b *testing.B) {
	st := testRequest()

	for b.Loop() {
		st.Size()
	}
}

func BenchmarkRequestScrub(b *testing.B) {
	st := testRequest()

	reply := new(dns.Msg)
	reply.SetReply(st.Req)
	for i := 1; i < 33; i++ {
		reply.Answer = append(reply.Answer, test.SRV(
			fmt.Sprintf("large.example.com. 10 IN SRV 0 0 80 10-0-0-%d.default.pod.k8s.example.com.", i)))
	}
	for i := 1; i < 33; i++ {
		reply.Extra = append(reply.Extra, test.A(
			fmt.Sprintf("10-0-0-%d.default.pod.k8s.example.com. 10 IN A 10.0.0.%d", i, i)))
	}

	for b.Loop() {
		st.Scrub(reply.Copy())
	}
}

func testRequest() Request {
	m := new(dns.Msg)
	m.SetQuestion("example.com.", dns.TypeA)
	m.SetEdns0(4096, true)
	return Request{W: &test.ResponseWriter{}, Req: m}
}

func TestRequestClear(t *testing.T) {
	st := testRequest()
	if st.IP() != "10.240.0.1" {
		t.Errorf("Wrong IP from request")
	}
	p := st.Port()
	if p == "" {
		t.Errorf("Failed to get Port from request")
	}
	st.Clear()
	if st.ip != "" {
		t.Errorf("Expected st.ip to be cleared after Clear")
	}

	if st.port != "" {
		t.Errorf("Expected st.port to be cleared after Clear")
	}
}

func BenchmarkRequestIP(b *testing.B) {
	st := testRequest()
	b.ReportAllocs()

	for b.Loop() {
		st.Clear()
		_ = st.IP()
	}
}

func BenchmarkRequestPort(b *testing.B) {
	st := testRequest()
	b.ReportAllocs()

	for b.Loop() {
		st.Clear()
		_ = st.Port()
	}
}

// addrResponseWriter serves a fixed pair of addresses so IP, LocalIP, Port and
// LocalPort can be exercised against address shapes test.ResponseWriter does
// not build, such as a nil, Unix or custom address, on either side.
type addrResponseWriter struct {
	test.ResponseWriter
	remote, local net.Addr
}

func (w *addrResponseWriter) RemoteAddr() net.Addr { return w.remote }
func (w *addrResponseWriter) LocalAddr() net.Addr  { return w.local }

// customAddr is a net.Addr of a type the fast paths do not know.
type customAddr string

func (a customAddr) Network() string { return "custom" }
func (a customAddr) String() string  { return string(a) }

// TestRequestIPPortMatchSplitHostPort checks that IP, LocalIP, Port and
// LocalPort return what splitting addr.String() with net.SplitHostPort returns,
// including its fallbacks when that fails. A zone belongs to the host, and an
// address carrying no IP has an empty host rather than "<nil>".
func TestRequestIPPortMatchSplitHostPort(t *testing.T) {
	addrs := []net.Addr{
		&net.UDPAddr{IP: net.ParseIP("10.240.0.1"), Port: 40212},
		&net.TCPAddr{IP: net.ParseIP("10.240.0.1"), Port: 40212},
		&net.UDPAddr{IP: net.IPv4(10, 240, 0, 1).To4(), Port: 40212},
		&net.UDPAddr{IP: net.ParseIP("::ffff:10.240.0.1"), Port: 40212},
		&net.UDPAddr{IP: net.ParseIP("::1"), Port: 53},
		&net.TCPAddr{IP: net.ParseIP("::1"), Port: 53},
		&net.UDPAddr{IP: net.ParseIP("fe80::1"), Port: 53, Zone: "eth0"},
		&net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 53, Zone: "eth0"},
		&net.UDPAddr{IP: net.ParseIP("10.240.0.1"), Port: 0},
		&net.UDPAddr{Port: 53},
		&net.TCPAddr{Port: 53},
		&net.UDPAddr{Port: 53, Zone: "eth0"},
		&net.UDPAddr{IP: net.ParseIP("fe80::1"), Port: 53, Zone: "eth]0"},
		&net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 53, Zone: "eth[0"},
		&net.UDPAddr{IP: net.ParseIP("10.240.0.1"), Port: 53, Zone: "eth]0"},
		&net.UDPAddr{IP: net.IP{1, 2, 3}, Port: 53},
		(*net.UDPAddr)(nil),
		(*net.TCPAddr)(nil),
		&net.UnixAddr{Name: "/run/coredns.sock", Net: "unix"},
		customAddr("192.0.2.1:8053"),
		customAddr("[2001:db8::1]:443"),
		customAddr("no-port"),
		wrappedAddr{inner: &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 1234}},
	}

	// other is set on the opposite side, so that reading the remote address
	// where the local one is wanted, or the reverse, is caught.
	other := &net.UDPAddr{IP: net.ParseIP("192.0.2.53"), Port: 5353}

	for _, addr := range addrs {
		wantHost, wantPort, err := net.SplitHostPort(addr.String())
		if err != nil {
			wantHost, wantPort = addr.String(), "0"
		}

		remote := Request{W: &addrResponseWriter{remote: addr, local: other}, Req: new(dns.Msg)}
		if got := remote.IP(); got != wantHost {
			t.Errorf("%#v: IP() = %q, expected %q", addr, got, wantHost)
		}
		if got := remote.Port(); got != wantPort {
			t.Errorf("%#v: Port() = %q, expected %q", addr, got, wantPort)
		}

		local := Request{W: &addrResponseWriter{remote: other, local: addr}, Req: new(dns.Msg)}
		if got := local.LocalIP(); got != wantHost {
			t.Errorf("%#v: LocalIP() = %q, expected %q", addr, got, wantHost)
		}
		if got := local.LocalPort(); got != wantPort {
			t.Errorf("%#v: LocalPort() = %q, expected %q", addr, got, wantPort)
		}
	}
}
