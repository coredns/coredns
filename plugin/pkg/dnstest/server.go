package dnstest

import (
	"fmt"
	"net"

	"github.com/coredns/coredns/plugin/pkg/reuseport"

	"github.com/miekg/dns"
)

// A Server is an DNS server listening on a system-chosen port on the local
// loopback interface, for use in end-to-end DNS tests.
type Server struct {
	Addr string // Address where the server listening.

	s1 *dns.Server // udp
	s2 *dns.Server // tcp
}

// ListenPair listens for TCP and UDP on host, on the same system-chosen port.
// An empty host listens on all addresses.
//
// A port that is free for one protocol can be in use or excluded for the
// other; Windows reserves ranges of ports per protocol. ListenPair retries
// with new ports, and alternates which protocol picks the port.
func ListenPair(host string) (net.Listener, net.PacketConn, error) {
	addr := net.JoinHostPort(host, "0")
	var err error
	for i := range 100 {
		var l net.Listener
		var p net.PacketConn
		if i%2 == 0 {
			if l, err = reuseport.Listen("tcp", addr); err != nil {
				continue
			}
			if p, err = net.ListenPacket("udp", l.Addr().String()); err == nil {
				return l, p, nil
			}
			l.Close()
		} else {
			if p, err = net.ListenPacket("udp", addr); err != nil {
				continue
			}
			if l, err = reuseport.Listen("tcp", p.LocalAddr().String()); err == nil {
				return l, p, nil
			}
			p.Close()
		}
	}
	return nil, nil, fmt.Errorf("no port free for both TCP and UDP: %w", err)
}

// NewServer starts and returns a new Server. The caller should call Close when
// finished, to shut it down.
func NewServer(f dns.HandlerFunc) *Server {
	dns.HandleFunc(".", f)

	ch1 := make(chan bool)
	ch2 := make(chan bool)

	s1 := &dns.Server{} // udp
	s2 := &dns.Server{} // tcp

	var err error
	s2.Listener, s1.PacketConn, err = ListenPair("")
	if err != nil {
		panic("dnstest.NewServer(): failed to create new server: " + err.Error())
	}

	s1.NotifyStartedFunc = func() { close(ch1) }
	s2.NotifyStartedFunc = func() { close(ch2) }
	go s1.ActivateAndServe()
	go s2.ActivateAndServe()

	<-ch1
	<-ch2

	return &Server{s1: s1, s2: s2, Addr: s2.Listener.Addr().String()}
}

// NewMultipleServer starts and returns a new Server(multiple). The caller should call Close when
// finished, to shut it down.
func NewMultipleServer(f dns.HandlerFunc) *Server {
	ch1 := make(chan bool)
	ch2 := make(chan bool)

	s1 := &dns.Server{
		Handler: f,
	} // udp
	s2 := &dns.Server{
		Handler: f,
	} // tcp

	var err error
	s2.Listener, s1.PacketConn, err = ListenPair("")
	if err != nil {
		panic("dnstest.NewServer(): failed to create new server: " + err.Error())
	}

	s1.NotifyStartedFunc = func() { close(ch1) }
	s2.NotifyStartedFunc = func() { close(ch2) }
	go s1.ActivateAndServe()
	go s2.ActivateAndServe()

	<-ch1
	<-ch2

	return &Server{s1: s1, s2: s2, Addr: s2.Listener.Addr().String()}
}

// Close shuts down the server.
func (s *Server) Close() {
	s.s1.Shutdown()
	s.s2.Shutdown()
}
