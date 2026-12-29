package file

import (
	"strconv"
	"strings"
	"testing"

	"github.com/miekg/dns"
)

const insertTestDB = `
example. 500 IN SOA ns1.example. root.example. 1 6048 4000 2419200 6048
example. 500 IN NS  ns1.example.
`

func newZoneWithRR(tb testing.TB, rr string) *Zone {
	tb.Helper()

	_, err := dns.NewRR(rr)
	if err != nil {
		tb.Fatalf("Invalid RR: %v", err)
	}
	z, err := Parse(strings.NewReader(insertTestDB+rr+"\n"), "example.", "stdin", 0)
	if err != nil {
		tb.Fatalf("Parse: %v", err)
	}
	return z
}

func lookupRR[T dns.RR](tb testing.TB, z *Zone, owner string) T {
	tb.Helper()

	elem, ok := z.Search(owner)
	if !ok {
		tb.Fatalf("%s not in tree", owner)
	}
	var got []T
	for _, rr := range elem.All() {
		if x, ok := rr.(T); ok {
			got = append(got, x)
		}
	}
	if len(got) != 1 {
		tb.Fatalf("Expected one %T at %s, got %v", *new(T), owner, elem.All())
	}
	if n := got[0].Header().Name; n != owner {
		tb.Errorf("Expected %q, got %q", owner, n)
	}
	return got[0]
}

func TestZoneInsertOwnerNormalization(t *testing.T) {
	tcs := []struct{ owner, want string }{
		{`CAFE.example.`, `cafe.example.`},
		{`\067\065\070\069.example.`, `cafe.example.`},
		{`Home\032Media.example.`, `home\ media.example.`},
		{`a\046b.example.`, `a\.b.example.`},
		{`a\092b.example.`, `a\\b.example.`},
		{`\064\065\090\091.example.`, `\@az[.example.`},
		{`CAFÉ.example.`, `caf\195\137.example.`},
		{`\000\127.example.`, `\000\127.example.`},
		{`\042.example.`, `*.example.`},
		{`Caf\195\169.example.`, `caf\195\169.example.`},
		{`CAF\195\137.example.`, `caf\195\137.example.`},
	}
	for _, tc := range tcs {
		t.Run(tc.owner, func(t *testing.T) {
			z := newZoneWithRR(t, tc.owner+" A 192.0.2.1")
			lookupRR[*dns.A](t, z, tc.want)
		})
	}
}

func TestZoneInsertNSRDATANormalization(t *testing.T) {
	tcs := []struct {
		owner, ns, want string
		apex            bool
	}{
		{`sub.example.`, `NS1.Other.`, `ns1.other.`, false},
		{`sub.example.`, `\078\083.other.`, `ns.other.`, false},
		{`sub.example.`, `a\046b.other.`, `a\.b.other.`, false},
		{`sub.example.`, `NS`, `ns.example.`, false},
		{`EXAMPLE.`, `NS2.Other.`, `ns2.other.`, true},
		{`\101xample.`, `ns2.other.`, `ns2.other.`, true},
		{`sub.example.`, `CAFÉ.Other.`, `caf\195\137.other.`, false},
		{`sub.example.`, `Caf\195\169.Other.`, `caf\195\169.other.`, false},
	}
	for _, tc := range tcs {
		t.Run(tc.owner+" NS "+tc.ns, func(t *testing.T) {
			z := newZoneWithRR(t, tc.owner+" NS "+tc.ns)
			var got *dns.NS
			if tc.apex {
				if len(z.NS) != 2 {
					t.Fatalf("Expected 2 NS, got %v", z.NS)
				}
				got = z.NS[1].(*dns.NS)
				if got.Hdr.Name != z.origin {
					t.Errorf("Expected Name=%q, got %q", z.origin, got.Hdr.Name)
				}
				if elem, ok := z.Search(z.origin); ok && len(elem.Type(dns.TypeNS)) > 0 {
					t.Errorf("Expected no NS in tree, got %v", elem.Type(dns.TypeNS))
				}
			} else {
				got = lookupRR[*dns.NS](t, z, `sub.example.`)
			}
			if got.Ns != tc.want {
				t.Errorf("Expected NS=%q, got %q", tc.want, got.Ns)
			}
		})
	}
}

func TestZoneInsertSOARDATANormalization(t *testing.T) {
	tcs := []struct{ rr, ns, mbox string }{
		{`example. SOA NS1.Example. John\.Doe.Example. 2 6048 4000 2419200 6048`, `ns1.example.`, `john\.doe.example.`},
		{`EXAMPLE. SOA ns1.example. John\046Doe.example. 2 6048 4000 2419200 6048`, `ns1.example.`, `john\.doe.example.`},
		{`example. SOA CAFÉ.Example. Jörg\.Müller.Example. 2 6048 4000 2419200 6048`, `caf\195\137.example.`, `j\195\182rg\.m\195\188ller.example.`},
		{`example. SOA Caf\195\169.Example. J\195\150RG.Example. 2 6048 4000 2419200 6048`, `caf\195\169.example.`, `j\195\150rg.example.`},
	}
	for _, tc := range tcs {
		t.Run(tc.rr, func(t *testing.T) {
			s := newZoneWithRR(t, tc.rr).SOA
			if s.Hdr.Name != `example.` {
				t.Errorf("Expected %q, got %q", `example.`, s.Hdr.Name)
			}
			if s.Ns != tc.ns {
				t.Errorf("Expected NS=%q, got %q", tc.ns, s.Ns)
			}
			if s.Mbox != tc.mbox {
				t.Errorf("Expected Mbox=%q, got %q", tc.mbox, s.Mbox)
			}
		})
	}
}

func TestZoneInsertSRVRDATANormalization(t *testing.T) {
	tcs := []struct{ rdata, want string }{
		{`0 0 445 cafe.example.`, `cafe.example.`},
		{`0 0 445 CAFE.example.`, `CAFE.example.`},
		{`0 0 445 \099\097\102\101.example.`, `cafe.example.`},
		{`0 0 445 \067\065\070\069.example.`, `CAFE.example.`},
		{`0 0 445 café.example.`, `caf\195\169.example.`},
		{`0 0 445 caf\195\169.example.`, `caf\195\169.example.`},
		{`0 0 445 Home\032Media.example.`, `Home\ Media.example.`},
		{`0 0 445 Samba`, `Samba.example.`},
		{`0 0 0 .`, `.`},
		{`0 0 445 CAFÉ.example.`, `CAF\195\137.example.`},
		{`0 0 445 CAF\195\137.example.`, `CAF\195\137.example.`},
	}
	for _, tc := range tcs {
		t.Run(tc.rdata, func(t *testing.T) {
			z := newZoneWithRR(t, "example. SRV "+tc.rdata)
			if got := lookupRR[*dns.SRV](t, z, "example.").Target; got != tc.want {
				t.Errorf("Expected Target=%q, got %q", tc.want, got)
			}
		})
	}
}

func TestZoneInsertCNAMERDATANormalization(t *testing.T) {
	tcs := []struct{ rdata, want string }{
		{`\067AFE.Example.`, `cafe.example.`},
		{`Home\032Media.example.`, `home\ media.example.`},
		{`@`, `example.`},
		{`CAFÉ.Example.`, `caf\195\137.example.`},
		{`Caf\195\169.Example.`, `caf\195\169.example.`},
	}
	for _, tc := range tcs {
		t.Run(tc.rdata, func(t *testing.T) {
			z := newZoneWithRR(t, "www.example. CNAME "+tc.rdata)
			if got := lookupRR[*dns.CNAME](t, z, "www.example.").Target; got != tc.want {
				t.Errorf("Expected Target=%q, got %q", tc.want, got)
			}
		})
	}
}

func TestZoneInsertPTRRDATANormalization(t *testing.T) {
	tcs := []struct{ rdata, want string }{
		{`Home\032Media._ipp._tcp.example.`, `Home\ Media._ipp._tcp.example.`},
		{`My\046Printer._ipp._tcp.example.`, `My\.Printer._ipp._tcp.example.`},
		{`Kitchen\040Printer\041._ipp._tcp.example.`, `Kitchen\(Printer\)._ipp._tcp.example.`},
		{`Äpfel._ipp._tcp.example.`, `\195\132pfel._ipp._tcp.example.`},
		{`LocalHost.`, `LocalHost.`},
		{`\195\132pfel._ipp._tcp.example.`, `\195\132pfel._ipp._tcp.example.`},
		{`B\195\188cher\032Drucker._ipp._tcp.example.`, `B\195\188cher\ Drucker._ipp._tcp.example.`},
	}
	for _, tc := range tcs {
		t.Run(tc.rdata, func(t *testing.T) {
			z := newZoneWithRR(t, "_ipp._tcp.example. PTR "+tc.rdata)
			if got := lookupRR[*dns.PTR](t, z, "_ipp._tcp.example.").Ptr; got != tc.want {
				t.Errorf("Expected Ptr=%q, got %q", tc.want, got)
			}
		})
	}
}

func TestZoneInsertMXRDATANormalization(t *testing.T) {
	tcs := []struct{ rdata, want string }{
		{`10 MAIL.example.`, `mail.example.`},
		{`10 \077\088.example.`, `mx.example.`},
		{`10 Mail`, `mail.example.`},
		{`0 .`, `.`},
		{`10 CAFÉ.Example.`, `caf\195\137.example.`},
		{`10 Caf\195\169.Example.`, `caf\195\169.example.`},
	}
	for _, tc := range tcs {
		t.Run(tc.rdata, func(t *testing.T) {
			z := newZoneWithRR(t, "example. MX "+tc.rdata)
			if got := lookupRR[*dns.MX](t, z, "example.").Mx; got != tc.want {
				t.Errorf("Expected Mx=%q, got %q", tc.want, got)
			}
		})
	}
}

func TestZoneInsertDNAMERDATANormalization(t *testing.T) {
	tcs := []struct{ rdata, want string }{
		{`Campus.EDU.`, `Campus.EDU.`},
		{`\067ampus\046Zone.`, `Campus\.Zone.`},
		{`CAFÉ.EDU.`, `CAF\195\137.EDU.`},
		{`Caf\195\169.EDU.`, `Caf\195\169.EDU.`},
	}
	for _, tc := range tcs {
		t.Run(tc.rdata, func(t *testing.T) {
			z := newZoneWithRR(t, "sub.example. DNAME "+tc.rdata)
			if got := lookupRR[*dns.DNAME](t, z, "sub.example.").Target; got != tc.want {
				t.Errorf("Expected Target=%q, got %q", tc.want, got)
			}
		})
	}
}

func TestZoneInsertHTTPSRDATANormalization(t *testing.T) {
	tcs := []struct{ rdata, want string }{
		{`1 \067DN.example. alpn=h2`, `CDN.example.`},
		{`0 Home\032Media.example.`, `Home\ Media.example.`},
		{`1 . alpn=h2`, `.`},
		{`1 CAFÉ.example. alpn=h2`, `CAF\195\137.example.`},
		{`1 Caf\195\169.example. alpn=h2`, `Caf\195\169.example.`},
	}
	for _, tc := range tcs {
		t.Run(tc.rdata, func(t *testing.T) {
			z := newZoneWithRR(t, "example. HTTPS "+tc.rdata)
			if got := lookupRR[*dns.HTTPS](t, z, "example.").Target; got != tc.want {
				t.Errorf("Expected Target=%q, got %q", tc.want, got)
			}
		})
	}
}

func TestZoneInsertNSECRDATANormalization(t *testing.T) {
	z := newZoneWithRR(t, `EXAMPLE. NSEC B\066.Example. A NS SOA RRSIG NSEC`)
	if got := lookupRR[*dns.NSEC](t, z, `example.`).NextDomain; got != `B\066.Example.` {
		t.Errorf("Expected NextDomain=%q, got %q", `B\066.Example.`, got)
	}
}

func TestNameFromRight(t *testing.T) {
	z := NewZone("example.org.", "stdin")

	tests := []struct {
		in       string
		labels   int
		shot     bool
		expected string
	}{
		{"example.org.", 0, false, "example.org."},
		{"a.example.org.", 0, false, "example.org."},
		{"a.example.org.", 1, false, "a.example.org."},
		{"a.example.org.", 2, true, "a.example.org."},
		{"a.b.example.org.", 2, false, "a.b.example.org."},
	}

	for i, tc := range tests {
		got, shot := z.nameFromRight(tc.in, tc.labels)
		if got != tc.expected {
			t.Errorf("Test %d: expected %s, got %s", i, tc.expected, got)
		}
		if shot != tc.shot {
			t.Errorf("Test %d: expected shot to be %t, got %t", i, tc.shot, shot)
		}
	}
}

// Benchmark: measure performance across representative inputs and overshoot cases.
func BenchmarkNameFromRight(b *testing.B) {
	origin := "example.org."
	a := &Zone{origin: origin, origLen: dns.CountLabel(origin)}

	cases := []struct {
		name  string
		qname string
		i     int
	}{
		{"i0_origin", origin, 0},
		{"eq_origin_i1_shot", origin, 1},
		{"two_labels_i1", "a.b." + origin, 1},
		{"two_labels_i2", "a.b." + origin, 2},
		{"two_labels_i3_shot", "a.b." + origin, 3},
		{"ten_labels_i5", strings.Repeat("a.", 10) + origin, 5},
		{"ten_labels_i11_shot", strings.Repeat("a.", 10) + origin, 11},
		{"not_subdomain_shot", "other.tld.", 1},
	}

	var sink int
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			qn, i := tc.qname, tc.i
			for b.Loop() {
				s, shot := a.nameFromRight(qn, i)
				sink += len(s)
				if shot {
					sink++
				}
			}
		})
	}
	if sink == 42 { // prevent elimination
		b.Log(sink)
	}
}

// BenchmarkNameFromRightRandomized iterates over a prebuilt pool
// of qnames and i values to emulate mixed workloads.
func BenchmarkNameFromRightRandomized(b *testing.B) {
	origin := "example.org."
	a := &Zone{origin: origin, origLen: dns.CountLabel(origin)}

	const poolSize = 1024
	type pair struct {
		q string
		i int
	}
	pool := make([]pair, 0, poolSize)

	// Build a variety of qnames with 1..8 labels before origin and various i, including overshoot.
	for n := 1; n <= 8; n++ {
		var sb strings.Builder
		for k := range n {
			sb.WriteString("l")
			sb.WriteString(strconv.Itoa(k))
			sb.WriteByte('.')
		}
		sb.WriteString(origin)
		q := sb.String()
		for i := 0; i <= n+2; i++ {
			pool = append(pool, pair{q: q, i: i})
		}
	}
	// Add some non-subdomain and shorter-than-origin cases.
	pool = append(pool, pair{"org.", 1}, pair{"other.tld.", 1})

	// Ensure pool length is power-of-two for fast masking; if not, trim.
	// Here we just rely on modulo since the pool isn't huge.

	b.ReportAllocs()
	var sink int
	for n := range b.N {
		p := pool[n%len(pool)]
		s, shot := a.nameFromRight(p.q, p.i)
		sink += len(s)
		if shot {
			sink++
		}
	}
	if sink == 43 {
		b.Log(sink)
	}
}
