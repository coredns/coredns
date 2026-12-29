package chaos

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/coredns/caddy"
	"github.com/miekg/dns"
)

func TestSetupChaos(t *testing.T) {
	tests := []struct {
		input              string
		shouldErr          bool
		expectedVersion    string // expected version.
		expectedAuthor     string // expected author (string, although we get a slice).
		expectedErrContent string // substring from the expected error. Empty for positive cases.
	}{
		// positive
		{
			`chaos v2`, false, "v2", "", "",
		},
		{
			`chaos v3 "Miek Gieben"`, false, "v3", "Miek Gieben", "",
		},
		{
			`chaos v2 {
				unknown
			}`, true, "", "", "unknown property",
		},
	}

	for i, test := range tests {
		c := caddy.NewTestController("dns", test.input)
		version, authors, err := parse(c)

		if test.shouldErr && err == nil {
			t.Errorf("Test %d: Expected error but found %s for input %s", i, err, test.input)
		}

		if err != nil {
			if !test.shouldErr {
				t.Errorf("Test %d: Expected no error but found one for input %s. Error was: %v", i, test.input, err)
			}

			if !strings.Contains(err.Error(), test.expectedErrContent) {
				t.Errorf("Test %d: Expected error to contain: %v, found error: %v, input: %s", i, test.expectedErrContent, err, test.input)
			}
		}

		if !test.shouldErr && version != test.expectedVersion {
			t.Errorf("Test %d: Chaos not correctly set for input %s. Expected: %s, actual: %s", i, test.input, test.expectedVersion, version)
		}
		if !test.shouldErr && authors != nil && test.expectedAuthor != "" {
			if authors[0] != test.expectedAuthor {
				t.Errorf("Test %d: Chaos not correctly set for input %s. Expected: '%s', actual: '%s'", i, test.input, test.expectedAuthor, authors[0])
			}
		}
	}
}

// A version longer than a TXT string can hold must be trimmed even when
// authors follow it, otherwise the version.bind answer fails to pack.
func TestSetupChaosLongVersionWithAuthors(t *testing.T) {
	long := strings.Repeat("v", 300)
	c := caddy.NewTestController("dns", "chaos "+long+" author1")
	version, authors, err := parse(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(version) > 255 {
		t.Errorf("version is %d bytes, want at most 255", len(version))
	}
	if len(authors) != 1 || authors[0] != "author1" {
		t.Errorf("authors = %v, want [author1]", authors)
	}
	m := new(dns.Msg)
	m.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: "version.bind.", Rrtype: dns.TypeTXT, Class: dns.ClassCHAOS}, Txt: []string{version}}}
	if _, err := m.Pack(); err != nil {
		t.Errorf("packing version.bind answer: %v", err)
	}
}

func TestTrim(t *testing.T) {
	if got := trim(strings.Repeat("a", 300)); len(got) != 255 {
		t.Errorf("trim(300 a's) is %d bytes, want 255", len(got))
	}
	// The cut must not split a multi-byte rune.
	s := strings.Repeat("a", 254) + "é" + strings.Repeat("b", 10)
	got := trim(s)
	if len(got) > 255 || !utf8.ValidString(got) {
		t.Errorf("trim(%q...) = %q (%d bytes, valid UTF-8: %v)", s[:10], got, len(got), utf8.ValidString(got))
	}
}
