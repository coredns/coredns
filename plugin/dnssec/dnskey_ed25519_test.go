package dnssec

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/coredns/coredns/plugin/test"

	"github.com/miekg/dns"
)

func TestParseKeyFileED25519(t *testing.T) {
	k := &dns.DNSKEY{
		Hdr:       dns.RR_Header{Name: "example.org.", Rrtype: dns.TypeDNSKEY, Class: dns.ClassINET, Ttl: 3600},
		Flags:     257,
		Protocol:  3,
		Algorithm: dns.ED25519,
	}
	priv, err := k.Generate(256)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pub, prv := filepath.Join(dir, "K.key"), filepath.Join(dir, "K.private")
	if err := os.WriteFile(pub, []byte(k.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prv, []byte(k.PrivateKeyString(priv)), 0o600); err != nil {
		t.Fatal(err)
	}

	key, err := ParseKeyFile(pub, prv)
	if err != nil {
		t.Fatalf("ParseKeyFile: %v", err)
	}
	if key.tag != k.KeyTag() {
		t.Errorf("expected key tag %d, got %d", k.KeyTag(), key.tag)
	}

	rrs := []dns.RR{test.A("example.org. 3600 IN A 127.0.0.1")}
	sig := key.newRRSIG("example.org.", 3600, 0, 1<<31)
	if err := sig.Sign(key.s, rrs); err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := sig.Verify(key.K, rrs); err != nil {
		t.Errorf("Verify: %v", err)
	}
}
