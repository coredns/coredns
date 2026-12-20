// Package siit implements a plugin that performs AAAA to A translation.
//
// See: RFC 6052 (https://www.rfc-editor.org/info/rfc6052/)
// See: RFC 7757 (https://www.rfc-editor.org/info/rfc7757/)
package siit

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/dns64"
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

// SIIT performs SIIT.
type SIIT struct {
	Next       plugin.Handler
	IPv6Prefix *net.IPNet
	Eam4       map[string]net.IP
	Upstream   UpstreamInt

	// ExcludeAAAA removes from AAAA answers every address that is part of the
	// SIIT mapping (an explicit eam entry, or an address inside ipv6_prefix).
	// Such addresses are only meaningful to the SIIT translator, so IPv6
	// clients are not meant to connect to them directly.
	ExcludeAAAA bool
}

// synthesisCtxKey marks a context as belonging to a translation plugin's own
// internal synthesis lookup (as opposed to a query that arrived from a
// client). Unexported so it can't collide with keys set by other packages.
type synthesisCtxKey struct{}

// servingAAAACtxKey marks a context as belonging to an AAAA query on which this
// siit instance applies exclude_aaaa. It is per instance: a lookup nested into
// another server block runs another instance, with its own mapping, which must
// apply it.
type servingAAAACtxKey struct{ d *SIIT }

// markSynthesisLookup flags ctx as carrying a nested lookup issued by SIIT's
// own synthesis logic. The flag propagates through every
// plugin.Handler.ServeDNS(ctx, ...) call in the chain, including through
// other translation plugins such as dns64, whose own internal
// Upstream.Lookup calls reuse the context they were invoked with.
func markSynthesisLookup(ctx context.Context) context.Context {
	return context.WithValue(ctx, synthesisCtxKey{}, true)
}

// isSynthesisLookup reports whether ctx was produced by markSynthesisLookup.
func isSynthesisLookup(ctx context.Context) bool {
	v, _ := ctx.Value(synthesisCtxKey{}).(bool)
	return v
}

// ServeDNS implements the plugin.Handler interface.
func (d *SIIT) ServeDNS(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
	// A nested lookup issued as part of an in-flight synthesis (SIIT's own,
	// or another translation plugin's further up the chain, e.g. dns64)
	// must not be intercepted again — just pass it through. Otherwise SIIT
	// and dns64 chained together can trigger each other's internal lookups
	// indefinitely: SIIT's AAAA synthesis lookup re-enters the server and
	// reaches dns64, whose own internal A lookup (issued with that same
	// context) re-enters the server and reaches SIIT again as a plain A
	// query, which SIIT would otherwise translate by issuing yet another
	// AAAA lookup, and so on with no bound.
	if isSynthesisLookup(ctx) {
		return plugin.NextOrFailure(d.Name(), d.Next, ctx, w, r)
	}

	// Optionally hide SIIT-mapped addresses from AAAA answers.
	if d.ExcludeAAAA && d.requestIsAAAA(&request.Request{W: w, Req: r}) {
		// A lookup nested in an AAAA query we are already serving (e.g. file
		// following a CNAME into another zone) is passed through: the
		// exclusion is applied once, on the flattened answer of the outermost
		// query. Otherwise what a cache below us stores would depend on it.
		if ctx.Value(servingAAAACtxKey{d}) != nil {
			return plugin.NextOrFailure(d.Name(), d.Next, ctx, w, r)
		}
		return d.serveExcludeAAAA(ctx, w, r)
	}

	// dns64's nested A lookup (issued while it answers an AAAA query) must not
	// be translated back from the AAAA records we hide, or dns64 would
	// re-synthesize the very addresses exclude_aaaa removed.
	if d.ExcludeAAAA && dns64.IsSynthesisLookup(ctx) {
		return plugin.NextOrFailure(d.Name(), d.Next, ctx, w, r)
	}

	// Don't proxy if we don't need to.
	if !d.requestShouldIntercept(&request.Request{W: w, Req: r}) {
		return plugin.NextOrFailure(d.Name(), d.Next, ctx, w, r)
	}

	// Pass the request to the next plugin in the chain, but intercept the response.
	nw := nonwriter.New(w)
	origRc, origErr := plugin.NextOrFailure(d.Name(), d.Next, ctx, nw, r)
	if nw.Msg == nil { // somehow we didn't get a response (or raw bytes were written)
		return origRc, origErr
	}

	// If the response doesn't need SIIT, short-circuit.
	if !d.responseShouldSIIT(&request.Request{W: w, Req: r}, nw.Msg) {
		w.WriteMsg(nw.Msg)
		return origRc, origErr
	}

	// otherwise do the actual SIIT request and response synthesis
	msg, synthesized, err := d.DoSIIT(ctx, w, r, nw.Msg)
	if err != nil {
		// err means we weren't able to even issue the A or AAAA request
		// to CoreDNS upstream
		return dns.RcodeServerFailure, err
	}

	if synthesized {
		requestsTranslatedCount.WithLabelValues(metrics.WithServer(ctx)).Inc()
	}
	w.WriteMsg(msg)
	return msg.Rcode, nil
}

// serveExcludeAAAA passes an AAAA request down the chain and strips the
// answers that belong to the SIIT mapping from the response. If nothing is
// left the client sees a NODATA response (NOERROR, no answer), which is how
// an absent AAAA RRset is normally signalled.
func (d *SIIT) serveExcludeAAAA(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
	// The collector is shared with the dns64 of this server block, so that both
	// agree on the final answer. Nested lookups (CNAME chasing into another
	// zone) served by this same instance are passed through, see ServeDNS.
	ctx, ex := dns64.ExcludedForSIIT(ctx, d)
	ex.SetExcluding()
	ctx = context.WithValue(ctx, servingAAAACtxKey{d}, true)

	nw := nonwriter.New(w)
	rc, err := plugin.NextOrFailure(d.Name(), d.Next, ctx, nw, r)
	if nw.Msg == nil { // somehow we didn't get a response (or raw bytes were written)
		return rc, err
	}

	out, removed := d.excludeMappedAAAA(nw.Msg)
	if len(removed) > 0 {
		excludedAAAACount.WithLabelValues(metrics.WithServer(ctx)).Add(float64(len(removed)))
		for _, ip := range removed {
			ex.Add(ip)
		}
		// How to answer negatively for this name; used right below, and by dns64
		// if it ends up with no AAAA either (e.g. translate_all).
		positive := out
		ex.SetNegative(func() []dns.RR { return d.negativeAuthority(ctx, w, r, positive) })
	}

	// An answer without AAAA after an exclusion, here or in a nested lookup, is
	// a NODATA: it carries the SOA of the name where the exclusion happened (RFC
	// 2308), not the NS set or the SOA of the zone holding an alias.
	if out.Rcode == dns.RcodeSuccess && !hasType(out.Answer, dns.TypeAAAA) {
		if neg, ok := ex.Negative(); ok {
			cp := *out
			cp.Ns = neg
			cp.AuthenticatedData = false
			out = &cp
		}
	}
	w.WriteMsg(out)
	return rc, err
}

func hasType(rrs []dns.RR, t uint16) bool {
	for _, rr := range rrs {
		if rr.Header().Rrtype == t {
			return true
		}
	}
	return false
}

// negativeAuthority returns the authority section of a negative (NODATA)
// response for the answer in positive (RFC 2308): the zone SOA instead of the NS
// set of a positive authoritative answer, which would read as a referral. The SOA
// TTL is min(SOA TTL, SOA MINIMUM) (RFC 2308 section 3). An SOA already present
// is used; otherwise it is looked up for the owner name the answer ends at. If
// none can be found the section has no SOA.
func (d *SIIT) negativeAuthority(ctx context.Context, w dns.ResponseWriter, r *dns.Msg, positive *dns.Msg) []dns.RR {
	var soa *dns.SOA
	rest := make([]dns.RR, 0, len(positive.Ns))
	for _, rr := range positive.Ns {
		switch v := rr.(type) {
		case *dns.SOA:
			if soa == nil {
				soa = v
			}
		case *dns.NS: // dropped: would read as a delegation
		default:
			rest = append(rest, rr)
		}
	}
	if soa == nil {
		soa = d.lookupSOA(ctx, w, r, positive)
	}
	if soa == nil {
		return rest
	}
	neg := dns.Copy(soa).(*dns.SOA) // never alter the upstream's (possibly cached) record
	neg.Hdr.Ttl = min(neg.Hdr.Ttl, neg.Minttl)
	return append([]dns.RR{neg}, rest...)
}

// lookupSOA finds the SOA that applies to the name at which out's answer ends.
// For an alias that is the end of the CNAME chain, not the queried name, whose
// own SOA query would return the CNAME (RFC 2308 section 2.2).
func (d *SIIT) lookupSOA(ctx context.Context, w dns.ResponseWriter, r *dns.Msg, out *dns.Msg) *dns.SOA {
	if d.Upstream == nil || len(r.Question) == 0 {
		return nil
	}
	name := terminalName(r.Question[0].Name, out.Answer)
	resp, err := d.Upstream.Lookup(markSynthesisLookup(ctx), request.Request{W: w, Req: r}, name, dns.TypeSOA)
	if err != nil || resp == nil {
		return nil
	}
	for _, sec := range [][]dns.RR{resp.Answer, resp.Ns} { // apex: Answer, elsewhere: NODATA authority
		for _, rr := range sec {
			if soa, ok := rr.(*dns.SOA); ok {
				return soa
			}
		}
	}
	return nil
}

// terminalName follows the CNAME chain in answer, starting at name, and returns
// the name it ends at.
func terminalName(name string, answer []dns.RR) string {
	for range answer { // a chain cannot be longer than the answer; also stops loops
		next := ""
		for _, rr := range answer {
			if c, ok := rr.(*dns.CNAME); ok && strings.EqualFold(c.Hdr.Name, name) {
				next = c.Target
				break
			}
		}
		if next == "" {
			break
		}
		name = next
	}
	return name
}

// excludeMappedAAAA returns resp without the AAAA records whose address is
// part of the SIIT mapping, together with the addresses removed. When nothing
// is removed, resp itself is returned. resp is never modified.
//
// RRSIGs covering the AAAA RRset of an owner name that was modified are dropped
// too: they can no longer validate, and keeping them would only confuse
// validating resolvers. The AD bit is cleared for the same reason.
func (d *SIIT) excludeMappedAAAA(resp *dns.Msg) (*dns.Msg, []net.IP) {
	var removed []net.IP
	var touched map[string]struct{}
	kept := make([]dns.RR, 0, len(resp.Answer))

	for _, rr := range resp.Answer {
		if aaaa, ok := rr.(*dns.AAAA); ok {
			if _, mapped := to4(d.Eam4, d.IPv6Prefix, aaaa.AAAA); mapped {
				if touched == nil {
					touched = make(map[string]struct{})
				}
				touched[strings.ToLower(aaaa.Hdr.Name)] = struct{}{}
				removed = append(removed, aaaa.AAAA)
				continue
			}
		}
		kept = append(kept, rr)
	}

	if len(removed) == 0 {
		return resp, nil
	}

	answer := kept[:0]
	for _, rr := range kept {
		if sig, ok := rr.(*dns.RRSIG); ok && sig.TypeCovered == dns.TypeAAAA {
			if _, ok := touched[strings.ToLower(sig.Hdr.Name)]; ok {
				continue
			}
		}
		answer = append(answer, rr)
	}

	out := *resp // shallow copy; only Answer is replaced
	out.Answer = answer
	out.AuthenticatedData = false
	return &out, removed
}

// Name implements the Handler interface.
func (d *SIIT) Name() string { return "siit" }

// requestIsAAAA returns true if the request is an AAAA query of class INET,
// i.e. one whose answer may have to be filtered when ExcludeAAAA is set.
func (d *SIIT) requestIsAAAA(req *request.Request) bool {
	return req.QType() == dns.TypeAAAA && req.QClass() == dns.ClassINET
}

// requestShouldIntercept returns true if the request represents one that is eligible
// for SIIT rewriting:
// 2. The request is of type A
// 3. The request is of class INET
func (d *SIIT) requestShouldIntercept(req *request.Request) bool {
	// Do not modify if question is not A or not of class IN. See RFC 6147 5.1
	return (req.QType() == dns.TypeA) && req.QClass() == dns.ClassINET
}

// responseShouldSIIT returns true if the response indicates we should attempt
// SIIT rewriting:
// 1. The response has no valid (RFC 5.1.4) A records (RFC 5.1.1)
// 2. The response code (RCODE) is not 3 (Name Error) (RFC 5.1.2)
//
// Note that requestShouldIntercept must also have been true, so the request
// is known to be of type A.
func (d *SIIT) responseShouldSIIT(req *request.Request, origResponse *dns.Msg) bool {
	if origResponse.Truncated {
		return false
	}

	ty, _ := response.Typify(origResponse, time.Now().UTC())

	// Handle NameError normally. See RFC 6147 5.1.2
	// All other error types are "equivalent" to empty response
	if ty == response.NameError {
		return false
	}

	// if response includes A record for an A request, no need to rewrite
	for _, rr := range origResponse.Answer {
		if rr.Header().Rrtype == dns.TypeA && req.QType() == dns.TypeA {
			return false
		}
	}

	return true
}

// DoSIIT takes an (empty) response to an A question, issues the AAAA request,
// and synthesizes the answer. Returns the response message, or error on internal failure.
func (d *SIIT) DoSIIT(ctx context.Context, w dns.ResponseWriter, r *dns.Msg, origResponse *dns.Msg) (*dns.Msg, bool, error) {
	req := request.Request{W: w, Req: r}
	defaultreq := dns.TypeAAAA

	resp, err := d.Upstream.Lookup(markSynthesisLookup(ctx), req, req.Name(), defaultreq)

	if err != nil {
		return nil, false, err
	}

	if resp == nil {
		// Upstream.Lookup isn't expected to return (nil, nil), but guard
		// against it explicitly rather than let ServeDNS write a nil
		// message and then dereference msg.Rcode.
		return nil, false, errors.New("siit: upstream lookup returned no response")
	}

	if resp.Rcode != dns.RcodeSuccess {
		// Not a transport error — we got an answer, it's just SERVFAIL/
		// REFUSED/NXDOMAIN/etc. resp still carries the *internal* AAAA
		// question we issued, not the client's original A question.
		// RFC 6147 §5.4 requires the assembled response to carry the
		// original initiator's question/ID/transaction framing, so we
		// can't return resp as-is — rebuild the envelope from the
		// original request and copy over resp's RCODE, flags, and
		// authority/additional sections.
		return d.copyErrorResponse(r, resp), false, nil
	}

	out, synthesized := d.Synthesize(r, origResponse, resp)
	return out, synthesized, nil
}

// copyErrorResponse builds a response addressed to the client's original
// request — correct ID, Question, and QR/Opcode framing via SetReply — while
// carrying over the secondary AAAA lookup's RCODE, AA/RA/TC flags, answer,
// authority, and additional sections. Used when the internal AAAA lookup
// itself failed (SERVFAIL, NXDOMAIN, REFUSED, etc.) so the client never sees
// the internal AAAA question in reply to its A query.
func (d *SIIT) copyErrorResponse(origReq, resp *dns.Msg) *dns.Msg {
	ret := new(dns.Msg)
	ret.SetReply(origReq) // sets Id, Question, Opcode, RD/CD from origReq

	ret.Rcode = resp.Rcode
	ret.Authoritative = resp.Authoritative
	ret.RecursionAvailable = resp.RecursionAvailable
	ret.Truncated = resp.Truncated

	ret.Answer = resp.Answer
	ret.Ns = resp.Ns
	ret.Extra = resp.Extra

	return ret
}

// Synthesize merges the AAAA response and the records from the A response.
// The bool return reports whether at least one AAAA record was actually
// translated into a synthetic A record. false means the caller got back
// origResponse unchanged — nothing in the AAAA answer was mappable (no EAM
// entry, and the address wasn't in ipv6_prefix) — and this must not be
// counted as a translated request.
func (d *SIIT) Synthesize(origReq, origResponse, resp *dns.Msg) (*dns.Msg, bool) {
	ret := dns.Msg{}
	ret.SetReply(origReq)

	mappedAny := false

	ret.Authoritative = resp.Authoritative
	ret.RecursionAvailable = resp.RecursionAvailable
	ret.AuthenticatedData = false

	// persist truncated state of AAAA or A response
	ret.Truncated = resp.Truncated

	// 5.3.2: SIIT MUST pass the additional section unchanged
	ret.Extra = resp.Extra
	ret.Ns = resp.Ns

	// 5.1.7: The TTL is the minimum of the A RR and the SOA RR. If SOA is
	// unknown, then the TTL is the minimum of A TTL and 600
	SOATtl := uint32(600) // Default SOA record TTL
	for _, ns := range origResponse.Ns {
		if ns.Header().Rrtype == dns.TypeSOA {
			SOATtl = ns.Header().Ttl
		}
	}

	ret.Answer = make([]dns.RR, 0, len(resp.Answer))
	// convert A records to AAAA records
	// and vice-versa
	for _, rr := range resp.Answer {
		header := rr.Header()
		// 5.3.3: All other RR's MUST be returned unchanged
		if header.Rrtype != dns.TypeAAAA {
			ret.Answer = append(ret.Answer, rr)
			continue
		}

		if header.Rrtype == dns.TypeAAAA {
			a, mapped := to4(d.Eam4, d.IPv6Prefix, rr.(*dns.AAAA).AAAA)
			if !mapped {
				// No EAM entry and address isn't in ipv6_prefix — nothing to synthesize
				// for this record; skip it rather than emitting an empty-RDATA A record.
				continue
			}

			mappedAny = true

			// ttl is min of SOA TTL and A TTL
			ttl := min(rr.Header().Ttl, SOATtl)

			// Replace AAAA answer with a SIIT A answer
			ret.Answer = append(ret.Answer, &dns.A{
				Hdr: dns.RR_Header{
					Name:   header.Name,
					Rrtype: dns.TypeA,
					Class:  header.Class,
					Ttl:    ttl,
				},
				A: a.To16(),
			})
		}
	}

	if !mappedAny {
		return origResponse, false
	}

	return &ret, true
}

// extractIPv4 reverses CoreDNS's dns64 embedding logic: given a v6 address
// that was built by embedding a v4 address into prefix, it extracts that
// v4 address back out. prefix must be a valid NAT64 prefix length per
// RFC 6052 (/32, /40, /48, /56, /64, or /96).
func extractIPv4(v6 net.IP, prefix *net.IPNet) net.IP {
	n, _ := prefix.Mask.Size()
	v6 = v6.To16()

	addr := make([]byte, 4)
	i, j := n/8, 0 // skip the prefix bytes, we don't need them back

	for ; i < 8; i, j = i+1, j+1 {
		addr[j] = v6[i]
	}
	if i == 8 {
		i++ // skip the reserved "u" byte
	}
	for ; j < 4; i, j = i+1, j+1 {
		addr[j] = v6[i]
	}

	return net.IP(addr)
}

// to4 takes an IPv6 address and an eam and returns an IPv4 address.
func to4(eam map[string]net.IP, ipv6prefix *net.IPNet, addr net.IP) (net.IP, bool) {
	addr = addr.To16()
	if addr == nil || addr.To4() != nil {
		return nil, false
	}

	// RFC 7757 §3.3.2: search the EAM table first.
	if eam[addr.String()] != nil {
		v4 := eam[addr.String()]
		return v4, true
	}

	// Fall back to RFC 6052 algorithmic translation only if no EAM matched.
	if ipv6prefix.Contains(addr) {
		// RFC 6052 §2.2: byte 8 (bits 64-71, the "u" octet) is reserved and
		// MUST be zero. A correctly-configured prefix guarantees this for
		// its own bits (validated at setup time), but for prefix lengths
		// shorter than /96 that byte belongs to the address, not the
		// prefix, and an upstream AAAA answer isn't required to zero it.
		// Reject rather than silently translating from a malformed address.
		if addr[8] != 0 {
			return nil, false
		}
		v4 := extractIPv4(addr, ipv6prefix)
		return v4, true
	}

	return nil, false
}
