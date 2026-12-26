package plugin

import (
	"errors"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/miekg/dns"
)

var matchTestCases = []struct {
	qname  string
	equal  Zones // == qname
	parent Zones // < qname
	other  Zones // neither
	want   string
}{
	// specificity > same dot, "" is skipped
	{qname: "a.example.org.", parent: Zones{"example.org.", "org.", "."}, want: "example.org."},
	{qname: `a.b.\195\169.org.`, parent: Zones{`\195\169.org.`, "b.é.org."}, want: "b.é.org."}, // deeper zone has shorter text
	{qname: "a.example.org.", parent: Zones{"example.org", "org."}, want: "example.org"},
	{qname: "example.org.", equal: Zones{"example.org."}, parent: Zones{"org.", "."}, want: "example.org."},
	{qname: "org.", equal: Zones{"org"}, parent: Zones{"."}, want: "org"},
	{qname: ".", equal: Zones{"."}, other: Zones{"org."}, want: "."},
	{qname: "example.org", parent: Zones{"."}, want: "."},
	{qname: "example.org", parent: Zones{"org", "org."}, want: "org"},
	{qname: "example.org.", parent: Zones{"org", "org."}, want: "org."},
	{qname: "org", equal: Zones{"org", "org."}, want: "org"},
	{qname: "org.", equal: Zones{"org", "org."}, want: "org."},
	{qname: "", equal: Zones{"", "."}, want: "."}, // "" is root for Name
	{qname: "example.org.", parent: Zones{""}},
	{qname: "example.org."},

	// names are related label by label
	{qname: "b.org.", other: Zones{"a.org."}}, // sibling that sorts lower
	{qname: "org.", other: Zones{"example.org."}},
	{qname: "example.org.", parent: Zones{"org."}, other: Zones{"ample.org."}, want: "org."},
	{qname: `a\.b.org.`, parent: Zones{"org."}, other: Zones{"b.org."}, want: "org."},
	{qname: `a\\.b.org.`, parent: Zones{"b.org.", "org."}, want: "b.org."},
	{qname: "a.b.org.", parent: Zones{"org."}, other: Zones{`a\.b.org.`}, want: "org."},
	{qname: "www。example.org.", parent: Zones{"org."}, other: Zones{"example.org."}, want: "org."},                 // U+3002 is not a dot
	{qname: "a.example.org.", parent: Zones{"example.org."}, other: Zones{"*.example.org."}, want: "example.org."}, // asterisk is not a pattern (RFC 4592, Section 2.1)
	{qname: "a.*.example.org.", parent: Zones{"*.example.org.", "example.org."}, want: "*.example.org."},
	{ // NUL does not terminate label (RFC 2181, Section 11; BIND 9, qpkey_sort)
		qname:  `\000.\000.`,
		parent: Zones{`\000.`},
		other:  Zones{`\000\000.`, `\000\009.\000.`},
		want:   `\000.`,
	},
	{ // 21 Kanji take all 63 octets of label (RFC 6763, Section 4.1.1)
		qname: strings.Repeat(`\230\188\162`, 21) + ".local.",
		equal: Zones{strings.Repeat("漢", 21) + ".local."},
		other: Zones{strings.Repeat("漢", 20) + ".local."},
		want:  strings.Repeat("漢", 21) + ".local.",
	},
	{ // 127 labels take all 255 octets of name (Unbound, dname_test_str)
		qname:  strings.Repeat("a.", 127),
		parent: Zones{strings.Repeat("a.", 126), "a."},
		other:  Zones{strings.Repeat("a.", 126) + "b."},
		want:   strings.Repeat("a.", 126),
	},

	// octets are compared regardless of escaping, only A-Z is folded (RFC 1035, Section 5.1; RFC 4343; RFC 6762, Section 16)
	{qname: "a.example.org.", parent: Zones{"EXAMPLE.org.", "org."}, want: "EXAMPLE.org."}, // zone is returned as is
	{qname: "Example.ORG.", equal: Zones{"example.org."}, parent: Zones{"org."}, want: "example.org."},
	{qname: "@AZ[.org.", equal: Zones{"@az[.org."}, other: Zones{"`az[.org.", "@az{.org."}, want: "@az[.org."}, // neighbors of A-Z
	{qname: `EX\A\MPLE.org.`, equal: Zones{"example.org."}, want: "example.org."},
	{qname: `a\046b.org.`, equal: Zones{`a\.b.org.`}, other: Zones{"b.org."}, want: `a\.b.org.`},
	{qname: `a\092.b.org.`, equal: Zones{`a\\.b.org.`}, parent: Zones{"b.org."}, want: `a\\.b.org.`},
	{qname: `caf\195\169.org.`, equal: Zones{"café.org."}, parent: Zones{"org."}, want: "café.org."},
	{qname: "café.org.", equal: Zones{"caf\\195\xa9.org."}, want: "caf\\195\xa9.org."}, // half of a character is escaped
	{qname: "café.org.", parent: Zones{"org."}, other: Zones{"cafÉ.org.", `caf\195\137.org.`}, want: "org."},
	{qname: `\193.org.`, other: Zones{`\225.org.`}},                    // ISO-8859-1 A with acute
	{qname: "k.org.", other: Zones{"\u212a.org."}},                     // Kelvin sign, lowercases to k in Unicode
	{qname: "café.org.", other: Zones{"cafe.org.", "cafe\u0301.org."}}, // unaccented, decomposed
	{qname: "bücher.org.", other: Zones{"xn--bcher-kva.org."}},         // U-label vs A-label (RFC 8766, Section 5.5.4)
	{qname: "www.\ufefflocal.", other: Zones{"local."}},                // byte order mark is a part of the name

	// DNS-SD names
	{ // service instance (RFC 6763, Section 4.3)
		qname:  `Caf\195\169\ No\.\ 1._http._tcp.local.`,
		equal:  Zones{`café No\.\0321._http._tcp.local.`},
		parent: Zones{"_http._tcp.local.", "local."},
		other:  Zones{`\ 1._http._tcp.local.`},
		want:   `café No\.\0321._http._tcp.local.`,
	},
	{ // subtype is arbitrary 8-bit data (RFC 6763, Section 7.1)
		qname:  `\065\255\001._sub._http._tcp.local.`,
		equal:  Zones{`a\255\001._sub._HTTP._TCP.local.`},
		parent: Zones{"_http._tcp.local."},
		other:  Zones{"_printer._sub._http._tcp.local."},
		want:   `a\255\001._sub._HTTP._TCP.local.`,
	},
	{ // delegated zone, \0321 is " " followed by 1 (RFC 8766, Section 5.3)
		qname:  `My\ Printer._ipp._tcp.Building\ 1.example.com.`,
		parent: Zones{"example.com.", `Building\0321.example.com.`},
		other:  Zones{`Building\\0321.example.com.`},
		want:   `Building\0321.example.com.`,
	},
}

var normalizeTestCases = []struct {
	name           string
	wantEscaped    string // [Name.NormalizeEscape]
	wantFolded     string // [Name.NormalizeFold]
	wantNormalized string // [Name.Normalize]
}{
	// trailing dot is added, trailing backslash that escapes nothing is dropped (kept by fold)
	{``, ``, ``, `.`},
	{`.`, `.`, `.`, `.`},
	{`example.org`, `example.org`, `example.org`, `example.org.`},
	{`example\.`, `example\.`, `example\.`, `example\..`}, // escaped dot is not a trailing dot
	{`example\046`, `example\.`, `example\046`, `example\..`},
	{`\`, ``, `\`, `.`},
	{`A\`, `A`, `a\`, `a.`},
	{`A\\`, `A\\`, `a\\`, `a\\.`},

	// escapes follow [miekg/dns]
	{`a\009b.`, `a\009b.`, `a\009b.`, `a\009b.`}, // tab stays \DDD (unprintable)
	{`ex\a\m\ple.`, `example.`, `ex\a\m\ple.`, `example.`},
	{`\\065`, `\\065`, `\\065`, `\\065.`}, // escaped backslash is not a part of the next escape
	{`\\\065`, `\\A`, `\\\097`, `\\a.`},
	{`\6A`, `6A`, `\6a`, `6a.`}, // \D and \DD are not \DDD
	{`\06A`, `06A`, `\06a`, `06a.`},
	{`\321`, `A`, `\097`, `a.`}, // \DDD above 255 wraps around
	{`\999`, `\231`, `\999`, `\231.`},
	{`\.;"\$\\.`, `\.\;\"$\\.`, `\.;"\$\\.`, `\.\;\"$\\.`},                                 // special in zone files (RFC 8766, Section 5.2.1)
	{"www。example.", `www\227\128\130example.`, "www。example.", `www\227\128\130example.`}, // U+3002
	{"\xff.", `\255.`, "\xff.", `\255.`},                                                   // invalid UTF-8
	{"\ufefflocal.", `\239\187\191local.`, "\ufefflocal.", `\239\187\191local.`},           // byte order mark (RFC 6762, Section 16)
	{ // RFC 4343, Section 2.2
		`Donald\032E\.\032Eastlake\0323rd.example.`,
		`Donald\ E\.\ Eastlake\ 3rd.example.`,
		`donald\032e\.\032eastlake\0323rd.example.`,
		`donald\ e\.\ eastlake\ 3rd.example.`,
	},

	// only A-Z is folded, form is preserved
	{`Example.ORG.`, `Example.ORG.`, `example.org.`, `example.org.`},
	{`x\Z`, `xZ`, `x\z`, `xz.`},
	{`\090`, `Z`, `\122`, `z.`},
	{`\069x\065mple`, `ExAmple`, `\101x\097mple`, `example.`},
	{`\064\091`, `\@[`, `\064\091`, `\@[.`}, // neighbors of A-Z
	{`CAFÉ.eXaMpLe.`, `CAF\195\137.eXaMpLe.`, `cafÉ.example.`, `caf\195\137.example.`},
}

// Every sequence must be ordered.
var orderTestCases = [][]string{
	// RFC 4034, Section 6.1
	{"example.", "a.example.", "yljkjljk.a.example.", "Z.a.example.", "zABC.a.EXAMPLE.", "z.example.", `\001.z.example.`, "*.z.example.", `\200.z.example.`},
	// End of label sorts before NUL, subdomains sort before longer sibling (BIND 9, qpkey_sort)
	{".", `\000.`, `\000.\000.`, `\000\009.`, `\007.`, "exam.com.", `exam\000.com.`, "example.com.", "www.example.com.", "exams.com."},
	// Letters sort as lower case, escaped octets by their value
	{"-.example.", `\..example.`, "0.example.", "[.example.", `\\.example.`, "_.example.", "A.example.", "z.example.", "{.example."},
	// First difference decides
	{"10-0-0-9.default.pod.cluster.local.", "10-0-1-2.DeFaUlT.pOd.ClUsTeR.lOcAl.", "kubernetes.default.svc.cluster.local."},
	// Digits are not numbers
	{"2.0.192.in-addr.arpa.", "1.2.0.192.in-addr.arpa.", "10.2.0.192.in-addr.arpa.", "2.2.0.192.in-addr.arpa."},
	// 2001:db8::1, ::9 and ::10
	{
		"1." + strings.Repeat("0.", 23) + "8.b.d.0.1.0.0.2.ip6.arpa.",
		"9." + strings.Repeat("0.", 23) + "8.b.d.0.1.0.0.2.ip6.arpa.",
		"0.1." + strings.Repeat("0.", 22) + "8.b.d.0.1.0.0.2.ip6.arpa.",
	},
	// DNS-SD names
	{
		`HP\ LaserJet\ Pro\ MFP\ M428fdw\ \(A1B2C3\)._ipp._tcp.local.`,
		`HP\ LaserJet\ Pro\ MFP\ M428fdw\ \(A1B2C4\)._ipp._tcp.local.`,
		`\227\131\170\227\131\147\227\131\179\227\130\176\227\131\171\227\131\188\227\131\160\ 1._ipp._tcp.local.`,
		`\227\131\170\227\131\147\227\131\179\227\130\176\227\131\171\227\131\188\227\131\160\ 2._ipp._tcp.local.`,
	},
}

var relationTestCases = []struct {
	a, b        string
	variants    bool // also compare with trailing dots
	wantCmp     int
	wantNested  bool
	wantASuffix int
	wantBSuffix int
}{
	{``, ``, true, 0, true, 0, 0},
	{``, `\000`, true, -1, true, 0, 4},
	{``, `\.`, true, -1, true, 0, 2},
	{`\.`, `\.`, true, 0, true, 0, 0},
	{``, `example`, true, -1, true, 0, 7},
	{`example`, `example`, true, 0, true, 0, 0},
	{`a\.example`, `a.example`, true, -1, false, 10, 9},
	{`a.example`, `a-b.example`, true, -1, false, 2, 4},
	{`a.example`, `a*.example`, true, -1, false, 2, 3},
	{`a.example`, `a\000.example`, true, -1, false, 2, 6},
	{`a.eXaMpLe`, `a.example`, true, 0, true, 0, 0},
	{`\000\0320 \"\046@*`, `\000\032\048\032\034\046\064\042`, true, 0, true, 0, 0},
	{`<=>?@ABCDE`, `\060\061\062\063\064\065\066\067\068\069`, true, 0, true, 0, 0},
	{`<=>?@ABCDE`, `\060\061\062\063\064\097\098\099\100\101`, true, 0, true, 0, 0},
	{`café.example`, `CAFÉ.example`, true, 1, false, 6, 6}, // é (\195\169) > É (\195\137)
	{`\\065.example`, `\\097.example`, true, -1, false, 6, 6},
	{``, `\`, false, 0, true, 0, 0},
	{`a\.b.example`, `a\046b.example`, true, 0, true, 0, 0},
	{`0.example`, `\0.example`, true, 0, true, 0, 0},
	{`01.example`, `\01.example`, true, 0, true, 0, 0},
	{`\\.example`, `\092.example`, true, 0, true, 0, 0},
	{`a.B.example`, `b.EXAMPLE`, true, 1, true, 2, 0},
	{`\097.b.example`, `B.EXAMPLE`, true, 1, true, 5, 0},
	{`\..example`, `example`, true, 1, true, 3, 0},
	{`a\\.example`, `example`, true, 1, true, 4, 0},
	{`aexample`, `example`, true, -1, false, 8, 7},
	{`a\.example`, `example`, true, -1, false, 10, 7},
	{`a\\\.example`, `example`, true, -1, false, 12, 7},
	{`\046example`, `example`, true, -1, false, 11, 7},
	{`example`, `example\.`, true, -1, false, 7, 9},
	{`x.a\.b.example`, `a.b.example`, true, -1, false, 7, 4},
}

func TestZonesMatches(t *testing.T) {
	for _, tc := range matchTestCases {
		z := slices.Concat(tc.equal, tc.parent, tc.other)
		got := z.Matches(tc.qname)
		if got != tc.want {
			t.Errorf("Expected %#v.Matches(%q)=%q, got %q", z, tc.qname, tc.want, got)
		}

		slices.Reverse(z)
		got = z.Matches(tc.qname)
		if got != tc.want {
			t.Errorf("Expected %#v.Matches(%q)=%q, got %q", z, tc.qname, tc.want, got)
		}
	}
}

func TestZonesContains(t *testing.T) {
	for _, tc := range matchTestCases {
		z := slices.Concat(tc.equal, tc.parent, tc.other)
		want := tc.want != ""
		got := z.Contains(tc.qname)
		if got != want {
			t.Errorf("Expected %#v.Contains(%q)=%v, got %v", z, tc.qname, want, got)
		}

		slices.Reverse(z)
		got = z.Contains(tc.qname)
		if got != want {
			t.Errorf("Expected %#v.Contains(%q)=%v, got %v", z, tc.qname, want, got)
		}
	}
}

func TestNameMatches(t *testing.T) {
	for _, tc := range matchTestCases {
		for _, z := range tc.equal {
			got := Name(z).Matches(tc.qname)
			if got != true {
				t.Errorf("Expected Name(%q).Matches(%q)=true, got %v", z, tc.qname, got)
			}
		}

		for _, z := range tc.parent {
			got := Name(z).Matches(tc.qname)
			if got != true {
				t.Errorf("Expected Name(%q).Matches(%q)=true, got %v", z, tc.qname, got)
			}
		}

		for _, z := range tc.other {
			got := Name(z).Matches(tc.qname)
			if got != false {
				t.Errorf("Expected Name(%q).Matches(%q)=false, got %v", z, tc.qname, got)
			}
		}
	}
}

func TestNameContains(t *testing.T) {
	for _, tc := range matchTestCases {
		for _, z := range tc.equal {
			got := Name(z).Contains(tc.qname)
			if got != false {
				t.Errorf("Expected Name(%q).Contains(%q)=false, got %v", z, tc.qname, got)
			}
		}

		for _, z := range tc.parent {
			got := Name(z).Contains(tc.qname)
			if got != true {
				t.Errorf("Expected Name(%q).Contains(%q)=true, got %v", z, tc.qname, got)
			}
		}

		for _, z := range tc.other {
			got := Name(z).Contains(tc.qname)
			if got != false {
				t.Errorf("Expected Name(%q).Contains(%q)=false, got %v", z, tc.qname, got)
			}
		}
	}
}

func TestNameNormalize(t *testing.T) {
	for _, tc := range normalizeTestCases {
		got := Name(tc.name).Normalize()
		if got != tc.wantNormalized {
			t.Errorf("Expected Name(%q).Normalize()=%q, got %q", tc.name, tc.wantNormalized, got)
		}
		if got1 := Name(got).Normalize(); got1 != got {
			t.Errorf("Expected Name(%q).Normalize()=%q, got %q", got, got, got1)
		}
		if !Name(tc.name).Equal(got) {
			t.Errorf("Expected Name(%q).Equal(%q)=true, got false", tc.name, got)
		}
	}

	for _, tc := range matchTestCases {
		qname := Name(tc.qname).Normalize()

		for _, z := range tc.equal {
			if qname != Name(z).Normalize() {
				t.Errorf("Expected Name(%q).Normalize() == Name(%q).Normalize", tc.qname, z)
			}
		}
	}
}

func TestNameNormalizeEscape(t *testing.T) {
	for _, tc := range normalizeTestCases {
		got := Name(tc.name).NormalizeEscape()
		if got != tc.wantEscaped {
			t.Errorf("Expected Name(%q).NormalizeEscape()=%q, got %q", tc.name, tc.wantEscaped, got)
		}
		if got1 := Name(got).NormalizeEscape(); got1 != got {
			t.Errorf("Expected Name(%q).NormalizeEscape()=%q, got %q", got, got, got1)
		}
		if !Name(tc.name).Equal(got) {
			t.Errorf("Expected Name(%q).Equal(%q)=true, got false", tc.name, got)
		}
	}
}

func TestNameNormalizeFold(t *testing.T) {
	for _, tc := range normalizeTestCases {
		got := Name(tc.name).NormalizeFold()
		if got != tc.wantFolded {
			t.Errorf("Expected Name(%q).NormalizeFold()=%q, got %q", tc.name, tc.wantFolded, got)
		}
		if got1 := Name(got).NormalizeFold(); got1 != got {
			t.Errorf("Expected Name(%q).NormalizeFold()=%q, got %q", got, got, got1)
		}
		if !Name(tc.name).Equal(got) {
			t.Errorf("Expected Name(%q).Equal(%q)=true, got false", tc.name, got)
		}
	}
}

func TestNameNormalizeEscapeAndFold(t *testing.T) {
	for _, tc := range normalizeTestCases {
		want := Name(tc.wantEscaped).NormalizeFold()
		got := Name(tc.name).NormalizeEscapeAndFold()
		if got != want {
			t.Errorf("Expected Name(%q).NormalizeEscapeAndFold()=%q, got %q", tc.name, want, got)
		}
	}
}

func TestNameCompareRelation(t *testing.T) {
	t.Run("order", func(t *testing.T) {
		for _, names := range orderTestCases {
			// names is sorted, test by comparing each pair
			for i, a := range names {
				for j, b := range names {
					want := max(-1, min(1, i-j))
					got, _, _ := Name(a).CompareRelation(b)
					got = max(-1, min(1, got))
					if got != want {
						t.Errorf("Expected Name(%q).CompareRelation(%q)=%v, got %v", a, b, want, got)
					}
				}
			}
		}
	})

	// For every case four variants are synthesized:
	//  - a  b
	//  - a. b
	//  - a  b.
	//  - a. b.
	// For each variant commutativity is tested.
	t.Run("relation", func(t *testing.T) {
		for i, tc := range relationTestCases {
			variants := []struct{ a, b string }{
				{tc.a, tc.b},
				{tc.a + `.`, tc.b},
				{tc.a, tc.b + `.`},
				{tc.a + `.`, tc.b + `.`},
			}
			if !tc.variants {
				variants = variants[:1]
			}

			for _, variant := range variants {
				cmp, nested, suffix := Name(variant.a).CompareRelation(variant.b)
				cmp = max(-1, min(1, cmp))
				if cmp != tc.wantCmp || nested != tc.wantNested || suffix != tc.wantASuffix {
					t.Errorf("Test %d: expected CompareRelation(%s, %s)=(%v, %v, %v), got (%v, %v, %v)",
						i, variant.a, variant.b, tc.wantCmp, tc.wantNested, tc.wantASuffix, cmp, nested, suffix)
				}

				cmp, nested, suffix = Name(variant.b).CompareRelation(variant.a)
				cmp = max(-1, min(1, cmp))
				if cmp != -tc.wantCmp || nested != tc.wantNested || suffix != tc.wantBSuffix {
					t.Errorf("Test %d: expected CompareRelation(%s, %s)=(%v, %v, %v), got (%v, %v, %v)",
						i, variant.b, variant.a, -tc.wantCmp, tc.wantNested, tc.wantBSuffix, cmp, nested, suffix)
				}
			}
		}
	})
}

func TestHostNormalizeExact(t *testing.T) {
	tests := []struct {
		in  string
		out []string
	}{
		{".:53", []string{"."}},
		{"example.org:53", []string{"example.org."}},
		{"example.org.:53", []string{"example.org."}},
		{"10.0.0.0/8:53", []string{"10.in-addr.arpa."}},
		{"10.0.0.0/15", []string{"0.10.in-addr.arpa.", "1.10.in-addr.arpa."}},
		{"10.9.3.0/18", []string{"0.9.10.in-addr.arpa.", "1.9.10.in-addr.arpa.", "2.9.10.in-addr.arpa."}},
		{"2001:db8::/29", []string{
			"8.b.d.0.1.0.0.2.ip6.arpa.",
			"9.b.d.0.1.0.0.2.ip6.arpa.",
			"a.b.d.0.1.0.0.2.ip6.arpa.",
			"b.b.d.0.1.0.0.2.ip6.arpa.",
			"c.b.d.0.1.0.0.2.ip6.arpa.",
			"d.b.d.0.1.0.0.2.ip6.arpa.",
			"e.b.d.0.1.0.0.2.ip6.arpa.",
			"f.b.d.0.1.0.0.2.ip6.arpa.",
		}},
		{"2001:db8::/30", []string{
			"8.b.d.0.1.0.0.2.ip6.arpa.",
			"9.b.d.0.1.0.0.2.ip6.arpa.",
			"a.b.d.0.1.0.0.2.ip6.arpa.",
			"b.b.d.0.1.0.0.2.ip6.arpa.",
		}},
		{"2001:db8::/115", []string{
			"0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
		}},
		{"2001:db8::/114", []string{
			"0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"2.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"3.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
		}},
		{"2001:db8::/113", []string{
			"0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"2.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"3.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"4.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"5.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"6.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
			"7.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
		}},
		{"2001:db8::/112", []string{
			"0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
		}},
		{"2001:db8::/108", []string{
			"0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.",
		}},
		{"::fFFF:B:F/115", nil},
		{"dns://example.org", []string{"example.org."}},
	}

	for i := range tests {
		actual := Host(tests[i].in).NormalizeExact()
		expected := tests[i].out
		sort.Strings(expected)
		for j := range expected {
			if expected[j] != actual[j] {
				t.Errorf("Test %d, expected %v, got %v", i, expected[j], actual[j])
			}
		}
	}
}

func TestOriginsFromArgsOrServerBlock(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		serverblock []string
		expected    []string
	}{
		{
			name:        "args",
			args:        []string{"example.org"},
			serverblock: []string{"ignored.local"},
			expected:    []string{"example.org."},
		},
		{
			name:        "args with cidr expands",
			args:        []string{"10.0.0.0/15"},
			serverblock: nil,
			expected:    []string{"0.10.in-addr.arpa.", "1.10.in-addr.arpa."},
		},
		{
			name:        "serverblock first normalized",
			args:        nil,
			serverblock: []string{"example.org"},
			expected:    []string{"example.org."},
		},
		{
			name:        "serverblock cidr first only",
			args:        nil,
			serverblock: []string{"10.0.0.0/15"},
			expected:    []string{"0.10.in-addr.arpa."},
		},
		{
			name:        "serverblock invalid utf-8 preserved",
			args:        nil,
			serverblock: []string{"\xFF\n:", "example.org"},
			expected:    []string{"\xFF\n:", "example.org."},
		},
		{
			name:        "args invalid utf-8 dropped",
			args:        []string{"\xFF\n:", "example.org"},
			serverblock: nil,
			expected:    []string{"example.org."},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := OriginsFromArgsOrServerBlock(tt.args, tt.serverblock)
			if !reflect.DeepEqual(got, tt.expected) {
				t.Fatalf("%s: expected %q, got %q", tt.name, tt.expected, got)
			}
		})
	}
}

func TestNameWireLength(t *testing.T) {
	var (
		label63 = strings.Repeat("a", 63)
		label64 = strings.Repeat("a", 64)
	)
	tests := []struct {
		name string
		want int
		err  error
	}{
		{name: "", want: 0},
		{name: ".", want: 1},
		{name: "a.", want: 3},
		{name: "a.b.", want: 5},
		{name: "example.org.", want: 13},
		{name: "a.example.org.", want: 15},
		{name: "www.example.org.", want: 17},
		{name: "café.org.", want: 11},

		{name: label63 + ".", want: 65},
		{name: "www." + label63 + ".org.", want: 73},
		{name: strings.Repeat(`\195`, 63) + ".", want: 65},

		{name: strings.Repeat(label63+".", 4), want: 257},

		{name: `\065bc.`, want: 5},
		{name: `\000.`, want: 3},
		{name: `ex\ample.org.`, want: 13},
		{name: `a\06b.`, want: 6},
		{name: `foo\..org.`, want: 10},
		{name: `foo\046.org.`, want: 10},
		{name: `\..`, want: 3},
		{name: `\046.`, want: 3},
		{name: `a\\b.`, want: 5},
		{name: `foo\\.`, want: 6},
		{name: `.\`, want: 1},
		{name: `org.\`, want: 5},

		{name: "org", want: 4},
		{name: "example.org", want: 12},
		{name: label63, want: 64},
		{name: "www." + label63, want: 68},
		{name: strings.Repeat(`\195`, 63), want: 64},
		{name: `\.`, want: 2},
		{name: `org\.`, want: 5},
		{name: `org\\\.`, want: 6},
		{name: `\`, want: 0},
		{name: `\\`, want: 2},
		{name: `org.\\`, want: 6},

		{name: "..", err: dns.ErrRdata},
		{name: "...", err: dns.ErrRdata},
		{name: ".org", err: dns.ErrRdata},
		{name: ".org.", err: dns.ErrRdata},
		{name: "org..", err: dns.ErrRdata},
		{name: "a..org.", err: dns.ErrRdata},
		{name: `foo\...`, err: dns.ErrRdata},

		{name: label64, err: dns.ErrRdata},
		{name: "www." + label64, err: dns.ErrRdata},
		{name: label64 + ".", err: dns.ErrRdata},
		{name: label64 + ".org.", err: dns.ErrRdata},
		{name: "www." + label64 + ".org.", err: dns.ErrRdata},
		{name: "www." + label64 + ".", err: dns.ErrRdata},
		{name: strings.Repeat(`\195`, 64) + ".", err: dns.ErrRdata},
		{name: label63 + `\..`, err: dns.ErrRdata},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Name(tc.name).WireLength()
			if !errors.Is(err, tc.err) {
				t.Errorf("WireLength(%q) = %v, want %v", tc.name, err, tc.err)
			} else if err == nil && got != tc.want {
				t.Errorf("WireLength(%q) = %d, want %d", tc.name, got, tc.want)
			}
		})
	}
}

var normalizeBenchmarkCases = []struct{ name, qname string }{
	{"normalized", "www.example.org."},
	{"rootless", "www.example.org"},
	{"camelcase", "wWw.eXaMpLe.oRg."},
	{"uppercase", "WWW.EXAMPLE.ORG."},
	{"escapes", `HP\ LaserJet\ Pro\ MFP\ M428fdw\ \(A1B2C3\)._ipp._tcp.local.`},
	{`\DDD`, `\087\087\087.\069\088\065\077\080\076\069.\079\082\071.`},
	{"unicode", "リビングルーム 1._ipp._tcp.local."},

	{"full uppercase", strings.Repeat(strings.Repeat("A", 63)+".", 3) + strings.Repeat("A", 61) + "."},
	{`full \DDD`, strings.Repeat(strings.Repeat(`\065`, 63)+".", 3) + strings.Repeat(`\065`, 61) + "."},
}

func BenchmarkNameNormalize(b *testing.B) {
	for _, tc := range normalizeBenchmarkCases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				Name(tc.qname).Normalize()
			}
		})
	}
}

func BenchmarkNameNormalizeEscape(b *testing.B) {
	for _, tc := range normalizeBenchmarkCases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				Name(tc.qname).NormalizeEscape()
			}
		})
	}
}

func BenchmarkNameNormalizeFold(b *testing.B) {
	for _, tc := range normalizeBenchmarkCases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				Name(tc.qname).NormalizeFold()
			}
		})
	}
}

func BenchmarkNameCompare(b *testing.B) {
	longest := strings.Repeat(strings.Repeat(`\255`, 63)+".", 3) + strings.Repeat(`\255`, 61) + "." // 255 octets

	cases := []struct{ name, a, b string }{
		{"common/equal", "www.example.org.", "www.example.org."},
		{"common/sibling", "mail.example.org.", "www.example.org."},
		{"common/unrelated", "www.example.net.", "www.example.org."},
		{"common/mixed-case", "wWw.eXaMpLe.oRg.", "www.example.org."},

		{"uncommon/ip6-arpa", "1." + strings.Repeat("0.", 23) + "8.b.d.0.1.0.0.2.ip6.arpa.", "9." + strings.Repeat("0.", 23) + "8.b.d.0.1.0.0.2.ip6.arpa."},
		{"uncommon/escaped", `HP\ LaserJet\ Pro\ MFP\ M428fdw\ \(A1B2C3\)._ipp._tcp.local.`, `HP\ LaserJet\ Pro\ MFP\ M428fdw\ \(A1B2C4\)._ipp._tcp.local.`},
		{"uncommon/utf8", `\227\131\170\227\131\147\227\131\179\227\130\176\227\131\171\227\131\188\227\131\160\ 1._ipp._tcp.local.`, "リビングルーム 1._ipp._tcp.local."},
		{"uncommon/longest", longest, longest},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				Name(tc.a).Compare(tc.b)
			}
		})
	}
}
