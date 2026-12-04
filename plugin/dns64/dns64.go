// Package dns64 implements a plugin that performs DNS64.
//
// See: RFC 6147 (https://www.rfc-editor.org/info/rfc6147/)
package dns64

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/metrics"
	"github.com/coredns/coredns/plugin/pkg/nonwriter"
	"github.com/coredns/coredns/plugin/pkg/response"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

// UpstreamInt wraps the Upstream API for dependency injection during testing
type UpstreamInt interface {
	Lookup(ctx context.Context, state request.Request, name string, typ uint16) (*dns.Msg, error)
}

// synthesisCtxKey marks a context as belonging to dns64's own nested A lookup.
type synthesisCtxKey struct{}

func markSynthesisLookup(ctx context.Context) context.Context {
	return context.WithValue(ctx, synthesisCtxKey{}, true)
}

// IsSynthesisLookup reports whether ctx belongs to the nested A lookup dns64
// issues while answering an AAAA query. Other translation plugins (siit) use it
// to stay consistent with dns64.
func IsSynthesisLookup(ctx context.Context) bool {
	v, _ := ctx.Value(synthesisCtxKey{}).(bool)
	return v
}

type excludedCtxKey struct{}

// servingCtxKey marks a context as belonging to a query this dns64 instance is
// serving. It is per instance: a lookup nested into another server block runs
// another instance, with its own configuration, which must do its own work.
type servingCtxKey struct{ d *DNS64 }

// Excluded is shared, through the context, by the dns64 and siit instances of
// one server block for one AAAA query (see ExcludedForSIIT for what happens when
// a lookup crosses into another block). It lets them agree on the final answer:
//   - siit reports the AAAA addresses it removed, and dns64 never synthesizes
//     those, not even from a native A record;
//   - siit supplies the negative authority (the SOA) for an answer that ends up
//     without AAAA.
//
// While siit excludes addresses (Excluding), the lookups nested in a query, such
// as the ones a plugin like file issues when a CNAME points into another zone,
// are passed through untouched, so that what a cache below us stores does not
// depend on this state: the exclusion is applied once, on the flattened answer
// of the outermost query.
type Excluded struct {
	addrs     []net.IP
	excluding bool

	// The instances (one server block) the collector belongs to.
	dns64 *DNS64
	siit  any

	negFn   func() []dns.RR
	neg     []dns.RR
	negDone bool
}

// ExcludedForSIIT returns the collector that belongs to the siit instance owner:
// the one already in ctx when it is owner's (or when no siit claimed it yet, in
// which case owner claims it), otherwise a new one that shadows it. A lookup
// that crosses into another server block thus gets a collector of its own and
// neither reads nor changes the state of the query it was nested in.
func ExcludedForSIIT(ctx context.Context, owner any) (context.Context, *Excluded) {
	if e := ExcludedFromContext(ctx); e != nil && (e.siit == nil || e.siit == owner) {
		e.siit = owner
		return ctx, e
	}
	e := &Excluded{siit: owner}
	return context.WithValue(ctx, excludedCtxKey{}, e), e
}

// excludedFor is the dns64 counterpart: within a server block dns64 runs before
// siit, so a collector that another dns64 or an already claimed one holds
// belongs to a different block.
func (d *DNS64) excludedFor(ctx context.Context) (context.Context, *Excluded) {
	if e := ExcludedFromContext(ctx); e != nil && e.dns64 == d {
		return ctx, e
	}
	e := &Excluded{dns64: d}
	return context.WithValue(ctx, excludedCtxKey{}, e), e
}

// ExcludedFromContext returns the collector installed in ctx, or nil.
func ExcludedFromContext(ctx context.Context) *Excluded {
	e, _ := ctx.Value(excludedCtxKey{}).(*Excluded)
	return e
}

// Add records ip as excluded. It is a no-op on a nil receiver.
func (e *Excluded) Add(ip net.IP) {
	if e != nil {
		e.addrs = append(e.addrs, ip)
	}
}

// SetExcluding records that siit removes mapped addresses from AAAA answers of
// this query. It is a no-op on a nil receiver.
func (e *Excluded) SetExcluding() {
	if e != nil {
		e.excluding = true
	}
}

// Excluding reports whether siit removes mapped addresses from AAAA answers of
// this query.
func (e *Excluded) Excluding() bool { return e != nil && e.excluding }

// SetNegative registers how to build the authority section of a negative
// (NODATA) answer. It is evaluated lazily, at most once, and the first
// registration wins, i.e. the one of the innermost lookup that excluded
// something. It is a no-op on a nil receiver.
func (e *Excluded) SetNegative(fn func() []dns.RR) {
	if e != nil && e.negFn == nil && !e.negDone {
		e.negFn = fn
	}
}

// Negative returns the negative authority registered with SetNegative, and
// whether there is one.
func (e *Excluded) Negative() ([]dns.RR, bool) {
	if e == nil {
		return nil, false
	}
	if !e.negDone && e.negFn != nil {
		e.neg, e.negDone = e.negFn(), true
		e.negFn = nil
	}
	return e.neg, e.negDone
}

func containsIP(list []net.IP, ip net.IP) bool {
	for _, a := range list {
		if a.Equal(ip) {
			return true
		}
	}
	return false
}

// applyExcluded finishes msg, the synthesized answer, with respect to ex: it
// removes the AAAA records that were excluded and, when an exclusion left the
// answer without any AAAA, replaces
// the authority section by the negative one siit prepared. The authority of the
// A response (NS of a positive answer, or an SOA with the full TTL) is not
// right for the negative AAAA answer.
func applyExcluded(msg *dns.Msg, ex *Excluded) {
	kept := msg.Answer[:0]
	removed, aaaa := 0, 0
	for _, rr := range msg.Answer {
		if a, ok := rr.(*dns.AAAA); ok {
			if containsIP(ex.addrs, a.AAAA) {
				removed++
				continue
			}
			aaaa++
		}
		kept = append(kept, rr)
	}
	msg.Answer = kept
	if removed > 0 {
		msg.AuthenticatedData = false
	}
	if aaaa == 0 && len(ex.addrs) > 0 {
		if neg, ok := ex.Negative(); ok {
			msg.Ns = neg
			msg.AuthenticatedData = false
		}
	}
}

// DNS64 performs DNS64.
type DNS64 struct {
	Next         plugin.Handler
	Prefix       *net.IPNet
	TranslateAll bool // Not comply with 5.1.1
	AllowIPv4    bool
	Upstream     UpstreamInt
}

// ServeDNS implements the plugin.Handler interface.
func (d *DNS64) ServeDNS(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
	// Don't proxy if we don't need to.
	if !d.requestShouldIntercept(&request.Request{W: w, Req: r}) {
		return plugin.NextOrFailure(d.Name(), d.Next, ctx, w, r)
	}

	// Plugins below us (siit) report here the AAAA addresses they removed.
	ctx, ex := d.excludedFor(ctx)

	// A lookup nested in a query we are already serving (e.g. file following a
	// CNAME into another zone) is left alone while siit excludes addresses: the
	// outermost query does the work on the flattened answer, and what a cache
	// below us stores stays independent of this per-query state.
	if ctx.Value(servingCtxKey{d}) != nil && ex.Excluding() {
		return plugin.NextOrFailure(d.Name(), d.Next, ctx, w, r)
	}
	ctx = context.WithValue(ctx, servingCtxKey{d}, true)

	// Pass the request to the next plugin in the chain, but intercept the response.
	nw := nonwriter.New(w)
	origRc, origErr := d.Next.ServeDNS(ctx, nw, r)
	if nw.Msg == nil { // somehow we didn't get a response (or raw bytes were written)
		return origRc, origErr
	}

	// If the response doesn't need DNS64, short-circuit.
	if !d.responseShouldDNS64(nw.Msg) {
		w.WriteMsg(nw.Msg)
		return origRc, origErr
	}

	// otherwise do the actual DNS64 request and response synthesis
	msg, err := d.DoDNS64(ctx, w, r, nw.Msg)
	if err != nil {
		// err means we weren't able to even issue the A request
		// to CoreDNS upstream
		return dns.RcodeServerFailure, err
	}

	applyExcluded(msg, ex)

	requestsTranslatedCount.WithLabelValues(metrics.WithServer(ctx)).Inc()
	w.WriteMsg(msg)
	return dns.RcodeSuccess, nil
}

// Name implements the Handler interface.
func (d *DNS64) Name() string { return "dns64" }

// requestShouldIntercept returns true if the request represents one that is eligible
// for DNS64 rewriting:
// 1. The request came in over IPv6 or the 'allow_ipv4' option is set
// 2. The request is of type AAAA
// 3. The request is of class INET
func (d *DNS64) requestShouldIntercept(req *request.Request) bool {
	// Make sure that request came in over IPv4 unless AllowIPv4 option is enabled.
	// Translating requests without taking into consideration client (source) IP might be problematic in dual-stack networks.
	if !d.AllowIPv4 && req.Family() == 1 {
		return false
	}

	// Do not modify if question is not AAAA or not of class IN. See RFC 6147 5.1
	return req.QType() == dns.TypeAAAA && req.QClass() == dns.ClassINET
}

// responseShouldDNS64 returns true if the response indicates we should attempt
// DNS64 rewriting:
// 1. The response has no valid (RFC 5.1.4) AAAA records (RFC 5.1.1)
// 2. The response code (RCODE) is not 3 (Name Error) (RFC 5.1.2)
//
// Note that requestShouldIntercept must also have been true, so the request
// is known to be of type AAAA.
func (d *DNS64) responseShouldDNS64(origResponse *dns.Msg) bool {
	ty, _ := response.Typify(origResponse, time.Now().UTC())

	// Handle NameError normally. See RFC 6147 5.1.2
	// All other error types are "equivalent" to empty response
	if ty == response.NameError {
		return false
	}

	// If we've configured to always translate, well, then always translate.
	if d.TranslateAll {
		return true
	}

	// if response includes AAAA record, no need to rewrite
	for _, rr := range origResponse.Answer {
		if rr.Header().Rrtype == dns.TypeAAAA {
			return false
		}
	}
	return true
}

// DoDNS64 takes an (empty) response to an AAAA question, issues the A request,
// and synthesizes the answer. Returns the response message, or error on internal failure.
func (d *DNS64) DoDNS64(ctx context.Context, w dns.ResponseWriter, r *dns.Msg, origResponse *dns.Msg) (*dns.Msg, error) {
	req := request.Request{W: w, Req: r} // req is unused
	resp, err := d.Upstream.Lookup(markSynthesisLookup(ctx), req, req.Name(), dns.TypeA)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, fmt.Errorf("dns64: upstream returned no response")
	}
	out := d.Synthesize(r, origResponse, resp)
	return out, nil
}

// Synthesize merges the AAAA response and the records from the A response
func (d *DNS64) Synthesize(origReq, origResponse, resp *dns.Msg) *dns.Msg {
	ret := dns.Msg{}
	ret.SetReply(origReq)
	ret.Rcode = resp.Rcode

	// SetReply only copies the flags of the request. Carry over the AA and RA
	// flags of the A response the answer is built from, otherwise a synthesized
	// answer claims that recursion is not available.
	ret.Authoritative = resp.Authoritative
	ret.RecursionAvailable = resp.RecursionAvailable

	// persist truncated state of AAAA response
	ret.Truncated = resp.Truncated

	// 5.3.2: DNS64 MUST pass the additional section unchanged
	ret.Extra = resp.Extra
	ret.Ns = resp.Ns

	// 5.1.7: The TTL is the minimum of the A RR and the SOA RR. If SOA is
	// unknown, then the TTL is the minimum of A TTL and 600
	SOATtl := uint32(600) // Default NS record TTL
	for _, ns := range origResponse.Ns {
		if ns.Header().Rrtype == dns.TypeSOA {
			SOATtl = ns.Header().Ttl
		}
	}

	ret.Answer = make([]dns.RR, 0, len(resp.Answer))
	// convert A records to AAAA records
	for _, rr := range resp.Answer {
		header := rr.Header()
		// 5.3.3: All other RR's MUST be returned unchanged
		if header.Rrtype != dns.TypeA {
			ret.Answer = append(ret.Answer, rr)
			continue
		}

		aaaa, _ := to6(d.Prefix, rr.(*dns.A).A)

		// ttl is min of SOA TTL and A TTL
		ttl := min(rr.Header().Ttl, SOATtl)

		// Replace A answer with a DNS64 AAAA answer
		ret.Answer = append(ret.Answer, &dns.AAAA{
			Hdr: dns.RR_Header{
				Name:   header.Name,
				Rrtype: dns.TypeAAAA,
				Class:  header.Class,
				Ttl:    ttl,
			},
			AAAA: aaaa,
		})
	}
	return &ret
}

// to6 takes a prefix and IPv4 address and returns an IPv6 address according to RFC 6052.
func to6(prefix *net.IPNet, addr net.IP) (net.IP, error) {
	addr = addr.To4()
	if addr == nil {
		return nil, errors.New("not a valid IPv4 address")
	}

	n, _ := prefix.Mask.Size()
	// Assumes prefix has been validated during setup
	v6 := make([]byte, 16)
	i, j := 0, 0

	for ; i < n/8; i++ {
		v6[i] = prefix.IP[i]
	}
	for ; i < 8; i, j = i+1, j+1 {
		v6[i] = addr[j]
	}
	if i == 8 {
		i++
	}
	for ; j < 4; i, j = i+1, j+1 {
		v6[i] = addr[j]
	}

	return v6, nil
}
