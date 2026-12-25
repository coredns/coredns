package file

import (
	"context"
	"strings"
	"testing"

	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

// TestLookupDNAME checks that a DNAME hides records below its owner, and that its signature is included in the answer.
func TestLookupDNAME(t *testing.T) {
	const (
		origin = "example.org."
		sig    = "dn.example.org. 500 IN RRSIG DNAME 13 3 500 20300101000000 20200101000000 12345 example.org. AAAA"
		db     = `@        500 IN SOA   ns root 1 7200 3600 1209600 3600
@        500 IN NS    ns.example.net.
dn       500 IN DNAME target
a.dn     500 IN A     192.0.2.1
a.target 500 IN A     192.0.2.2
` + sig + "\n"
	)
	zone, err := Parse(strings.NewReader(db), origin, "stdin", 0)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	tc := test.Case{
		Qname: "a.dn.example.org.", Qtype: dns.TypeA, Do: true,
		Answer: []dns.RR{
			test.CNAME("a.dn.example.org. 500 IN CNAME a.target.example.org."),
			test.A("a.target.example.org. 500 IN A 192.0.2.2"),
			test.DNAME("dn.example.org. 500 IN DNAME target.example.org."),
			test.RRSIG(sig),
		},
		Ns: []dns.RR{test.NS("example.org. 500 IN NS ns.example.net.")},
	}
	fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{origin: zone}, Names: []string{origin}}}
	rec := dnstest.NewRecorder(&test.ResponseWriter{})
	if _, err := fm.ServeDNS(context.TODO(), rec, tc.Msg()); err != nil {
		t.Fatalf("ServeDNS: %v", err)
	}
	if err := test.SortAndCheck(rec.Msg, tc); err != nil {
		t.Error(err)
	}
}

// TestLookupDNAMEDSAtZoneCut checks that DS query whose DNAME substitution lands on zone cut is answered by parent.
func TestLookupDNAMEDSAtZoneCut(t *testing.T) {
	const (
		origin = "example.org."
		ds     = "a.sub.example.org. 500 IN DS 10056 5 2 E4B05F87725FA86D9A64F1E53C3D0E6250946599DFE639C45955B0ED416CDDFA"
		db     = `@        500 IN SOA   ns root 1 7200 3600 1209600 3600
@        500 IN NS    ns.example.net.
a.sub    500 IN NS    ns.a.sub
ns.a.sub 500 IN A     192.0.2.1
lower    500 IN DNAME sub
upper    500 IN DNAME SUB
` + ds + "\n"
	)
	zone, err := Parse(strings.NewReader(db), origin, "stdin", 0)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	tcs := []test.Case{
		{
			Qname: "a.lower.example.org.", Qtype: dns.TypeDS,
			Answer: []dns.RR{
				test.CNAME("a.lower.example.org. 500 IN CNAME a.sub.example.org."),
				test.DS(ds),
				test.DNAME("lower.example.org. 500 IN DNAME sub.example.org."),
			},
			Ns: []dns.RR{test.NS("example.org. 500 IN NS ns.example.net.")},
		},
		{
			Qname: "a.upper.example.org.", Qtype: dns.TypeDS,
			Answer: []dns.RR{
				test.DS(ds),
				test.CNAME("a.upper.example.org. 500 IN CNAME a.SUB.example.org."),
				test.DNAME("upper.example.org. 500 IN DNAME SUB.example.org."),
			},
			Ns: []dns.RR{test.NS("example.org. 500 IN NS ns.example.net.")},
		},
	}
	fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{origin: zone}, Names: []string{origin}}}
	for _, tc := range tcs {
		t.Run(tc.Qname, func(t *testing.T) {
			rec := dnstest.NewRecorder(&test.ResponseWriter{})
			if _, err := fm.ServeDNS(context.TODO(), rec, tc.Msg()); err != nil {
				t.Fatalf("ServeDNS: %v", err)
			}
			if err := test.SortAndCheck(rec.Msg, tc); err != nil {
				t.Error(err)
			}
		})
	}
}

// longDNAMEtarget builds a DNAME target whose wire format length is exactly
// total octets, including the label length octets and the root label.
func longDNAMEtarget(total int) string {
	var labels []string
	for rem := total - 1; rem > 0; {
		l := min(rem, 63)
		if l == rem {
			// Leave one octet for this label's length byte.
			l--
		}
		labels = append(labels, strings.Repeat("b", l))
		rem -= l + 1
	}
	return strings.Join(labels, ".") + "."
}

// TestLookupDNAMEOverflow checks that a DNAME substitution that produces a
// name longer than 255 wire octets is answered with YXDOMAIN per RFC 6672
// section 2.2, keeping the DNAME record and its signature.
func TestLookupDNAMEOverflow(t *testing.T) {
	const (
		origin = "example.org."
		sig    = "dn.example.org. 500 IN RRSIG DNAME 13 3 500 20300101000000 20200101000000 12345 example.org. AAAA"
	)
	// A single "x." label adds two wire octets to the substituted name.
	target256 := longDNAMEtarget(254) // x. + target = 256 octets
	target255 := longDNAMEtarget(253) // x. + target = 255 octets

	tests := []struct {
		name      string
		target    string
		qtype     uint16
		do        bool
		wantRcode int
		wantCNAME bool
		wantSIG   bool
	}{
		{name: "A overflow", target: target256, qtype: dns.TypeA, wantRcode: dns.RcodeYXDomain},
		{name: "CNAME overflow", target: target256, qtype: dns.TypeCNAME, wantRcode: dns.RcodeYXDomain},
		{name: "A overflow with DNSSEC", target: target256, qtype: dns.TypeA, do: true, wantRcode: dns.RcodeYXDomain, wantSIG: true},
		{name: "CNAME at the limit", target: target255, qtype: dns.TypeCNAME, wantRcode: dns.RcodeSuccess, wantCNAME: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := `@        500 IN SOA   ns root 1 7200 3600 1209600 3600
@        500 IN NS    ns.example.net.
dn       500 IN DNAME ` + tt.target + "\n" + sig + "\n"
			zone, err := Parse(strings.NewReader(db), origin, "stdin", 0)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{origin: zone}, Names: []string{origin}}}
			rec := dnstest.NewRecorder(&test.ResponseWriter{})
			req := new(dns.Msg)
			req.SetQuestion("x.dn.example.org.", tt.qtype)
			if tt.do {
				req.SetEdns0(4096, true)
			}
			if _, err := fm.ServeDNS(context.TODO(), rec, req); err != nil {
				t.Fatalf("ServeDNS: %v", err)
			}

			if rec.Msg.Rcode != tt.wantRcode {
				t.Fatalf("rcode = %s, want %s", dns.RcodeToString[rec.Msg.Rcode], dns.RcodeToString[tt.wantRcode])
			}
			var hasDNAME, hasCNAME, hasSIG bool
			for _, rr := range rec.Msg.Answer {
				switch rr.(type) {
				case *dns.DNAME:
					hasDNAME = true
				case *dns.CNAME:
					hasCNAME = true
				case *dns.RRSIG:
					hasSIG = true
				}
			}
			if !hasDNAME {
				t.Error("response is missing the DNAME record")
			}
			if hasCNAME != tt.wantCNAME {
				t.Errorf("response has CNAME = %v, want %v", hasCNAME, tt.wantCNAME)
			}
			if hasSIG != tt.wantSIG {
				t.Errorf("response has RRSIG = %v, want %v", hasSIG, tt.wantSIG)
			}
			// Every returned answer must encode on the wire.
			if _, err := rec.Msg.Pack(); err != nil {
				t.Errorf("response failed to pack: %v", err)
			}
		})
	}
}

// yxdomainUpstream mimics the response of a lookup that reaches a DNAME whose
// substitution overflows, as another server would return it.
type yxdomainUpstream struct {
	dname *dns.DNAME
	sig   *dns.RRSIG
}

func (u yxdomainUpstream) Lookup(_ context.Context, state request.Request, name string, typ uint16) (*dns.Msg, error) {
	m := new(dns.Msg)
	m.SetQuestion(name, typ)
	m.Rcode = dns.RcodeYXDomain
	m.Answer = []dns.RR{u.dname}
	if state.Do() && u.sig != nil {
		m.Answer = append(m.Answer, u.sig)
	}
	return m, nil
}

// TestLookupDNAMEOverflowThroughAlias checks that YXDOMAIN returned by the
// lookup for a CNAME, wildcard CNAME or DNAME target is propagated instead of
// being reported as NOERROR.
func TestLookupDNAMEOverflowThroughAlias(t *testing.T) {
	const (
		origin = "example.org."
		sig    = "dn.example.org. 500 IN RRSIG DNAME 13 3 500 20300101000000 20200101000000 12345 example.org. AAAA"
		ns     = "example.org. 500 IN NS ns.example.net."
	)
	target256 := longDNAMEtarget(254) // x. + target = 256 octets
	db := `@        500 IN SOA   ns root 1 7200 3600 1209600 3600
@        500 IN NS    ns.example.net.
dn       500 IN DNAME ` + target256 + `
alias    500 IN CNAME x.dn
*.wild   500 IN CNAME x.dn
d1       500 IN DNAME y.dn
` + sig + "\n"
	zone, err := Parse(strings.NewReader(db), origin, "stdin", 0)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	zone.Upstream = yxdomainUpstream{
		dname: test.DNAME("dn.example.org. 500 IN DNAME " + target256),
		sig:   test.RRSIG(sig),
	}

	tests := []struct {
		name   string
		qname  string
		do     bool
		answer []dns.RR
	}{
		{
			name:  "CNAME",
			qname: "alias.example.org.",
			answer: []dns.RR{
				test.CNAME("alias.example.org. 500 IN CNAME x.dn.example.org."),
				test.DNAME("dn.example.org. 500 IN DNAME " + target256),
			},
		},
		{
			name:  "CNAME with DNSSEC",
			qname: "alias.example.org.",
			do:    true,
			answer: []dns.RR{
				test.CNAME("alias.example.org. 500 IN CNAME x.dn.example.org."),
				test.DNAME("dn.example.org. 500 IN DNAME " + target256),
				test.RRSIG(sig),
			},
		},
		{
			name:  "wildcard CNAME",
			qname: "foo.wild.example.org.",
			answer: []dns.RR{
				test.DNAME("dn.example.org. 500 IN DNAME " + target256),
				test.CNAME("foo.wild.example.org. 500 IN CNAME x.dn.example.org."),
			},
		},
		{
			name:  "another DNAME",
			qname: "x.d1.example.org.",
			answer: []dns.RR{
				test.DNAME("d1.example.org. 500 IN DNAME y.dn.example.org."),
				test.DNAME("dn.example.org. 500 IN DNAME " + target256),
				test.CNAME("x.d1.example.org. 500 IN CNAME x.y.dn.example.org."),
			},
		},
	}
	fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{origin: zone}, Names: []string{origin}}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := dnstest.NewRecorder(&test.ResponseWriter{})
			req := new(dns.Msg)
			req.SetQuestion(tt.qname, dns.TypeA)
			if tt.do {
				req.SetEdns0(4096, true)
			}
			if _, err := fm.ServeDNS(context.TODO(), rec, req); err != nil {
				t.Fatalf("ServeDNS: %v", err)
			}
			want := test.Case{
				Rcode:  dns.RcodeYXDomain,
				Answer: tt.answer,
				Ns:     []dns.RR{test.NS(ns)},
			}
			if err := test.SortAndCheck(rec.Msg, want); err != nil {
				t.Error(err)
			}
			if !rec.Msg.Authoritative {
				t.Error("response is not authoritative")
			}
			if _, err := rec.Msg.Pack(); err != nil {
				t.Errorf("response failed to pack: %v", err)
			}
		})
	}
}
