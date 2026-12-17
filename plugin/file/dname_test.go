package file

import (
	"context"
	"strings"
	"testing"

	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/test"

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
