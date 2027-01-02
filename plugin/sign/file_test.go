package sign

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/plugin/file"

	"github.com/miekg/dns"
)

func TestFileParse(t *testing.T) {
	f, err := os.Open("testdata/db.miek.nl")
	if err != nil {
		t.Fatal(err)
	}
	z, err := Parse(f, "miek.nl.", "testdata/db.miek.nl")
	if err != nil {
		t.Fatal(err)
	}
	s := &Signer{
		directory:  ".",
		signedfile: "db.miek.nl.test",
	}

	if err := s.write(z); err != nil {
		t.Fatal(err)
	}
	defer os.Remove("db.miek.nl.test")

	f, err = os.Open("db.miek.nl.test")
	if err != nil {
		t.Fatal(err)
	}
	z, err = Parse(f, "miek.nl.", "db.miek.nl.test")
	if err != nil {
		t.Fatal(err)
	}
	if x := z.Apex.SOA.Header().Name; x != "miek.nl." {
		t.Errorf("Expected SOA name to be %s, got %s", x, "miek.nl.")
	}
	apex, _ := z.Search("miek.nl.")
	key := apex.Type(dns.TypeDNSKEY)
	if key != nil {
		t.Errorf("Expected no DNSKEYs, but got %d", len(key))
	}
}

// signedZone returns a signed version of testdata/db.miek.nl.
func signedZone(t *testing.T) *file.Zone {
	t.Helper()
	c := caddy.NewTestController("dns", `sign testdata/db.miek.nl miek.nl {
		key file testdata/Kmiek.nl.+013+59725
		directory testdata
	}`)
	sign, err := parse(c)
	if err != nil {
		t.Fatal(err)
	}
	z, err := sign.signers[0].Sign(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	return z
}

var errFull = errors.New("no space left")

// fullWriter accepts left bytes and then fails, like a file on a disk that fills up.
type fullWriter struct{ left int }

func (w *fullWriter) Write(p []byte) (int, error) {
	if len(p) > w.left {
		n := w.left
		w.left = 0
		return n, errFull
	}
	w.left -= len(p)
	return len(p), nil
}

func TestWriteReturnsWriteErrors(t *testing.T) {
	z := signedZone(t)

	var buf bytes.Buffer
	if err := write(&buf, z); err != nil {
		t.Fatal(err)
	}
	if err := write(&fullWriter{left: buf.Len()}, z); err != nil {
		t.Errorf("Expected no error when the whole zone fits, got %v", err)
	}

	// Cover the SOA, the other apex records and the rest of the zone.
	for left := 0; left < buf.Len(); left += 50 {
		if err := write(&fullWriter{left: left}, z); !errors.Is(err, errFull) {
			t.Errorf("Expected error %q when writing fails after %d of %d bytes, got %v", errFull, left, buf.Len(), err)
		}
	}
}

func TestSignerWriteFailureRemovesTempFile(t *testing.T) {
	dir := t.TempDir()
	s := &Signer{directory: dir, signedfile: "db.miek.nl.signed"}

	// A file can't be renamed over a directory.
	if err := os.Mkdir(filepath.Join(dir, s.signedfile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.write(signedZone(t)); err == nil {
		t.Fatal("Expected an error when the signed zone can't be replaced, got none")
	}

	left, err := filepath.Glob(filepath.Join(dir, "signed-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("Expected the temporary file to be removed, found %q", left)
	}
}

func TestParseSyntaxErrorBeforeSOA(t *testing.T) {
	const dbSyntaxErrorBeforeSOA = `
$TTL         1M
$ORIGIN      example.org.

@            IN  SOA    ns1.example.com. admin.example.com.  (
                               foobarbaz  ; Invalid serial
                               1200       ; Refresh
                               144        ; Retry
                               1814400    ; Expire
                               2h )       ; Minimum
`
	_, err := Parse(strings.NewReader(dbSyntaxErrorBeforeSOA), "example.org.", "stdin")
	if err == nil {
		t.Fatalf("Zone %q should have failed to load", "example.org.")
	}

	if !strings.Contains(err.Error(), "bad SOA zone parameter") {
		t.Fatalf("Expected parser error, but got: %v", err)
	}
}

func TestParseNoSOA(t *testing.T) {
	const dbNoSOA = `
$TTL         1M
$ORIGIN      example.org.

www          IN  A      192.168.0.14
`
	_, err := Parse(strings.NewReader(dbNoSOA), "example.org.", "stdin")
	if err == nil {
		t.Fatalf("Zone %q should have failed to load", "example.org.")
	}
	if !strings.Contains(err.Error(), "has no SOA record") {
		t.Fatalf("Expected 'no SOA record' error, but got: %v", err)
	}
}
