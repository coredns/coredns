package proxyproto

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	proxyproto "github.com/pires/go-proxyproto"
)

func udpAddr(host string, port int) *net.UDPAddr {
	return &net.UDPAddr{IP: net.ParseIP(host), Port: port}
}

// testHeader builds a minimal PPv2 header with the given source address.
func testHeader(src *net.UDPAddr) *proxyproto.Header {
	return &proxyproto.Header{
		Version:    2,
		SourceAddr: src,
	}
}

func TestSessionKey(t *testing.T) {
	addr := &net.UDPAddr{IP: net.ParseIP("10.0.0.1"), Port: 5000}
	got := sessionKey(addr)
	want := "udp://10.0.0.1:5000"
	if got != want {
		t.Fatalf("sessionKey = %q, want %q", got, want)
	}
}

func newTestPacketConn(ttl time.Duration, maxSessions int) *PacketConn {
	return &PacketConn{
		UDPSessionTrackingTTL:         ttl,
		UDPSessionTrackingMaxSessions: maxSessions,
	}
}

func TestStoreAndLookupSession(t *testing.T) {
	pc := newTestPacketConn(time.Second, 0)
	remote := udpAddr("10.0.0.1", 5000)
	src := udpAddr("192.168.1.1", 12345)

	pc.storeSession(remote, testHeader(src))

	got, ok := pc.lookupSession(remote)
	if !ok {
		t.Fatal("expected session to be found")
	}
	if got.SourceAddr.String() != src.String() {
		t.Fatalf("expected SourceAddr %s, got %s", src, got.SourceAddr)
	}
}

func TestLookupSessionMiss(t *testing.T) {
	pc := newTestPacketConn(time.Second, 0)
	_, ok := pc.lookupSession(udpAddr("10.0.0.1", 5000))
	if ok {
		t.Fatal("expected miss on empty cache")
	}
}

func TestLookupSessionExpired(t *testing.T) {
	pc := newTestPacketConn(50*time.Millisecond, 0)
	remote := udpAddr("10.0.0.1", 5000)
	src := udpAddr("192.168.1.1", 12345)

	pc.storeSession(remote, testHeader(src))
	time.Sleep(100 * time.Millisecond)

	_, ok := pc.lookupSession(remote)
	if ok {
		t.Fatal("expected expired entry to be missing")
	}
}

func TestLookupSessionRefreshesTTL(t *testing.T) {
	// Sleeps can overshoot by tens of milliseconds on loaded or Windows
	// runners, so use a TTL that leaves room for that and check the times
	// that actually passed.
	ttl := 500 * time.Millisecond
	pc := newTestPacketConn(ttl, 0)
	remote := udpAddr("10.0.0.1", 5000)
	src := udpAddr("192.168.1.1", 12345)

	stored := time.Now()
	pc.storeSession(remote, testHeader(src))

	// Wait past half the TTL, then look up (which should refresh).
	time.Sleep(ttl * 6 / 10)
	refreshed := time.Now()
	if refreshed.Sub(stored) >= ttl {
		t.Skip("sleep overshot the TTL; cannot check the refresh")
	}
	_, ok := pc.lookupSession(remote)
	if !ok {
		t.Fatal("expected session to be found before TTL")
	}

	// Wait until the original TTL has expired. The refresh from lookupSession
	// should keep the session alive.
	time.Sleep(time.Until(stored.Add(ttl * 12 / 10)))
	if time.Since(refreshed) >= ttl {
		t.Skip("sleep overshot the refreshed TTL; cannot check the refresh")
	}
	_, ok = pc.lookupSession(remote)
	if !ok {
		t.Fatal("expected session to survive after TTL refresh")
	}
}

func TestStoreSessionCustomMaxSessions(t *testing.T) {
	pc := newTestPacketConn(time.Second, 5)

	// Fill beyond custom cap.
	for i := range 10 {
		pc.storeSession(udpAddr("10.0.0.1", i), testHeader(udpAddr("1.1.1.1", i)))
	}

	if pc.sessionCache.Len() != 5 {
		t.Fatalf("expected cache capped at 5, got %d", pc.sessionCache.Len())
	}
}

func TestStoreSessionEvictsOldest(t *testing.T) {
	pc := newTestPacketConn(time.Minute, 2)
	r1 := udpAddr("10.0.0.1", 1)
	r2 := udpAddr("10.0.0.2", 2)
	r3 := udpAddr("10.0.0.3", 3)

	pc.storeSession(r1, testHeader(udpAddr("1.1.1.1", 1)))
	pc.storeSession(r2, testHeader(udpAddr("2.2.2.2", 2)))
	// Cache is full (cap=2). Storing r3 evicts r1.
	pc.storeSession(r3, testHeader(udpAddr("3.3.3.3", 3)))

	if _, ok := pc.lookupSession(r1); ok {
		t.Fatal("expected r1 to be evicted")
	}
	if _, ok := pc.lookupSession(r2); !ok {
		t.Fatal("expected r2 to be present")
	}
	if _, ok := pc.lookupSession(r3); !ok {
		t.Fatal("expected r3 to be present")
	}
}

func TestPacketConnLocalCommandUsesPeerAddress(t *testing.T) {
	payload := []byte{1, 2, 3, 4}
	packet := append([]byte{
		0x0d, 0x0a, 0x0d, 0x0a, 0x00, 0x0d, 0x0a, 0x51,
		0x55, 0x49, 0x54, 0x0a, // PPv2 signature
		0x20,       // version 2, LOCAL command
		0x12,       // UDPv4
		0x00, 0x0c, // address length
		192, 0, 2, 1,
		192, 0, 2, 53,
		0x30, 0x39,
		0x00, 0x35,
	}, payload...)
	peer := udpAddr("198.51.100.1", 53000)
	pc := &PacketConn{
		PacketConn: &singlePacketConn{},
		ConnPolicy: func(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) {
			return proxyproto.USE, nil
		},
		UDPSessionTrackingTTL: time.Minute,
	}

	n, addr, err := pc.readFrom(packet, peer)
	if err != nil {
		t.Fatal(err)
	}
	if addr.String() != peer.String() {
		t.Fatalf("LOCAL command changed peer address from %s to %s", peer, addr)
	}
	if !bytes.Equal(packet[:n], payload) {
		t.Fatalf("payload = %v, want %v", packet[:n], payload)
	}
	if _, ok := pc.lookupSession(peer); ok {
		t.Fatal("LOCAL command stored a spoofed UDP session")
	}
}

func TestPacketConnLocalCommandWithoutAddresses(t *testing.T) {
	payload := []byte{1, 2, 3, 4}
	// dnsdist sends this header in front of its health check queries.
	packet := append([]byte{
		0x0d, 0x0a, 0x0d, 0x0a, 0x00, 0x0d, 0x0a, 0x51,
		0x55, 0x49, 0x54, 0x0a, // PPv2 signature
		0x20,       // version 2, LOCAL command
		0x00,       // UNSPEC
		0x00, 0x00, // address length
	}, payload...)

	for _, policy := range []proxyproto.Policy{proxyproto.USE, proxyproto.IGNORE, proxyproto.REQUIRE} {
		peer := udpAddr("198.51.100.1", 53000)
		pc := &PacketConn{
			PacketConn: &singlePacketConn{},
			ConnPolicy: func(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) {
				return policy, nil
			},
			UDPSessionTrackingTTL: time.Minute,
		}

		p := append([]byte(nil), packet...)
		n, addr, err := pc.readFrom(p, peer)
		if err != nil {
			t.Fatalf("policy %v: %v", policy, err)
		}
		if addr.String() != peer.String() {
			t.Fatalf("policy %v: LOCAL command changed peer address from %s to %s", policy, peer, addr)
		}
		if !bytes.Equal(p[:n], payload) {
			t.Fatalf("policy %v: payload = %v, want %v", policy, p[:n], payload)
		}
		if _, ok := pc.lookupSession(peer); ok {
			t.Fatalf("policy %v: LOCAL command stored a UDP session", policy)
		}
	}
}

func TestPacketConnReadFromMalformedPPv2NonUDPDoesNotPanic(t *testing.T) {
	pc := &singlePacketConn{
		packet: []byte{
			0x0d, 0x0a, 0x0d, 0x0a, 0x00, 0x0d, 0x0a, 0x51,
			0x55, 0x49, 0x54, 0x0a, // PPv2 signature
			0x21,       // version 2, PROXY command
			0x11,       // TCPv4: invalid for UDP PacketConn
			0x00, 0x0c, // address length
			127, 0, 0, 1,
			127, 0, 0, 1,
			0x30, 0x39,
			0x00, 0x35,
		},
		addr: udpAddr("127.0.0.1", 12345),
	}

	ppc := &PacketConn{
		PacketConn: pc,
		ConnPolicy: func(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) {
			return proxyproto.USE, nil
		},
	}

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("ReadFrom panicked on malformed PPv2 non-UDP packet: %v", r)
		}
	}()

	buf := make([]byte, 512)
	_, _, err := ppc.ReadFrom(buf)
	if err != io.EOF {
		t.Fatalf("ReadFrom err = %v, want io.EOF after dropping malformed packet", err)
	}
}

type singlePacketConn struct {
	packet []byte
	addr   net.Addr
	read   bool
}

func (c *singlePacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	if c.read {
		return 0, nil, io.EOF
	}
	c.read = true
	copy(p, c.packet)
	return len(c.packet), c.addr, nil
}

func (c *singlePacketConn) WriteTo([]byte, net.Addr) (int, error) { return 0, nil }
func (c *singlePacketConn) Close() error                          { return nil }
func (c *singlePacketConn) LocalAddr() net.Addr                   { return udpAddr("127.0.0.1", 53) }
func (c *singlePacketConn) SetDeadline(time.Time) error           { return nil }
func (c *singlePacketConn) SetReadDeadline(time.Time) error       { return nil }
func (c *singlePacketConn) SetWriteDeadline(time.Time) error      { return nil }
