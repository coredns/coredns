package sign

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coredns/caddy"

	"github.com/miekg/dns"
)

func TestSign(t *testing.T) {
	input := `sign testdata/db.miek.nl miek.nl {
		key file testdata/Kmiek.nl.+013+59725
		directory testdata
	}`
	c := caddy.NewTestController("dns", input)
	sign, err := parse(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(sign.signers) != 1 {
		t.Fatalf("Expected 1 signer, got %d", len(sign.signers))
	}
	z, err := sign.signers[0].Sign(time.Now().UTC())
	if err != nil {
		t.Error(err)
	}

	apex, _ := z.Search("miek.nl.")
	if x := apex.Type(dns.TypeDS); len(x) != 0 {
		t.Errorf("Expected %d DS records, got %d", 0, len(x))
	}
	if x := apex.Type(dns.TypeCDS); len(x) != 1 {
		t.Errorf("Expected %d CDS records, got %d", 1, len(x))
	} else if cds := x[0].(*dns.CDS); cds.DigestType != dns.SHA256 {
		t.Errorf("Expected CDS digest type %d (SHA256), got %d", dns.SHA256, cds.DigestType)
	}
	if x := apex.Type(dns.TypeCDNSKEY); len(x) != 1 {
		t.Errorf("Expected %d CDNSKEY record, got %d", 1, len(x))
	}
	if x := apex.Type(dns.TypeDNSKEY); len(x) != 1 {
		t.Errorf("Expected %d DNSKEY record, got %d", 1, len(x))
	}
}

func TestSignMultipleOrigins(t *testing.T) {
	input := `sign testdata/db.miek.nl miek.nl example.org {
		key file testdata/Kmiek.nl.+013+59725
		directory testdata
	}`
	c := caddy.NewTestController("dns", input)
	sign, err := parse(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(sign.signers) != 2 {
		t.Fatalf("Expected 2 signers, got %d", len(sign.signers))
	}
	for _, s := range sign.signers {
		if x := s.keys[0].Public.Header().Name; x != s.origin {
			t.Errorf("Expected DNSKEY owner name %s, got %s", s.origin, x)
		}
	}

	z, err := sign.signers[0].Sign(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	apex, _ := z.Search("miek.nl.")
	if x := apex.Type(dns.TypeDNSKEY); len(x) != 1 {
		t.Errorf("Expected %d DNSKEY record at %s, got %d", 1, "miek.nl.", len(x))
	}
	if x := apex.Type(dns.TypeCDNSKEY); len(x) != 1 {
		t.Errorf("Expected %d CDNSKEY record at %s, got %d", 1, "miek.nl.", len(x))
	}
}

func TestSignApexZone(t *testing.T) {
	apex := `$TTL    30M
$ORIGIN example.org.
@       IN      SOA     linode miek.miek.nl. ( 1282630060 4H 1H 7D 4H )
        IN      NS      linode
`
	if err := os.WriteFile("db.apex-test.example.org", []byte(apex), 0644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove("db.apex-test.example.org")
	input := `sign db.apex-test.example.org example.org {
		key file testdata/Kmiek.nl.+013+59725
		directory testdata
	}`
	c := caddy.NewTestController("dns", input)
	sign, err := parse(c)
	if err != nil {
		t.Fatal(err)
	}
	z, err := sign.signers[0].Sign(time.Now().UTC())
	if err != nil {
		t.Error(err)
	}

	el, _ := z.Search("example.org.")
	nsec := el.Type(dns.TypeNSEC)
	if len(nsec) != 1 {
		t.Errorf("Expected 1 NSEC for %s, got %d", "example.org.", len(nsec))
	}
	if x := nsec[0].(*dns.NSEC).NextDomain; x != "example.org." {
		t.Errorf("Expected NSEC NextDomain %s, got %s", "example.org.", x)
	}
	if x := nsec[0].(*dns.NSEC).TypeBitMap; len(x) != 7 {
		t.Errorf("Expected NSEC bitmap to be %d elements, got %d", 7, x)
	}
	if x := nsec[0].(*dns.NSEC).TypeBitMap; x[6] != dns.TypeCDNSKEY {
		t.Errorf("Expected NSEC bitmap element 5 to be %d, got %d", dns.TypeCDNSKEY, x[6])
	}
	if x := nsec[0].(*dns.NSEC).TypeBitMap; x[4] != dns.TypeDNSKEY {
		t.Errorf("Expected NSEC bitmap element 4 to be %d, got %d", dns.TypeDNSKEY, x[4])
	}
	dnskey := el.Type(dns.TypeDNSKEY)
	if x := dnskey[0].Header().Ttl; x != 1800 {
		t.Errorf("Expected DNSKEY TTL to be %d, got %d", 1800, x)
	}
	sigs := el.Type(dns.TypeRRSIG)
	for _, s := range sigs {
		if s.(*dns.RRSIG).TypeCovered == dns.TypeDNSKEY {
			if s.(*dns.RRSIG).OrigTtl != dnskey[0].Header().Ttl {
				t.Errorf("Expected RRSIG original TTL to match DNSKEY TTL, but %d != %d", s.(*dns.RRSIG).OrigTtl, dnskey[0].Header().Ttl)
			}
			if s.(*dns.RRSIG).SignerName != dnskey[0].Header().Name {
				t.Errorf("Expected RRSIG signer name to match DNSKEY ownername, but %s != %s", s.(*dns.RRSIG).SignerName, dnskey[0].Header().Name)
			}
		}
	}
}

func TestSignGlue(t *testing.T) {
	input := `sign testdata/db.miek.nl miek.nl {
               key file testdata/Kmiek.nl.+013+59725
               directory testdata
       }`
	c := caddy.NewTestController("dns", input)
	sign, err := parse(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(sign.signers) != 1 {
		t.Fatalf("Expected 1 signer, got %d", len(sign.signers))
	}
	z, err := sign.signers[0].Sign(time.Now().UTC())
	if err != nil {
		t.Error(err)
	}

	e, _ := z.Search("ns2.bla.miek.nl.")
	sigs := e.Type(dns.TypeRRSIG)
	if len(sigs) != 0 {
		t.Errorf("Expected no RRSIG for %s, got %d", "ns2.bla.miek.nl.", len(sigs))
	}
}

func TestSignGlueAtDelegation(t *testing.T) {
	const zone = `$TTL    30M
$ORIGIN miek.nl.
@       IN      SOA     linode.atoom.net. miek.miek.nl. ( 1282630060 4H 1H 7D 4H )
        IN      NS      linode.atoom.net.
child   IN      NS      child
        IN      A       127.0.0.1
        IN      AAAA    ::1
        IN      DS      34385 13 2 fc7397c77afbccb6742fcff19c7b1410d0044661e7085fc48ae1ab3d15a5f1fa
`
	dbfile := filepath.Join(t.TempDir(), "db.miek.nl")
	if err := os.WriteFile(dbfile, []byte(zone), 0644); err != nil {
		t.Fatal(err)
	}
	pair, err := readKeyPair("testdata/Kmiek.nl.+013+59725.key", "testdata/Kmiek.nl.+013+59725.private")
	if err != nil {
		t.Fatal(err)
	}
	s := &Signer{keys: []Pair{pair}, origin: "miek.nl.", dbfile: dbfile}
	z, err := s.Sign(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	// dnssec-signzone leaves the glue unsigned and gives child.miek.nl. this NSEC: NS DS RRSIG NSEC
	e, _ := z.Search("child.miek.nl.")
	for _, glue := range []uint16{dns.TypeA, dns.TypeAAAA} {
		if x := len(e.Type(glue)); x != 1 {
			t.Errorf("Expected 1 %s record, got %d", dns.TypeToString[glue], x)
		}
	}
	sigs := e.Type(dns.TypeRRSIG)
	covered := make([]uint16, 0, len(sigs))
	for _, sig := range sigs {
		covered = append(covered, sig.(*dns.RRSIG).TypeCovered)
	}
	slices.Sort(covered)
	if expected := []uint16{dns.TypeDS, dns.TypeNSEC}; !slices.Equal(covered, expected) {
		t.Errorf("Expected RRSIGs for types %v, got %v", expected, covered)
	}
	nsec := e.Type(dns.TypeNSEC)
	if len(nsec) != 1 {
		t.Fatalf("Expected 1 NSEC, got %d", len(nsec))
	}
	expected := []uint16{dns.TypeNS, dns.TypeDS, dns.TypeRRSIG, dns.TypeNSEC}
	if x := nsec[0].(*dns.NSEC).TypeBitMap; !slices.Equal(x, expected) {
		t.Errorf("Expected NSEC bitmap %v, got %v", expected, x)
	}
}

func TestResignReplacesSignedZone(t *testing.T) {
	pair, err := readKeyPair("testdata/Kmiek.nl.+013+59725.key", "testdata/Kmiek.nl.+013+59725.private")
	if err != nil {
		t.Fatal(err)
	}
	s := &Signer{
		keys:       []Pair{pair},
		origin:     "miek.nl.",
		dbfile:     "testdata/db.miek.nl",
		directory:  t.TempDir(),
		signedfile: "db.miek.nl.signed",
	}
	z, err := s.Sign(time.Now().UTC().Add(-2 * durationResignDays))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.write(z); err != nil {
		t.Fatal(err)
	}

	why := s.resign()
	if why == nil {
		t.Fatal("Expected the old signatures to need resigning")
	}
	signAndLog(s, why)
	// On Windows a file that is still open can't be replaced.
	if why := s.resign(); why != nil {
		t.Errorf("Expected the signed zone to be replaced, it still needs resigning: %s", why)
	}
}

func TestSignDS(t *testing.T) {
	input := `sign testdata/db.miek.nl_ns miek.nl {
               key file testdata/Kmiek.nl.+013+59725
               directory testdata
       }`
	c := caddy.NewTestController("dns", input)
	sign, err := parse(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(sign.signers) != 1 {
		t.Fatalf("Expected 1 signer, got %d", len(sign.signers))
	}
	z, err := sign.signers[0].Sign(time.Now().UTC())
	if err != nil {
		t.Error(err)
	}

	// dnssec-signzone outputs this for db.miek.nl_ns:
	//
	// child.miek.nl.	1800	IN	NS	ns.child.miek.nl.
	// child.miek.nl.	1800	IN	DS	34385 13 2 fc7397c77afbccb6742fc....
	// child.miek.nl.	1800	IN	RRSIG	DS 13 3 1800 20191223121229 20191123121229 59725 miek.nl. ZwptLzVVs....
	// child.miek.nl.	14400	IN	NSEC	www.miek.nl. NS DS RRSIG NSEC
	// child.miek.nl.	14400	IN	RRSIG	NSEC 13 3 14400 20191223121229 20191123121229 59725 miek.nl. w+CcA8...

	name := "child.miek.nl."
	e, _ := z.Search(name)
	if x := len(e.Types()); x != 4 { // NS DS NSEC and 2x RRSIG
		t.Errorf("Expected 4 records for %s, got %d", name, x)
	}

	ds := e.Type(dns.TypeDS)
	if len(ds) != 1 {
		t.Errorf("Expected DS for %s, got %d", name, len(ds))
	}
	sigs := e.Type(dns.TypeRRSIG)
	if len(sigs) != 2 {
		t.Errorf("Expected no RRSIG for %s, got %d", name, len(sigs))
	}
	nsec := e.Type(dns.TypeNSEC)
	if x := nsec[0].(*dns.NSEC).NextDomain; x != "www.miek.nl." {
		t.Errorf("Expected no NSEC NextDomain to be %s for %s, got %s", "www.miek.nl.", name, x)
	}
	minttl := z.SOA.Minttl
	if x := nsec[0].Header().Ttl; x != minttl {
		t.Errorf("Expected no NSEC TTL to be %d for %s, got %d", minttl, "www.miek.nl.", x)
	}
}

func TestSignAndLogWithoutKeysKeepsSignedFile(t *testing.T) {
	dir := t.TempDir()
	dbfile := filepath.Join(dir, "db.zone")
	zone := `$TTL 30M
@ IN SOA ns.example.com. hostmaster.example.com. ( 1282630060 4H 1H 7D 4H )
  IN NS  ns.example.com.
`
	if err := os.WriteFile(dbfile, []byte(zone), 0644); err != nil {
		t.Fatal(err)
	}
	// The signature on the SOA has expired, so example.org. is due for a refresh.
	signed := "example.org. 1800 IN RRSIG SOA 13 2 1800 20190808191936 20190717161936 59725 example.org. eU6gI1OkSEbyt\n"
	signedfile := filepath.Join(dir, "db.example.org.signed")
	if err := os.WriteFile(signedfile, []byte(signed), 0644); err != nil {
		t.Fatal(err)
	}

	// testdata holds only a key for miek.nl.
	c := caddy.NewTestController("dns", fmt.Sprintf(`sign %s miek.nl example.org {
		key directory testdata
		directory %s
	}`, filepath.ToSlash(dbfile), filepath.ToSlash(dir)))
	sign, err := parse(c)
	if err != nil {
		t.Fatal(err)
	}

	why := resign(strings.NewReader(signed), time.Now().UTC())
	if why == nil {
		t.Fatal("expected the signed file to be due for a refresh")
	}
	signAndLog(sign.signers[1], why)

	got, err := os.ReadFile(signedfile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != signed {
		t.Errorf("expected the signed file to be kept, it was replaced with:\n%s", got)
	}
}
