package sign

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/coredns/caddy"

	"github.com/miekg/dns"
)

func TestKeyParseDirectory(t *testing.T) {
	tests := []struct {
		input       string
		shouldErr   bool
		expectedErr string
		numKeys     int
	}{
		{`sign testdata/db.miek.nl miek.nl {
			key directory testdata
		 }`,
			false, "", 1,
		},
		{`sign testdata/db.miek.nl miek.nl {
			key directory
		 }`,
			true, "Wrong argument count", 0,
		},
		{`sign testdata/db.miek.nl miek.nl {
			key directory testdata/does-not-exist
		 }`,
			false, "", 0,
		},
	}

	for i, tc := range tests {
		c := caddy.NewTestController("dns", tc.input)
		sign, err := parse(c)

		if tc.shouldErr {
			if err == nil {
				t.Fatalf("Test %d: expected error, got none", i)
			}
			continue
		}
		if err != nil {
			t.Fatalf("Test %d: expected no error, got: %v", i, err)
		}

		keys := sign.signers[0].keys
		if len(keys) != tc.numKeys {
			t.Fatalf("Test %d: expected %d key(s), got %d", i, tc.numKeys, len(keys))
		}
		if tc.numKeys > 0 && keys[0].KeyTag != 59725 {
			t.Errorf("Test %d: expected key tag 59725, got %d", i, keys[0].KeyTag)
		}
	}
}

func TestKeyParseDirectoryPerZone(t *testing.T) {
	// testdata holds only a key for miek.nl.; it must not sign example.org.
	c := caddy.NewTestController("dns", `sign testdata/db.miek.nl miek.nl example.org {
		key directory testdata
	}`)
	sign, err := parse(c)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	want := map[string]int{"miek.nl.": 1, "example.org.": 0}
	for _, s := range sign.signers {
		if got := len(s.keys); got != want[s.origin] {
			t.Errorf("zone %s: expected %d key(s), got %d", s.origin, want[s.origin], got)
		}
	}
}

func TestKeyParseDirectoryPlusInName(t *testing.T) {
	dir := t.TempDir()
	origins := []string{"a.example.", "a.example+blue.example."}
	want := map[string]uint16{}
	for _, origin := range origins {
		want[origin] = writeKey(t, dir, origin, "")
	}

	c := caddy.NewTestController("dns", fmt.Sprintf(`sign testdata/db.miek.nl a.example a.example+blue.example {
		key directory %s
	}`, filepath.ToSlash(dir)))
	sign, err := parse(c)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	for i, s := range sign.signers {
		if s.origin != origins[i] {
			t.Fatalf("expected origin %s, got %s", origins[i], s.origin)
		}
		if len(s.keys) != 1 {
			t.Errorf("zone %s: expected 1 key, got %d", s.origin, len(s.keys))
			continue
		}
		if got := s.keys[0].KeyTag; got != want[s.origin] {
			t.Errorf("zone %s: expected key tag %d, got %d", s.origin, want[s.origin], got)
		}
	}
}

func TestKeyParseDirectorySkipsCustomNames(t *testing.T) {
	// The custom name has no algorithm and key ID, so only "key file" may load it.
	for _, custom := range []string{"Ka.example+blue.example", "Ka.example+blue+green.example"} {
		for _, ownKey := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/ownKey=%t", custom, ownKey), func(t *testing.T) {
				dir := t.TempDir()
				other := strings.TrimPrefix(custom, "K") + "."
				want := map[string]string{
					"a.example.": "",
					other:        strconv.Itoa(int(writeKey(t, dir, other, custom))),
				}
				if ownKey {
					want["a.example."] = strconv.Itoa(int(writeKey(t, dir, "a.example.", "")))
				}

				c := caddy.NewTestController("dns", fmt.Sprintf(`sign testdata/db.miek.nl a.example {
					key directory %[1]s
				}
				sign testdata/db.miek.nl %[2]s {
					key file %[1]s/%[3]s
				}`, filepath.ToSlash(dir), other, custom))
				sign, err := parse(c)
				if err != nil {
					t.Fatalf("expected no error, got: %v", err)
				}
				if len(sign.signers) != 2 {
					t.Fatalf("expected 2 signers, got %d", len(sign.signers))
				}
				for _, s := range sign.signers {
					if got := keyTag(s.keys); got != want[s.origin] {
						t.Errorf("zone %s: expected key tags %q, got %q", s.origin, want[s.origin], got)
					}
				}
			})
		}
	}
}

func TestKeyParseDirectoryThenFile(t *testing.T) {
	// The directory has no key for either zone, the shared key is listed after it.
	c := caddy.NewTestController("dns", fmt.Sprintf(`sign testdata/db.miek.nl miek.nl example.org {
		key directory %s
		key file testdata/Kmiek.nl.+013+59725
	}`, filepath.ToSlash(t.TempDir())))
	sign, err := parse(c)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	for _, s := range sign.signers {
		if len(s.keys) != 1 || s.keys[0].KeyTag != 59725 {
			t.Errorf("zone %s: expected only key 59725, got %q", s.origin, keyTag(s.keys))
		}
	}
}

// writeKey writes a new KSK for origin to dir and returns its key tag. The files are called name, or
// what coredns-keygen would call them if name is empty.
func writeKey(t *testing.T, dir, origin, name string) uint16 {
	t.Helper()
	key := &dns.DNSKEY{
		Hdr:       dns.RR_Header{Name: origin, Rrtype: dns.TypeDNSKEY, Class: dns.ClassINET, Ttl: 3600},
		Flags:     257,
		Protocol:  3,
		Algorithm: dns.ECDSAP256SHA256,
	}
	priv, err := key.Generate(256)
	if err != nil {
		t.Fatal(err)
	}
	if name == "" {
		name = fmt.Sprintf("K%s+%03d+%05d", origin, key.Algorithm, key.KeyTag())
	}
	base := filepath.Join(dir, name)
	if err := os.WriteFile(base+".key", []byte(key.String()+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base+".private", []byte(key.PrivateKeyString(priv)), 0600); err != nil {
		t.Fatal(err)
	}
	return key.KeyTag()
}
