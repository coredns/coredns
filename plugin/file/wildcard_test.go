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

// these examples don't have an additional opt RR set, because that's gets added by the server.
var wildcardTestCases = []test.Case{
	{
		Qname: "wild.dnssex.nl.", Qtype: dns.TypeTXT,
		Answer: []dns.RR{
			test.TXT(`wild.dnssex.nl.	1800	IN	TXT	"Doing It Safe Is Better"`),
		},
		Ns: dnssexAuth[:len(dnssexAuth)-1], // remove RRSIG on the end
	},
	{
		Qname: "a.wild.dnssex.nl.", Qtype: dns.TypeTXT,
		Answer: []dns.RR{
			test.TXT(`a.wild.dnssex.nl.	1800	IN	TXT	"Doing It Safe Is Better"`),
		},
		Ns: dnssexAuth[:len(dnssexAuth)-1], // remove RRSIG on the end
	},
	{
		Qname: "wild.dnssex.nl.", Qtype: dns.TypeTXT, Do: true,
		Answer: []dns.RR{
			test.RRSIG("wild.dnssex.nl.	1800	IN	RRSIG	TXT 8 2 1800 20160428190224 20160329190224 14460 dnssex.nl. FUZSTyvZfeuuOpCm"),
			test.TXT(`wild.dnssex.nl.	1800	IN	TXT	"Doing It Safe Is Better"`),
		},
		Ns: append([]dns.RR{
			test.NSEC("a.dnssex.nl.	14400	IN	NSEC	www.dnssex.nl. A AAAA RRSIG NSEC"),
			test.RRSIG("a.dnssex.nl.	14400	IN	RRSIG	NSEC 8 3 14400 20160428190224 20160329190224 14460 dnssex.nl. S+UMs2ySgRaaRY"),
		}, dnssexAuth...),
	},
	{
		Qname: "a.wild.dnssex.nl.", Qtype: dns.TypeTXT, Do: true,
		Answer: []dns.RR{
			test.RRSIG("a.wild.dnssex.nl.	1800	IN	RRSIG	TXT 8 2 1800 20160428190224 20160329190224 14460 dnssex.nl. FUZSTyvZfeuuOpCm"),
			test.TXT(`a.wild.dnssex.nl.	1800	IN	TXT	"Doing It Safe Is Better"`),
		},
		Ns: append([]dns.RR{
			test.NSEC("a.dnssex.nl.	14400	IN	NSEC	www.dnssex.nl. A AAAA RRSIG NSEC"),
			test.RRSIG("a.dnssex.nl.	14400	IN	RRSIG	NSEC 8 3 14400 20160428190224 20160329190224 14460 dnssex.nl. S+UMs2ySgRaaRY"),
		}, dnssexAuth...),
	},
	// nodata responses
	{
		Qname: "wild.dnssex.nl.", Qtype: dns.TypeSRV,
		Ns: []dns.RR{
			test.SOA(`dnssex.nl.	1800	IN	SOA	linode.atoom.net. miek.miek.nl. 1459281744 14400 3600 604800 14400`),
		},
	},
	{
		Qname: "wild.dnssex.nl.", Qtype: dns.TypeSRV, Do: true,
		Ns: []dns.RR{
			test.NSEC(`*.dnssex.nl.	14400	IN	NSEC	a.dnssex.nl. TXT RRSIG NSEC`),
			test.RRSIG(`*.dnssex.nl.	14400	IN	RRSIG	NSEC 8 2 14400 20160428190224 20160329190224 14460 dnssex.nl. os6INm6q2eXknD5z8TaaDOV+Ge/Ko+2dXnKP+J1fqJzafXJVH1F0nDrcXmMlR6jlBHA=`),
			test.NSEC(`a.dnssex.nl.	14400	IN	NSEC	www.dnssex.nl. A AAAA RRSIG NSEC`),
			test.RRSIG(`a.dnssex.nl.	14400	IN	RRSIG	NSEC 8 3 14400 20160428190224 20160329190224 14460 dnssex.nl. S+UMs2ySgRaaRY`),
			test.RRSIG(`dnssex.nl.	1800	IN	RRSIG	SOA 8 2 1800 20160428190224 20160329190224 14460 dnssex.nl. CA/Y3m9hCOiKC/8ieSOv8SeP964Bq++lyH8BZJcTaabAsERs4xj5PRtcxicwQXZiF8fYUCpROlUS0YR8Cdw=`),
			test.SOA(`dnssex.nl.	1800	IN	SOA	linode.atoom.net. miek.miek.nl. 1459281744 14400 3600 604800 14400`),
		},
	},
	{
		// The NSEC of the wildcard also denies the name itself.
		Qname: "0.dnssex.nl.", Qtype: dns.TypeSRV, Do: true,
		Ns: []dns.RR{
			test.NSEC(`*.dnssex.nl.	14400	IN	NSEC	a.dnssex.nl. TXT RRSIG NSEC`),
			test.RRSIG(`*.dnssex.nl.	14400	IN	RRSIG	NSEC 8 2 14400 20160428190224 20160329190224 14460 dnssex.nl. os6INm6q2eXknD5z8TaaDOV+Ge/Ko+2dXnKP+J1fqJzafXJVH1F0nDrcXmMlR6jlBHA=`),
			test.RRSIG(`dnssex.nl.	1800	IN	RRSIG	SOA 8 2 1800 20160428190224 20160329190224 14460 dnssex.nl. CA/Y3m9hCOiKC/8ieSOv8SeP964Bq++lyH8BZJcTaabAsERs4xj5PRtcxicwQXZiF8fYUCpROlUS0YR8Cdw=`),
			test.SOA(`dnssex.nl.	1800	IN	SOA	linode.atoom.net. miek.miek.nl. 1459281744 14400 3600 604800 14400`),
		},
	},
}

var dnssexAuth = []dns.RR{
	test.NS("dnssex.nl.	1800	IN	NS	linode.atoom.net."),
	test.NS("dnssex.nl.	1800	IN	NS	ns-ext.nlnetlabs.nl."),
	test.NS("dnssex.nl.	1800	IN	NS	omval.tednet.nl."),
	test.RRSIG("dnssex.nl.	1800	IN	RRSIG	NS 8 2 1800 20160428190224 20160329190224 14460 dnssex.nl. dLIeEvP86jj5ndkcLzhgvWixTABjWAGRTGQsPsVDFXsGMf9TGGC9FEomgkCVeNC0="),
}

func TestLookupWildcard(t *testing.T) {
	zone, err := Parse(strings.NewReader(dbDnssexNLSigned), testzone1, "stdin", 0)
	if err != nil {
		t.Fatalf("Expect no error when reading zone, got %q", err)
	}

	fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{testzone1: zone}, Names: []string{testzone1}}}
	ctx := context.TODO()

	for _, tc := range wildcardTestCases {
		m := tc.Msg()

		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		_, err := fm.ServeDNS(ctx, rec, m)
		if err != nil {
			t.Errorf("Expected no error, got %v", err)
			return
		}

		resp := rec.Msg
		if err := test.SortAndCheck(resp, tc); err != nil {
			t.Error(err)
		}
	}
}

var wildcardDoubleTestCases = []test.Case{
	{
		Qname: "wild.w.example.org.", Qtype: dns.TypeTXT,
		Answer: []dns.RR{
			test.TXT(`wild.w.example.org. IN	TXT	"Wildcard"`),
		},
		Ns: exampleAuth,
	},
	{
		Qname: "wild.c.example.org.", Qtype: dns.TypeTXT,
		Answer: []dns.RR{
			test.TXT(`wild.c.example.org. IN	TXT	"c Wildcard"`),
		},
		Ns: exampleAuth,
	},
	{
		Qname: "wild.d.example.org.", Qtype: dns.TypeTXT,
		Answer: []dns.RR{
			test.TXT(`alias.example.org. IN	TXT	"Wildcard CNAME expansion"`),
			test.CNAME(`wild.d.example.org. IN	CNAME	alias.example.org`),
		},
		Ns: exampleAuth,
	},
	{
		Qname: "alias.example.org.", Qtype: dns.TypeTXT,
		Answer: []dns.RR{
			test.TXT(`alias.example.org. IN	TXT	"Wildcard CNAME expansion"`),
		},
		Ns: exampleAuth,
	},
}

var exampleAuth = []dns.RR{
	test.NS("example.org.	3600	IN	NS	a.iana-servers.net."),
	test.NS("example.org.	3600	IN	NS	b.iana-servers.net."),
}

func TestLookupDoubleWildcard(t *testing.T) {
	zone, err := Parse(strings.NewReader(exampleOrg), "example.org.", "stdin", 0)
	if err != nil {
		t.Fatalf("Expect no error when reading zone, got %q", err)
	}

	fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{"example.org.": zone}, Names: []string{"example.org."}}}
	ctx := context.TODO()

	for _, tc := range wildcardDoubleTestCases {
		m := tc.Msg()

		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		_, err := fm.ServeDNS(ctx, rec, m)
		if err != nil {
			t.Errorf("Expected no error, got %v", err)
			return
		}

		resp := rec.Msg
		if err := test.SortAndCheck(resp, tc); err != nil {
			t.Error(err)
		}
	}
}

func TestReplaceWithAsteriskLabel(t *testing.T) {
	tests := []struct {
		in, out string
	}{
		{".", ""},
		{"miek.nl.", "*.nl."},
		{"www.miek.nl.", "*.miek.nl."},
	}

	for _, tc := range tests {
		got := replaceWithAsteriskLabel(tc.in)
		if got != tc.out {
			t.Errorf("Expected to be %s, got %s", tc.out, got)
		}
	}
}

var apexWildcardTestCases = []test.Case{
	{
		Qname: "foo.example.org.", Qtype: dns.TypeA,
		Answer: []dns.RR{test.A(`foo.example.org. 3600	IN	A 127.0.0.54`)},
		Ns:     []dns.RR{test.NS(`example.org. 3600 IN NS b.iana-servers.net.`)},
	},
	{
		Qname: "bar.example.org.", Qtype: dns.TypeA,
		Answer: []dns.RR{test.A(`bar.example.org. 3600	IN	A 127.0.0.53`)},
		Ns:     []dns.RR{test.NS(`example.org. 3600 IN NS b.iana-servers.net.`)},
	},
	{
		// Only SOA and NS are at the apex, so no name in the tree sorts before "!".
		Qname: "!.example.org.", Qtype: dns.TypeAAAA, Do: true,
		Ns: []dns.RR{test.SOA(`example.org. 3600 IN SOA sns.dns.icann.org. noc.dns.icann.org. 2015082541 7200 3600 1209600 3600`)},
	},
}

func TestLookupApexWildcard(t *testing.T) {
	const name = "example.org."
	zone, err := Parse(strings.NewReader(apexWildcard), name, "stdin", 0)
	if err != nil {
		t.Fatalf("Expect no error when reading zone, got %q", err)
	}

	fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{name: zone}, Names: []string{name}}}
	ctx := context.TODO()

	for _, tc := range apexWildcardTestCases {
		m := tc.Msg()

		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		_, err := fm.ServeDNS(ctx, rec, m)
		if err != nil {
			t.Errorf("Expected no error, got %v", err)
			return
		}

		resp := rec.Msg
		if err := test.SortAndCheck(resp, tc); err != nil {
			t.Error(err)
		}
	}
}

var multiWildcardTestCases = []test.Case{
	{
		Qname: "foo.example.org.", Qtype: dns.TypeA,
		Answer: []dns.RR{test.A(`foo.example.org. 3600	IN	A 127.0.0.54`)},
		Ns:     []dns.RR{test.NS(`example.org. 3600 IN NS b.iana-servers.net.`)},
	},
	{
		Qname: "bar.example.org.", Qtype: dns.TypeA,
		Answer: []dns.RR{test.A(`bar.example.org. 3600	IN	A 127.0.0.53`)},
		Ns:     []dns.RR{test.NS(`example.org. 3600 IN NS b.iana-servers.net.`)},
	},
	{
		Qname: "bar.intern.example.org.", Qtype: dns.TypeA,
		Answer: []dns.RR{test.A(`bar.intern.example.org. 3600	IN	A 127.0.1.52`)},
		Ns:     []dns.RR{test.NS(`example.org. 3600 IN NS b.iana-servers.net.`)},
	},
}

func TestLookupMultiWildcard(t *testing.T) {
	const name = "example.org."
	zone, err := Parse(strings.NewReader(doubleWildcard), name, "stdin", 0)
	if err != nil {
		t.Fatalf("Expect no error when reading zone, got %q", err)
	}

	fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{name: zone}, Names: []string{name}}}
	ctx := context.TODO()

	for _, tc := range multiWildcardTestCases {
		m := tc.Msg()

		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		_, err := fm.ServeDNS(ctx, rec, m)
		if err != nil {
			t.Errorf("Expected no error, got %v", err)
			return
		}

		resp := rec.Msg
		if err := test.SortAndCheck(resp, tc); err != nil {
			t.Error(err)
		}
	}
}

const exampleOrg = `; example.org test file
$TTL 3600
example.org.		IN	SOA	sns.dns.icann.org. noc.dns.icann.org. 2015082541 7200 3600 1209600 3600
example.org.		IN	NS	b.iana-servers.net.
example.org.		IN	NS	a.iana-servers.net.
example.org.		IN	A	127.0.0.1
example.org.		IN	A	127.0.0.2
*.w.example.org.        IN      TXT     "Wildcard"
a.b.c.w.example.org.    IN      TXT     "Not a wildcard"
*.c.example.org.        IN      TXT     "c Wildcard"
*.d.example.org.        IN      CNAME   alias.example.org.
alias.example.org.      IN      TXT     "Wildcard CNAME expansion"
`

const apexWildcard = `; example.org test file with wildcard at apex
$TTL 3600
example.org.		IN	SOA	sns.dns.icann.org. noc.dns.icann.org. 2015082541 7200 3600 1209600 3600
example.org.		IN	NS	b.iana-servers.net.
*.example.org.          IN      A       127.0.0.53
foo.example.org.        IN      A       127.0.0.54
`

const doubleWildcard = `; example.org test file with wildcard at apex
$TTL 3600
example.org.		IN	SOA	sns.dns.icann.org. noc.dns.icann.org. 2015082541 7200 3600 1209600 3600
example.org.		IN	NS	b.iana-servers.net.
*.example.org.          IN      A       127.0.0.53
*.intern.example.org.   IN      A       127.0.1.52
foo.example.org.        IN      A       127.0.0.54
`

// Wildcard-synthesized answers must run additional-section processing for
// MX/SRV/SVCB/HTTPS targets, just like non-wildcard answers do.
// See https://github.com/coredns/coredns/issues/6629.
const dbWildcardAdditional = `
$TTL 30M
$ORIGIN example.org.
@	IN SOA	ns.example.org. admin.example.org. 2024010100 14400 3600 604800 14400
	IN NS	ns.example.org.
ns	IN A	192.0.2.1
mail	IN A	192.0.2.10
	IN AAAA	2001:db8::10
*.wild	IN MX	10 mail.example.org.
`

const testWildcardAdditionalOrigin = "example.org."

var wildcardAdditionalTestCases = []test.Case{
	{
		// Wildcard-synthesized MX answer includes glue (A/AAAA) for the
		// in-bailiwick target in the additional section.
		Qname: "foo.wild.example.org.", Qtype: dns.TypeMX,
		Answer: []dns.RR{
			test.MX("foo.wild.example.org. 1800 IN MX 10 mail.example.org."),
		},
		Ns: []dns.RR{
			test.NS("example.org. 1800 IN NS ns.example.org."),
		},
		Extra: []dns.RR{
			test.A("mail.example.org. 1800 IN A 192.0.2.10"),
			test.AAAA("mail.example.org. 1800 IN AAAA 2001:db8::10"),
		},
	},
}

func TestLookupWildcardAdditional(t *testing.T) {
	zone, err := Parse(strings.NewReader(dbWildcardAdditional), testWildcardAdditionalOrigin, "stdin", 0)
	if err != nil {
		t.Fatalf("Expected no error when reading zone, got %q", err)
	}

	fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{testWildcardAdditionalOrigin: zone}, Names: []string{testWildcardAdditionalOrigin}}}
	ctx := context.TODO()

	for _, tc := range wildcardAdditionalTestCases {
		m := tc.Msg()

		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		if _, err := fm.ServeDNS(ctx, rec, m); err != nil {
			t.Errorf("Expected no error for %q/%d, got %v", tc.Qname, tc.Qtype, err)
			continue
		}

		if err := test.SortAndCheck(rec.Msg, tc); err != nil {
			t.Errorf("Test %q/%d: %v", tc.Qname, tc.Qtype, err)
		}
	}
}

const closerENTWildcard = `; example.org test file with a wildcard and a deeper empty non-terminal
$TTL 3600
example.org.             IN     SOA     sns.dns.icann.org. noc.dns.icann.org. 2015082541 7200 3600 1209600 3600
example.org.             IN     NS      b.iana-servers.net.
*.example.org.           IN     A       127.0.0.53
real.deeper.example.org. IN     A       127.0.0.54
`

var closerENTWildcardTestCases = []test.Case{
	// deeper.example.org. is an empty non-terminal (real.deeper.example.org.
	// exists below it), so it is a closer encloser than the wildcard's parent
	// example.org. A name under it with no record and no *.deeper.example.org.
	// wildcard is an NXDOMAIN, not the *.example.org. wildcard.
	{
		Qname: "nonexistent.deeper.example.org.", Qtype: dns.TypeA,
		Rcode: dns.RcodeNameError,
		Ns: []dns.RR{
			test.SOA(`example.org. 3600 IN SOA sns.dns.icann.org. noc.dns.icann.org. 2015082541 7200 3600 1209600 3600`),
		},
	},
	// No closer empty non-terminal between example.org. and the queried name, so
	// the wildcard still applies exactly as before.
	{
		Qname: "nonexistent.example.org.", Qtype: dns.TypeA,
		Answer: []dns.RR{test.A(`nonexistent.example.org. 3600 IN A 127.0.0.53`)},
		Ns:     []dns.RR{test.NS(`example.org. 3600 IN NS b.iana-servers.net.`)},
	},
}

func TestLookupWildcardRespectsCloserEmptyNonTerminal(t *testing.T) {
	const name = "example.org."
	zone, err := Parse(strings.NewReader(closerENTWildcard), name, "stdin", 0)
	if err != nil {
		t.Fatalf("Expect no error when reading zone, got %q", err)
	}

	fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{name: zone}, Names: []string{name}}}
	ctx := context.TODO()

	for _, tc := range closerENTWildcardTestCases {
		m := tc.Msg()

		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		_, err := fm.ServeDNS(ctx, rec, m)
		if err != nil {
			t.Errorf("Expected no error, got %v", err)
			return
		}

		resp := rec.Msg
		if err := test.SortAndCheck(resp, tc); err != nil {
			t.Error(err)
		}
	}
}

const emptyNonTerminalWildcard = `; example.org test file with an empty non-terminal wildcard
$TTL 3600
example.org.             IN     SOA     ns.example.org. hostmaster.example.org. 1 7200 3600 1209600 3600
example.org.             IN     NS      ns.example.org.
f.*.e.example.org.       IN     A       192.0.2.1
t.e.example.org.         IN     A       192.0.2.2
real.deep.e.example.org. IN     A       192.0.2.3
*.ordinary.example.org.  IN     A       192.0.2.4
`

var emptyNonTerminalWildcardTestCases = []test.Case{
	{
		Qname: "something.e.example.org.", Qtype: dns.TypeA,
		Ns: []dns.RR{
			test.SOA(`example.org. 3600 IN SOA ns.example.org. hostmaster.example.org. 1 7200 3600 1209600 3600`),
		},
	},
	{
		Qname: "something.e.example.org.", Qtype: dns.TypeAAAA,
		Ns: []dns.RR{
			test.SOA(`example.org. 3600 IN SOA ns.example.org. hostmaster.example.org. 1 7200 3600 1209600 3600`),
		},
	},
	{
		Qname: "something.somewhere.e.example.org.", Qtype: dns.TypeA,
		Ns: []dns.RR{
			test.SOA(`example.org. 3600 IN SOA ns.example.org. hostmaster.example.org. 1 7200 3600 1209600 3600`),
		},
	},
	{
		Qname:  "f.*.e.example.org.",
		Qtype:  dns.TypeA,
		Answer: []dns.RR{test.A(`f.*.e.example.org. 3600 IN A 192.0.2.1`)},
		Ns:     []dns.RR{test.NS(`example.org. 3600 IN NS ns.example.org.`)},
	},
	{
		// *.e.example.org. is the closest encloser, not a source of synthesis for its own descendants.
		Qname: "missing.*.e.example.org.", Qtype: dns.TypeA,
		Rcode: dns.RcodeNameError,
		Ns: []dns.RR{
			test.SOA(`example.org. 3600 IN SOA ns.example.org. hostmaster.example.org. 1 7200 3600 1209600 3600`),
		},
	},
	{
		// deep.e.example.org. is a closer empty non-terminal, so *.e.example.org. does not apply.
		Qname: "missing.deep.e.example.org.", Qtype: dns.TypeA,
		Rcode: dns.RcodeNameError,
		Ns: []dns.RR{
			test.SOA(`example.org. 3600 IN SOA ns.example.org. hostmaster.example.org. 1 7200 3600 1209600 3600`),
		},
	},
	{
		Qname:  "something.ordinary.example.org.",
		Qtype:  dns.TypeA,
		Answer: []dns.RR{test.A(`something.ordinary.example.org. 3600 IN A 192.0.2.4`)},
		Ns:     []dns.RR{test.NS(`example.org. 3600 IN NS ns.example.org.`)},
	},
}

func TestLookupEmptyNonTerminalWildcard(t *testing.T) {
	const name = "example.org."
	zone, err := Parse(strings.NewReader(emptyNonTerminalWildcard), name, "stdin", 0)
	if err != nil {
		t.Fatalf("Expect no error when reading zone, got %q", err)
	}

	fm := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{name: zone}, Names: []string{name}}}
	ctx := context.TODO()

	for _, tc := range emptyNonTerminalWildcardTestCases {
		m := tc.Msg()

		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		if _, err := fm.ServeDNS(ctx, rec, m); err != nil {
			t.Errorf("Expected no error for %q/%d, got %v", tc.Qname, tc.Qtype, err)
			continue
		}

		if err := test.SortAndCheck(rec.Msg, tc); err != nil {
			t.Errorf("Test %q/%d: %v", tc.Qname, tc.Qtype, err)
		}
	}

	tc := emptyNonTerminalWildcardTestCases[0]
	state := request.Request{W: &test.ResponseWriter{}, Req: tc.Msg()}
	if _, _, _, result := zone.Lookup(ctx, state, tc.Qname); result != NoData {
		t.Errorf("Expected NoData result for empty non-terminal wildcard, got %v", result)
	}
}

const signedWildcardCNAME = `
$ORIGIN example.org.
$TTL 3600
@       IN SOA   ns hostmaster 1 7200 3600 1209600 3600
@       IN RRSIG SOA 13 2 3600 20370101000000 20260101000000 1 example.org. AAAA
@       IN NS    ns
@       IN RRSIG NS 13 2 3600 20370101000000 20260101000000 1 example.org. AAAA
@       IN NSEC  host NS SOA RRSIG NSEC
@       IN RRSIG NSEC 13 2 3600 20370101000000 20260101000000 1 example.org. AAAA
host    IN A     192.0.2.1
host    IN RRSIG A 13 3 3600 20370101000000 20260101000000 1 example.org. AAAA
host    IN NSEC  sub A RRSIG NSEC
host    IN RRSIG NSEC 13 3 3600 20370101000000 20260101000000 1 example.org. AAAA
sub     IN NS    ns.sub
sub     IN NSEC  *.wild NS RRSIG NSEC
sub     IN RRSIG NSEC 13 3 3600 20370101000000 20260101000000 1 example.org. AAAA
*.wild  IN CNAME host
*.wild  IN RRSIG CNAME 13 3 3600 20370101000000 20260101000000 1 example.org. AAAA
*.wild  IN NSEC  d.wild CNAME RRSIG NSEC
*.wild  IN RRSIG NSEC 13 3 3600 20370101000000 20260101000000 1 example.org. AAAA
d.wild  IN A     192.0.2.2
d.wild  IN RRSIG A 13 4 3600 20370101000000 20260101000000 1 example.org. AAAA
d.wild  IN NSEC  *.zone A RRSIG NSEC
d.wild  IN RRSIG NSEC 13 4 3600 20370101000000 20260101000000 1 example.org. AAAA
*.zone  IN CNAME www.sub
*.zone  IN RRSIG CNAME 13 3 3600 20370101000000 20260101000000 1 example.org. AAAA
*.zone  IN NSEC  @ CNAME RRSIG NSEC
*.zone  IN RRSIG NSEC 13 3 3600 20370101000000 20260101000000 1 example.org. AAAA
`

// A signed answer synthesized from a wildcard CNAME needs the signature of the CNAME under the name
// that was asked for, and the NSEC that says this name does not exist.
func TestLookupWildcardCNAMEDNSSEC(t *testing.T) {
	const name = "example.org."
	zone, err := Parse(strings.NewReader(signedWildcardCNAME), name, "stdin", 0)
	if err != nil {
		t.Fatalf("Expect no error when reading zone, got %q", err)
	}

	tests := []struct {
		qname  string
		do     bool
		result Result
		nsec   string // owner of the NSEC that covers qname
	}{
		{"a.wild.example.org.", true, Success, "*.wild.example.org."},
		{"e.wild.example.org.", true, Success, "d.wild.example.org."},
		{"e.wild.example.org.", false, Success, ""},
		{"a.zone.example.org.", true, Delegation, "*.zone.example.org."},
	}

	for _, tc := range tests {
		m := new(dns.Msg)
		m.SetQuestion(tc.qname, dns.TypeA)
		m.SetEdns0(4096, tc.do)
		state := request.Request{W: &test.ResponseWriter{}, Req: m}

		answer, ns, _, result := zone.Lookup(context.TODO(), state, tc.qname)
		if result != tc.result {
			t.Errorf("%s (do=%t): expected result %d, got %d", tc.qname, tc.do, tc.result, result)
		}

		sigOwner := ""
		for _, rr := range answer {
			if sig, ok := rr.(*dns.RRSIG); ok && sig.TypeCovered == dns.TypeCNAME {
				sigOwner = sig.Hdr.Name
			}
		}
		expectedOwner := ""
		if tc.do {
			expectedOwner = tc.qname
		}
		if sigOwner != expectedOwner {
			t.Errorf("%s (do=%t): expected CNAME signature owner %q, got %q", tc.qname, tc.do, expectedOwner, sigOwner)
		}

		nsec, nsecSig := "", ""
		for _, rr := range ns {
			switch x := rr.(type) {
			case *dns.NSEC:
				nsec = x.Hdr.Name
			case *dns.RRSIG:
				if x.TypeCovered == dns.TypeNSEC {
					nsecSig = x.Hdr.Name
				}
			}
		}
		if nsec != tc.nsec || nsecSig != tc.nsec {
			t.Errorf("%s (do=%t): expected NSEC and signature of %q, got %q and %q", tc.qname, tc.do, tc.nsec, nsec, nsecSig)
		}
	}
}
