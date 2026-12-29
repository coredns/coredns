// Package forward implements a DNS forwarding proxy. It reuses upstream
// connections across DNS, DoT, DoH, and DoQ transports and uses in-band
// health checking.
package forward

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/debug"
	"github.com/coredns/coredns/plugin/dnstap"
	"github.com/coredns/coredns/plugin/metadata"
	clog "github.com/coredns/coredns/plugin/pkg/log"
	proxyPkg "github.com/coredns/coredns/plugin/pkg/proxy"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
	ot "github.com/opentracing/opentracing-go"
	otext "github.com/opentracing/opentracing-go/ext"
)

var log = clog.NewWithPlugin("forward")

const (
	defaultExpire                     = 10 * time.Second
	defaultReadTimeout                = 2 * time.Second
	hcInterval                        = 500 * time.Millisecond
	defaultConnectAttemptsPerUpstream = 2
)

// Forward represents a plugin instance that can proxy requests to another (DNS) server. It has a list
// of proxies each representing one upstream proxy.
type Forward struct {
	concurrent int64 // atomic counters need to be first in struct for proper alignment

	mu          sync.RWMutex // protects proxies and hosts, they can change when TO files are reloaded
	proxies     []*proxyPkg.Proxy
	hosts       []string // upstream address of each proxy, as parsed from the configuration
	p           Policy
	hcInterval  time.Duration
	startFailed bool

	from    string
	ignored []string

	nextAlternateRcodes []int
	nextOnNodata        bool

	tlsConfig                  *tls.Config
	tlsServerName              string
	maxfails                   uint32
	expire                     time.Duration
	maxAge                     time.Duration
	readTimeout                time.Duration
	maxIdleConns               int
	dohMethod                  string
	maxConcurrent              int64
	failfastUnhealthyUpstreams bool
	failoverRcodes             []int
	maxConnectAttempts         uint32
	maxConnectAttemptsSet      bool
	sourceAddress              net.IP

	// Hostname resolution fields
	resolver  []string  // custom resolver IPs for hostname TO resolution
	toEntries []toEntry // ordered TO entries preserving config order

	// Reloading of file based TO entries
	reloadInterval time.Duration
	reloadStop     chan struct{}
	reloadOnce     sync.Once

	opts proxyPkg.Options // also here for testing

	// ErrLimitExceeded indicates that a query was rejected because the number of concurrent queries has exceeded
	// the maximum allowed (maxConcurrent)
	ErrLimitExceeded error

	tapPlugins       []*dnstap.Dnstap // when dnstap plugins are loaded, we use to this to send messages out.
	qtypesForMetrics []uint16

	Next plugin.Handler
}

// New returns a new Forward.
func New() *Forward {
	f := &Forward{maxfails: 2, tlsConfig: new(tls.Config), expire: defaultExpire, readTimeout: defaultReadTimeout, p: new(random), from: ".", hcInterval: hcInterval, dohMethod: http.MethodPost, opts: proxyPkg.Options{ForceTCP: false, PreferUDP: false, HCRecursionDesired: true, HCDomain: "."}}
	return f
}

// SetProxy appends p to the proxy list and starts healthchecking.
func (f *Forward) SetProxy(p *proxyPkg.Proxy) {
	f.mu.Lock()
	f.proxies = append(f.proxies, p)
	f.mu.Unlock()
	p.Start(f.hcInterval)
}

// SetProxyOptions setup proxy options
func (f *Forward) SetProxyOptions(opts proxyPkg.Options) {
	f.opts = opts
}

// SetTapPlugin appends one or more dnstap plugins to the tap plugin list.
func (f *Forward) SetTapPlugin(tapPlugin *dnstap.Dnstap) {
	f.tapPlugins = append(f.tapPlugins, tapPlugin)
	if nextPlugin, ok := tapPlugin.Next.(*dnstap.Dnstap); ok {
		f.SetTapPlugin(nextPlugin)
	}
}

// Len returns the number of configured proxies.
func (f *Forward) Len() int { return len(f.proxyList()) }

// proxyList returns the current set of proxies. The returned slice must not be modified.
func (f *Forward) proxyList() []*proxyPkg.Proxy {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.proxies
}

// Name implements plugin.Handler.
func (f *Forward) Name() string { return "forward" }

// ServeDNS implements plugin.Handler.
func (f *Forward) ServeDNS(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
	state := request.Request{W: w, Req: r}
	if !f.match(state) {
		return plugin.NextOrFailure(f.Name(), f.Next, ctx, w, r)
	}

	if f.maxConcurrent > 0 {
		count := atomic.AddInt64(&(f.concurrent), 1)
		defer atomic.AddInt64(&(f.concurrent), -1)
		if count > f.maxConcurrent {
			maxConcurrentRejectCount.Add(1)
			return dns.RcodeRefused, f.ErrLimitExceeded
		}
	}

	fails := 0
	failoverAttempts := 0
	var span, child ot.Span
	var upstreamErr error
	span = ot.SpanFromContext(ctx)
	i := 0
	proxies := f.proxyList()
	list := f.p.List(proxies)
	deadline := time.Now().Add(defaultTimeout)
	start := time.Now()
	maxConnectAttempts := uint64(f.maxConnectAttempts)
	if !f.maxConnectAttemptsSet {
		maxConnectAttempts = uint64(defaultConnectAttemptsPerUpstream) * uint64(len(list))
	}
	connectAttempts := uint64(0)
	tlsDeadline := deadline
	if d, ok := ctx.Deadline(); ok && d.Before(tlsDeadline) {
		tlsDeadline = d
	}
	tlsConnectTimeout := time.Until(tlsDeadline)
	if maxConnectAttempts != 1 {
		// Reserve time for a fresh connection if the first TLS handshake stalls.
		tlsConnectTimeout /= 2
	}

	for time.Now().Before(deadline) && ctx.Err() == nil && (maxConnectAttempts == 0 || connectAttempts < maxConnectAttempts) {
		if i >= len(list) {
			// reached the end of list, reset to begin
			i = 0
			fails = 0
		}

		proxy := list[i]
		i++
		if proxy.Down(f.maxfails) {
			fails++
			if fails < len(proxies) {
				continue
			}

			healthcheckBrokenCount.Add(1)
			// All upstreams are dead, return servfail if all upstreams are down
			if f.failfastUnhealthyUpstreams {
				break
			}
			// assume healthcheck is completely broken and randomly
			// select an upstream to connect to.
			r := new(random)
			proxy = r.List(proxies)[0]
		}

		if span != nil {
			child = span.Tracer().StartSpan("connect", ot.ChildOf(span.Context()))
			otext.PeerAddress.Set(child, proxy.Addr())
			ctx = ot.ContextWithSpan(ctx, child)
		}

		metadata.SetValueFunc(ctx, "forward/upstream", func() string {
			return proxy.Addr()
		})

		var (
			ret           *dns.Msg
			localAddr     net.Addr
			upstreamProto string
			err           error
		)
		opts := f.opts

		for {
			opts.TLSConnectDeadline = time.Now().Add(tlsConnectTimeout)
			if opts.TLSConnectDeadline.After(tlsDeadline) {
				opts.TLSConnectDeadline = tlsDeadline
			}
			ret, localAddr, upstreamProto, err = proxy.Connect(ctx, state, opts)

			if err == proxyPkg.ErrCachedClosed { // The peer closed a cached TCP or QUIC connection before the query was sent.
				continue
			}
			// Retry with TCP if truncated and prefer_udp configured.
			if ret != nil && ret.Truncated && !opts.ForceTCP && opts.PreferUDP {
				opts.ForceTCP = true
				continue
			}
			break
		}

		if child != nil {
			child.Finish()
		}

		if len(f.tapPlugins) != 0 {
			toDnstap(ctx, f, proxy.Addr(), localAddr, upstreamProto, state, ret, start)
		}

		upstreamErr = err

		if err != nil {
			if errors.Is(err, proxyPkg.ErrInvalidRequest) {
				return dns.RcodeFormatError, err
			}
			if errors.Is(err, proxyPkg.ErrUnsupportedRequest) {
				return dns.RcodeNotImplemented, err
			}

			// Kick off health check to see if *our* upstream is broken.
			if f.maxfails != 0 {
				proxy.Healthcheck()
			}

			if maxConnectAttempts > 0 {
				connectAttempts++
				if connectAttempts >= maxConnectAttempts {
					break
				}
			}

			if fails < len(proxies) {
				continue
			}
			break
		}

		// Check if the reply is correct; if not return FormErr.
		if !state.Match(ret) {
			debug.Hexdumpf(ret, "Wrong reply for id: %d, %s %d", ret.Id, state.QName(), state.QType())

			formerr := new(dns.Msg)
			formerr.SetRcode(state.Req, dns.RcodeFormatError)
			w.WriteMsg(formerr)
			return 0, nil
		}

		// Check if we have a failover Rcode defined, check if we match on the code
		tryNext := false
		if slices.Contains(f.failoverRcodes, ret.Rcode) {
			failoverAttempts++
			tryNext = failoverAttempts < len(proxies)
		}
		if tryNext {
			continue
		}

		// Check if we have an alternate Rcode defined, check if we match on the code
		for _, alternateRcode := range f.nextAlternateRcodes {
			if alternateRcode == ret.Rcode && f.Next != nil { // In case we do not have a Next handler, just continue normally
				if _, ok := f.Next.(*Forward); ok { // Only continue if the next forwarder is also a Forworder
					return plugin.NextOrFailure(f.Name(), f.Next, ctx, w, r)
				}
			}
		}

		if f.nextOnNodata && f.Next != nil {
			if ret.Rcode == dns.RcodeSuccess && isEmpty(ret) {
				if _, ok := f.Next.(*Forward); ok {
					return plugin.NextOrFailure(f.Name(), f.Next, ctx, w, r)
				}
			}
		}

		w.WriteMsg(ret)
		return 0, nil
	}

	if upstreamErr != nil {
		return dns.RcodeServerFailure, upstreamErr
	}

	return dns.RcodeServerFailure, ErrNoHealthy
}

func (f *Forward) match(state request.Request) bool {
	if !plugin.Name(f.from).Matches(state.Name()) || !f.isAllowedDomain(state.Name()) {
		return false
	}

	return true
}

func (f *Forward) isAllowedDomain(name string) bool {
	if dns.Name(name) == dns.Name(f.from) {
		return true
	}

	for _, ignore := range f.ignored {
		if plugin.Name(ignore).Matches(name) {
			return false
		}
	}
	return true
}

func isEmpty(r *dns.Msg) bool {
	if len(r.Answer) == 0 {
		return true
	}

	for _, r := range r.Answer {
		if r != nil {
			return false
		}
	}
	return true
}

// ForceTCP returns if TCP is forced to be used even when the request comes in over UDP.
func (f *Forward) ForceTCP() bool { return f.opts.ForceTCP }

// PreferUDP returns if UDP is preferred to be used even when the request comes in over TCP.
func (f *Forward) PreferUDP() bool { return f.opts.PreferUDP }

// List returns a set of proxies to be used for this client depending on the policy in f.
func (f *Forward) List() []*proxyPkg.Proxy { return f.p.List(f.proxyList()) }

var (
	// ErrNoHealthy means no healthy proxies left.
	ErrNoHealthy = errors.New("no healthy proxies")
	// ErrNoForward means no forwarder defined.
	ErrNoForward = errors.New("no forwarder defined")
	// ErrCachedClosed means cached connection was closed by peer.
	ErrCachedClosed = errors.New("cached connection was closed by peer")
)

// Options holds various Options that can be set.
type Options struct {
	// ForceTCP use TCP protocol for upstream DNS request. Has precedence over PreferUDP flag
	ForceTCP bool
	// PreferUDP use UDP protocol for upstream DNS request.
	PreferUDP bool
	// HCRecursionDesired sets recursion desired flag for Proxy healthcheck requests
	HCRecursionDesired bool
	// HCDomain sets domain for Proxy healthcheck requests
	HCDomain string
}

var defaultTimeout = 5 * time.Second
