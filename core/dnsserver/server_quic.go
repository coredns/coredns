package dnsserver

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/coredns/coredns/plugin/metrics/vars"
	"github.com/coredns/coredns/plugin/pkg/dnsutil"
	clog "github.com/coredns/coredns/plugin/pkg/log"
	cproxyproto "github.com/coredns/coredns/plugin/pkg/proxyproto"
	"github.com/coredns/coredns/plugin/pkg/replaycache"
	"github.com/coredns/coredns/plugin/pkg/reuseport"
	"github.com/coredns/coredns/plugin/pkg/transport"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go"
)

const (
	// DoQCodeNoError is used when the connection or stream needs to be
	// closed, but there is no error to signal.
	DoQCodeNoError quic.ApplicationErrorCode = 0

	// DoQCodeInternalError signals that the DoQ implementation encountered
	// an internal error and is incapable of pursuing the transaction or the
	// connection.
	DoQCodeInternalError quic.ApplicationErrorCode = 1

	// DoQCodeProtocolError signals that the DoQ implementation encountered
	// a protocol error and is forcibly aborting the connection.
	DoQCodeProtocolError quic.ApplicationErrorCode = 2

	// DefaultMaxQUICStreams is the default maximum number of concurrent QUIC streams
	// on a per-connection basis. RFC 9250 (DNS-over-QUIC) does not require a high
	// concurrent-stream limit; normal stub or recursive resolvers open only a handful
	// of streams in parallel. This default (256) is a safe upper bound.
	DefaultMaxQUICStreams = 256

	// DefaultQUICStreamWorkers is the default number of workers for processing QUIC streams.
	DefaultQUICStreamWorkers = 1024

	// DefaultQUICMaxConnections is the default maximum number of concurrent connections.
	DefaultQUICMaxConnections = 200

	// DefaultQUICReplayCacheTTL is the window during which an identical 0-RTT
	// early-data message from the same client address is treated as a replay.
	DefaultQUICReplayCacheTTL = 30 * time.Second

	// DefaultQUICReplayCacheSize bounds the number of entries in the 0-RTT
	// replay cache.
	DefaultQUICReplayCacheSize = 4096
)

// ServerQUIC represents an instance of a DNS-over-QUIC server.
type ServerQUIC struct {
	*Server
	listenAddr        net.Addr
	tlsConfig         *tls.Config
	quicConfig        *quic.Config
	quicListener      *quic.EarlyListener
	maxStreams        int
	streamProcessPool chan struct{}
	maxConnections    int
	connSem           chan struct{}
	replayCache       *replaycache.Cache
}

// NewServerQUIC returns a new CoreDNS QUIC server and compiles all plugin in to it.
func NewServerQUIC(addr string, group []*Config) (*ServerQUIC, error) {
	tlsConfig, err := sharedTLSConfig(addr, group)
	if err != nil {
		return nil, err
	}
	s, err := NewServer(addr, group)
	if err != nil {
		return nil, err
	}

	if tlsConfig != nil {
		tlsConfig.NextProtos = []string{"doq"}
	}

	maxStreams := DefaultMaxQUICStreams
	if len(group) > 0 && group[0] != nil && group[0].MaxQUICStreams != nil {
		maxStreams = *group[0].MaxQUICStreams
	}

	streamProcessPoolSize := DefaultQUICStreamWorkers
	if len(group) > 0 && group[0] != nil && group[0].MaxQUICWorkerPoolSize != nil {
		streamProcessPoolSize = *group[0].MaxQUICWorkerPoolSize
	}

	var quicConfig = &quic.Config{
		MaxIdleTimeout:        s.IdleTimeout,
		MaxIncomingStreams:    int64(maxStreams),
		MaxIncomingUniStreams: int64(maxStreams),
		// Enable 0-RTT by default for all connections on the server-side.
		Allow0RTT: true,
	}
	maxConnections := DefaultQUICMaxConnections
	if len(group) > 0 && group[0] != nil && group[0].MaxQUICConnections != nil {
		maxConnections = *group[0].MaxQUICConnections
	}

	var connSem chan struct{}
	if maxConnections > 0 {
		connSem = make(chan struct{}, maxConnections)
	}

	return &ServerQUIC{
		Server:            s,
		tlsConfig:         tlsConfig,
		quicConfig:        quicConfig,
		maxStreams:        maxStreams,
		streamProcessPool: make(chan struct{}, streamProcessPoolSize),
		maxConnections:    maxConnections,
		connSem:           connSem,
		replayCache:       replaycache.New(DefaultQUICReplayCacheTTL, DefaultQUICReplayCacheSize),
	}, nil
}

// ServePacket implements caddy.UDPServer interface.
func (s *ServerQUIC) ServePacket(p net.PacketConn) error {
	s.m.Lock()
	if s.quicListener == nil {
		listener, err := quic.ListenEarly(p, s.tlsConfig, s.quicConfig)
		if err != nil {
			s.m.Unlock()
			return err
		}
		s.quicListener = listener
	}
	s.listenAddr = s.quicListener.Addr()
	s.m.Unlock()

	return s.ServeQUIC()
}

// ServeQUIC listens for incoming QUIC packets.
func (s *ServerQUIC) ServeQUIC() error {
	for {
		conn, err := s.quicListener.Accept(context.Background())
		if err != nil {
			if s.isExpectedErr(err) {
				s.closeQUICConn(conn, DoQCodeNoError)
				return err
			}

			s.closeQUICConn(conn, DoQCodeInternalError)
			return err
		}
		if s.connSem == nil {
			go s.serveQUICConnection(conn)
			continue
		}

		select {
		case s.connSem <- struct{}{}:
			go func(c *quic.Conn) {
				defer func() { <-s.connSem }()
				s.serveQUICConnection(c)
			}(conn)

		default:
			_ = conn.CloseWithError(0, "too many connections")
		}
	}
}

func acquireQUICWorker(ctx context.Context, pool chan struct{}) bool {
	select {
	case pool <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// serveQUICConnection handles a new QUIC connection. It waits for new streams
// and passes them to serveQUICStream.
func (s *ServerQUIC) serveQUICConnection(conn *quic.Conn) {
	if conn == nil {
		return
	}
	for {
		// In DoQ, one query consumes one stream.
		// The client MUST select the next available client-initiated bidirectional
		// stream for each subsequent query on a QUIC connection.
		stream, err := conn.AcceptStream(context.Background())
		if err != nil {
			if s.isExpectedErr(err) {
				s.closeQUICConn(conn, DoQCodeNoError)
				return
			}

			s.closeQUICConn(conn, DoQCodeInternalError)
			return
		}

		if !acquireQUICWorker(conn.Context(), s.streamProcessPool) {
			_ = stream.Close()
			return
		}

		go func(st *quic.Stream, cn *quic.Conn) {
			defer func() { <-s.streamProcessPool }()
			s.serveQUICStream(st, cn)
		}(stream, conn)
	}
}

func (s *ServerQUIC) serveQUICStream(stream *quic.Stream, conn *quic.Conn) {
	if conn == nil {
		return
	}
	if stream == nil {
		s.closeQUICConn(conn, DoQCodeInternalError)
		return
	}

	// A stream is served by a worker acquired from s.streamProcessPool. A
	// client that opens a stream but never (or only slowly) sends its DoQ
	// query would otherwise block readDOQMessage indefinitely, holding that
	// worker and eventually starving the pool. Bound the wait with the
	// server's read timeout (the same deadline used for reading a query on
	// TCP), so a stalled stream cannot hold a worker forever. A deadline
	// hit surfaces as a read error handled by the existing error path below,
	// which frees the worker by cancelling just this stream.
	if s.ReadTimeout != 0 {
		_ = stream.SetReadDeadline(time.Now().Add(s.ReadTimeout))
	}

	buf, err := readDOQMessage(stream)

	// io.EOF does not really mean that there's any error, it is just
	// the STREAM FIN indicating that there will be no data to read
	// anymore from this stream.
	if err != nil && err != io.EOF {
		if isTransientStreamError(err) {
			// Abandon just this stream, not the whole connection (RFC 9250
			// §4.3.3). Only RESET_STREAM (CancelWrite): STOP_SENDING is
			// client-only (§4.3.1) and would itself force a connection abort.
			stream.CancelWrite(quic.StreamErrorCode(DoQCodeInternalError))
			s.countResponse(DoQCodeInternalError)

			return
		}

		s.closeQUICConn(conn, DoQCodeProtocolError)

		return
	}

	// RFC 9250 §4.3.3 makes receiving a "replayable" transaction in 0-RTT data
	// a protocol error, but quic-go does not expose the session identity
	// needed to enforce single-use tickets (RFC 8446 §8). Mitigate with a
	// best-effort replay cache instead: identical early data from the same
	// client address within the window is dropped. RFC 9250 §4.5 makes
	// QUERY/NOTIFY replayable, so this is not fatal for the client.
	if s.replayed0RTT(conn.ConnectionState().Used0RTT, buf, conn.RemoteAddr().String()) {
		clog.Debugf("suspected 0-RTT replay from %s, dropping stream", conn.RemoteAddr())
		vars.QUICZeroRTTReplays.WithLabelValues(s.Addr).Inc()
		stream.CancelWrite(quic.StreamErrorCode(DoQCodeNoError))

		return
	}

	req, err := dnsutil.UnpackRequest(buf)
	if err != nil {
		clog.Debugf("unpacking quic packet: %s", err)
		s.closeQUICConn(conn, DoQCodeProtocolError)

		return
	}

	if !validRequest(req, conn.ConnectionState().Used0RTT) {
		// If a peer encounters such an error condition, it is considered a
		// fatal error. It SHOULD forcibly abort the connection using QUIC's
		// CONNECTION_CLOSE mechanism and SHOULD use the DoQ error code
		// DOQ_PROTOCOL_ERROR.
		// See https://www.rfc-editor.org/info/rfc9250/#section-4.3.3-3
		s.closeQUICConn(conn, DoQCodeProtocolError)

		return
	}

	w := &DoQWriter{
		localAddr:  conn.LocalAddr(),
		remoteAddr: conn.RemoteAddr(),
		stream:     stream,
		conn:       conn,
		Msg:        req,
	}

	if tsig := req.IsTsig(); tsig != nil {
		if s.TsigSecret == nil {
			w.tsigStatus = dns.ErrSecret
		} else if secret, ok := s.TsigSecret[tsig.Hdr.Name]; !ok {
			w.tsigStatus = dns.ErrSecret
		} else {
			w.tsigStatus = dns.TsigVerify(buf, secret, "", false)
		}
	}

	dnsCtx := context.WithValue(stream.Context(), Key{}, s.Server)
	dnsCtx = context.WithValue(dnsCtx, LoopKey{}, 0)
	s.ServeDNS(dnsCtx, w, req)
	s.countResponse(DoQCodeNoError)
}

// replayed0RTT reports whether buf is a suspected replay of 0-RTT early data
// previously seen from remoteAddr within the replay window.
func (s *ServerQUIC) replayed0RTT(used0RTT bool, buf []byte, remoteAddr string) bool {
	if !used0RTT || s.replayCache == nil {
		return false
	}
	return !s.replayCache.Add(replaycache.Key(buf, []byte(remoteAddr)), time.Now())
}

// ListenPacket implements caddy.UDPServer interface.
func (s *ServerQUIC) ListenPacket() (net.PacketConn, error) {
	p, err := reuseport.ListenPacket("udp", s.Addr[len(transport.QUIC+"://"):])
	if err != nil {
		return nil, err
	}

	if s.connPolicy != nil {
		p = &cproxyproto.PacketConn{PacketConn: p, ConnPolicy: s.connPolicy, UDPSessionTrackingTTL: s.udpSessionTrackingTTL, UDPSessionTrackingMaxSessions: s.udpSessionTrackingMaxSessions, CaptureTLVs: s.proxyProtoTLVMetadata}
	}

	s.m.Lock()
	defer s.m.Unlock()

	s.quicListener, err = quic.ListenEarly(p, s.tlsConfig, s.quicConfig)
	if err != nil {
		return nil, err
	}

	return p, nil
}

// OnStartupComplete lists the sites served by this server
// and any relevant information, assuming Quiet is false.
func (s *ServerQUIC) OnStartupComplete() {
	if Quiet {
		return
	}

	out := startUpZones(transport.QUIC+"://", s.Addr, s.zones)
	if out != "" {
		printStartup(out)
	}
}

// Stop stops the server non-gracefully. It blocks until the server is totally stopped.
func (s *ServerQUIC) Stop() error {
	s.m.Lock()
	defer s.m.Unlock()

	if s.quicListener != nil {
		return s.quicListener.Close()
	}

	return nil
}

// Serve implements caddy.TCPServer interface.
func (s *ServerQUIC) Serve(_l net.Listener) error { return nil }

// Listen implements caddy.TCPServer interface.
func (s *ServerQUIC) Listen() (net.Listener, error) { return nil, nil }

// closeQUICConn quietly closes the QUIC connection.
func (s *ServerQUIC) closeQUICConn(conn *quic.Conn, code quic.ApplicationErrorCode) {
	if conn == nil {
		return
	}

	clog.Debugf("closing quic conn %s with code %d", conn.LocalAddr(), code)
	err := conn.CloseWithError(code, "")
	if err != nil {
		clog.Debugf("failed to close quic connection with code %d: %s", code, err)
	}

	// DoQCodeNoError metrics are already registered after s.ServeDNS()
	if code != DoQCodeNoError {
		s.countResponse(code)
	}
}

// validRequest checks for protocol errors in the unpacked DNS message.
// See https://www.rfc-editor.org/rfc/rfc9250.html#name-protocol-errors
func validRequest(req *dns.Msg, Used0RTT bool) (ok bool) {
	// 1. a client or server receives a message with a non-zero Message ID.
	if req.Id != 0 {
		return false
	}

	// 2. an implementation receives a message containing the edns-tcp-keepalive
	// EDNS(0) Option [RFC7828].
	if opt := req.IsEdns0(); opt != nil {
		for _, option := range opt.Option {
			if option.Option() == dns.EDNS0TCPKEEPALIVE {
				clog.Debug("client sent EDNS0 TCP keepalive option")

				return false
			}
		}
	}

	// 3. check if 0RTT was used and if the opcode is either query or notify (RFC9250 section 4.5)
	// To do: add more checks to prevent replay attacks, such as replay cache, and nonces:
	// 		- https://martinuke0.github.io/posts/2026-05-27-implementing-tls-13-zero-round-trip-resumption-architecture-security-trade-offs-and-performance-patterns/
	//      - https://martinuke0.github.io/posts/2026-06-02-mastering-tls-13-zero-round-trip-resumption-latency-optimization-security-trade-offs-and-real-world-implementation/
	if Used0RTT {
		if req.Opcode != dns.OpcodeQuery && req.Opcode != dns.OpcodeNotify {
			clog.Debugf("Rejection: Opcode %d is not allowed in 0-RTT early data", req.Opcode)
			return false
		}
	}

	// 4. the client or server does not indicate the expected STREAM FIN after
	// sending requests or responses.
	//
	// This is quite problematic to validate this case since this would imply
	// we have to wait until STREAM FIN is arrived before we start processing
	// the message. So we're consciously ignoring this case in this
	// implementation.

	// 5. a server receives a "replayable" transaction in 0-RTT data
	//
	// The information necessary to validate this is not exposed by quic-go,
	// so serveQUICStream mitigates with a best-effort replay cache instead.

	return true
}

// readDOQMessage reads a DNS over QUIC (DOQ) message from the given stream
// and returns the message bytes.
// Drafts of the RFC9250 did not require the 2-byte prefixed message length.
// Thus, we are only supporting the official version (DoQ v1).
func readDOQMessage(r io.Reader) ([]byte, error) {
	// All DNS messages (queries and responses) sent over DoQ connections MUST
	// be encoded as a 2-octet length field followed by the message content as
	// specified in [RFC1035].
	// See https://www.rfc-editor.org/info/rfc9250/#section-4.2-4
	sizeBuf := make([]byte, 2)
	_, err := io.ReadFull(r, sizeBuf)
	if err != nil {
		return nil, err
	}

	size := binary.BigEndian.Uint16(sizeBuf)

	if size == 0 {
		return nil, fmt.Errorf("message size is 0: probably unsupported DoQ version")
	}

	buf := make([]byte, size)
	_, err = io.ReadFull(r, buf)

	// A client or server receives a STREAM FIN before receiving all the bytes
	// for a message indicated in the 2-octet length field.
	// See https://www.rfc-editor.org/info/rfc9250/#section-4.3.3-2.2
	if size != uint16(len(buf)) { // #nosec G115 -- buf length fits in uint16
		return nil, fmt.Errorf("message size does not match 2-byte prefix")
	}

	return buf, err
}

// isTransientStreamError reports whether err reflects a condition scoped to
// a single QUIC stream — the server's own read deadline expiring, or the
// peer resetting just that stream — rather than a DoQ message-framing
// violation by the peer. RFC 9250 §4.3.3 requires the latter to abort the
// whole connection; the former must not, since DoQ multiplexes many
// independent queries as separate streams on one connection.
//
// A deadline timeout is identified specifically via os.ErrDeadlineExceeded
// (what stream.SetReadDeadline produces) rather than the broader net.Error
// Timeout() check, because connection-level failures such as
// quic.IdleTimeoutError also report Timeout() == true but must still take
// the existing connection-closing path.
func isTransientStreamError(err error) bool {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}

	var streamErr *quic.StreamError
	return errors.As(err, &streamErr)
}

// isExpectedErr returns true if err is an expected error, likely related to
// the current implementation.
func (s *ServerQUIC) isExpectedErr(err error) bool {
	if err == nil {
		return false
	}

	// This error is returned when the QUIC listener was closed by us. As
	// graceful shutdown is not implemented, the connection will be abruptly
	// closed but there is no error to signal.
	if errors.Is(err, quic.ErrServerClosed) {
		return true
	}

	// This error happens when the connection was closed due to a DoQ
	// protocol error but there's still something to read in the closed stream.
	// For example, when the message was sent without the prefixed length.
	var qAppErr *quic.ApplicationError
	if errors.As(err, &qAppErr) && qAppErr.ErrorCode == 2 {
		return true
	}

	// When a connection hits the idle timeout, quic.AcceptStream() returns
	// an IdleTimeoutError. In this, case, we should just drop the connection
	// with DoQCodeNoError.
	var qIdleErr *quic.IdleTimeoutError
	return errors.As(err, &qIdleErr)
}

func (s *ServerQUIC) countResponse(code quic.ApplicationErrorCode) {
	switch code {
	case DoQCodeNoError:
		vars.QUICResponsesCount.WithLabelValues(s.Addr, "0x0").Inc()
	case DoQCodeInternalError:
		vars.QUICResponsesCount.WithLabelValues(s.Addr, "0x1").Inc()
	case DoQCodeProtocolError:
		vars.QUICResponsesCount.WithLabelValues(s.Addr, "0x2").Inc()
	}
}
