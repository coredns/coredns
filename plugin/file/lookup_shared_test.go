package file

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

// signedWildcardZone returns a zone with n NS records at the apex. b.example.org. and
// n.example.org. match the wildcard, but need a different NSEC.
func signedWildcardZone(t *testing.T, n int) *Zone {
	t.Helper()

	const sig = "%s IN RRSIG %s 13 2 3600 20370101000000 20260101000000 1 example.org. AAAA\n"

	var sb strings.Builder
	sb.WriteString("$ORIGIN example.org.\n$TTL 3600\n@ IN SOA ns1 hostmaster 1 7200 3600 1209600 3600\n")
	for i := range n {
		fmt.Fprintf(&sb, "@ IN NS ns%d\n", i)
		fmt.Fprintf(&sb, "* IN A 192.0.2.%d\na IN A 192.0.2.%d\n", i, i)
	}
	sb.WriteString("* IN NSEC a A RRSIG NSEC\na IN NSEC m A RRSIG NSEC\nm IN NSEC @ A RRSIG NSEC\nm IN A 192.0.2.1\n")
	fmt.Fprintf(&sb, sig, "@", "NS")
	for _, name := range []string{"*", "a", "m"} {
		fmt.Fprintf(&sb, sig, name, "A")
		fmt.Fprintf(&sb, sig, name, "NSEC")
	}

	z, err := Parse(strings.NewReader(sb.String()), "example.org.", "stdin", 0)
	if err != nil {
		t.Fatalf("Expected no error when reading zone, got %q", err)
	}
	return z
}

func lookupSigned(z *Zone, qname string) (answer, ns []dns.RR) {
	m := new(dns.Msg)
	m.SetQuestion(qname, dns.TypeA)
	m.SetEdns0(4096, true)
	answer, ns, _, _ = z.Lookup(context.Background(), request.Request{W: &test.ResponseWriter{}, Req: m}, qname)
	return answer, ns
}

func nsecOwners(rrs []dns.RR) (owners []string) {
	for _, rr := range rrs {
		if rr.Header().Rrtype == dns.TypeNSEC {
			owners = append(owners, rr.Header().Name)
		}
	}
	return owners
}

// A lookup must not change the records an earlier lookup returned: that response may not be written yet.
func TestLookupDoesNotShareAuthority(t *testing.T) {
	// The number of NS records decides how much spare capacity their slice has.
	for n := 1; n <= 13; n++ {
		z := signedWildcardZone(t, n)

		_, first := lookupSigned(z, "b.example.org.")
		_, second := lookupSigned(z, "n.example.org.")

		if got := nsecOwners(first); len(got) != 1 || got[0] != "a.example.org." {
			t.Errorf("%d NS records: expected NSEC of a.example.org. in the first response, got %v", n, got)
		}
		if got := nsecOwners(second); len(got) != 1 || got[0] != "m.example.org." {
			t.Errorf("%d NS records: expected NSEC of m.example.org. in the second response, got %v", n, got)
		}
	}
}

// Run with -race: adding signatures to an answer must not write into the zone.
func TestLookupConcurrentSigned(t *testing.T) {
	z := signedWildcardZone(t, 5)

	var wg sync.WaitGroup
	for _, qname := range []string{"a.example.org.", "b.example.org.", "n.example.org.", "example.org."} {
		for range 2 {
			wg.Go(func() {
				for range 100 {
					lookupSigned(z, qname)
				}
			})
		}
	}
	wg.Wait()
}
