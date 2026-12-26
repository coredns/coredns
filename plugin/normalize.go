package plugin

import (
	"fmt"
	"net"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/coredns/coredns/plugin/pkg/cidr"
	"github.com/coredns/coredns/plugin/pkg/log"
	"github.com/coredns/coredns/plugin/pkg/parse"

	"github.com/miekg/dns"
)

// See core/dnsserver/address.go - we should unify these two impls.

// Zones represents a lists of zone names.
type Zones []string

// Matches finds most specific zone that qname is non-strict subdomain of.
// Empty string signals not found condition.
func (z Zones) Matches(qname string) (zone string) {
	suffix := len(qname) + 1
	for _, zname := range z {
		if zname == "" {
			continue // "" is reserved for not found
		}
		zcmp, znested, zsuffix, zparity := Name(qname).compareRelation(zname)
		switch {
		case zcmp == 0 && zparity:
			return zname // cannot be more specific than equal
		case zcmp == 0:
			fallthrough // keep looking for parity
		case zcmp > 0 && znested && (zsuffix < suffix || zsuffix == suffix && zparity):
			zone, suffix = zname, zsuffix
		}
	}
	return zone
}

// Contains checks if qname is non-strict subdomain of any zone in z.
func (z Zones) Contains(qname string) bool {
	return slices.ContainsFunc(z, func(zname string) bool {
		return zname != "" && Name(zname).Matches(qname)
	})
}

// Normalize applies [Name.Normalize] to every zone.
func (z Zones) Normalize() {
	for i := range z {
		z[i] = Name(z[i]).Normalize()
	}
}

// Name represents a domain name in presentation form.
//
// When [dns.Server] decodes domain names from wire data to presentation form
// it decides whether a character is rendered verbatim or escaped (\DDD or \c).
// User or external services are not aware of this. Even though there is no
// difference in wire form, CoreDNS plugins match using presentation form.
// Name offers convenience methods to compare and normalize arbitrary domain
// names. Use sparingly.
type Name string

// Matches checks whether child is non-strict subdomain of n.
func (n Name) Matches(child string) bool {
	cmp, nested, _ := n.CompareRelation(child)
	return cmp == 0 || cmp < 0 && nested
}

// Contains checks whether child is strict subdomain of n.
func (n Name) Contains(child string) bool {
	cmp, nested, _ := n.CompareRelation(child)
	return cmp < 0 && nested
}

// Normalize is equivalent to [Name.NormalizeEscape], [Name.NormalizeFold] and [dns.Fqdn].
//
// Normalized names can be compared directly by value.
func (n Name) Normalize() string {
	return normalizeEscape(string(n), true, true)
}

// NormalizeEscape brings escape sequences to match presentation form as decoded from wire by [miekg/dns].
//
//	Name(`café`).NormalizeEscape() == `caf\195\169`
//	Name(`ex\a\m\ple`).NormalizeEscape() == `example`
//	Name(`\065BC`).NormalizeEscape() == `ABC`
func (n Name) NormalizeEscape() string {
	return normalizeEscape(string(n), false, false)
}

// NormalizeFold folds A-Z to a-z with \DDD bytes covered and form preserved.
//
//	Name(`CAFÉ.eXaMpLe`).NormalizeFold() == `cafÉ.example`
//	Name(`\069x\065mple`).NormalizeFold() == `\101x\097mple`
func (n Name) NormalizeFold() string {
	var (
		s    = string(n)
		last = len(s) - 1
		b    strings.Builder
		c    byte
		i    int
		off  int
	)
	for j := 0; j <= last; j = off {
		c, off = s[j], j+1
		if c == '\\' && off <= last {
			c, off = nextEscapedByte(s, off, last)
		}
		if c-'A' >= 26 {
			continue
		}
		if b.Cap() == 0 {
			b.Grow(len(s))
		}
		if off-j > 2 { // \DDD
			b.WriteString(s[i:j])
			b.WriteString(canonicalDDDFold[c-'A'])
		} else { // c or \c
			b.WriteString(s[i : off-1])
			b.WriteByte(c | 0x20)
		}
		i = off
	}
	if b.Cap() == 0 { // no changes
		return s
	}
	b.WriteString(s[i:])
	return b.String()
}

// NormalizeEscapeAndFold is equivalent to [Name.NormalizeEscape] followed by [Name.NormalizeFold].
//
//	Name(`\065BC`).NormalizeEscapeAndFold() == `abc`
func (n Name) NormalizeEscapeAndFold() string {
	return normalizeEscape(string(n), true, false)
}

// Compare compares domain names regardless of normalization.
//
// Follows DNSSEC canonical ordering (RFC 4034, Section 6.1):
//   - `\DDD` byte is decoded before comparison
//   - Uppercase A-Z letters are treated as if they were lowercase
//   - Absence of octet sorts before zero value octet
//
// Quirks:
//   - Trailing `\` that escapes nothing is ignored
//   - Leading `\` in `\D` and `\DD` is ignored
//   - Non-FQDN names are assumed to be root-terminated
func (n Name) Compare(name string) int {
	cmp, _, _ := n.CompareRelation(name)
	return cmp
}

// CompareRelation is like [Name.Compare] but also reports how names relate:
//   - nested is whether greater name is subdomain
//   - n[suffix:] is longest common label suffix of n and name
func (n Name) CompareRelation(name string) (cmp int, nested bool, suffix int) {
	cmp, nested, suffix, _ = n.compareRelation(name)
	return cmp, nested, suffix
}

// Equal checks whether names are equal regardless of normalization.
//
// If both n and name are known to normalized (see [Name.Normalize]), it's safe and faster to compare directly by value.
func (n Name) Equal(name string) bool {
	cmp, _, _ := n.CompareRelation(name)
	return cmp == 0
}

// MaxNameLength is the maximum uncompressed length of domain name on wire in octets.
const MaxNameLength = 255

// WireLength calculates uncompressed length of name on wire.
//
//	Name(`example.org.`).WireLength() == 13
//	Name(`example.org`).WireLength() == 12
func (n Name) WireLength() (length int, err error) {
	var (
		s    = string(n)
		last = stripTrailingBackslash(s)
	)
	if last < 0 { // ""
		return 0, nil
	}
	if last == 0 && s[last] == '.' { // "."
		return 1, nil
	}
	var (
		prevLength = 0
		dot        = -1
	)
	for off := 0; off <= last; {
		switch s[off] {
		case '\\':
			_, off = nextEscapedByte(s, off+1, last)
		case '.':
			d := length - prevLength
			if d == 0 { // ".test." / "test.."
				return len(s), dns.ErrRdata
			}
			if d > 63 { // RFC 1034, Section 3.1
				return len(s), dns.ErrRdata
			}
			prevLength, dot = length+1, off
			off++
		default:
			off++
		}
		length++
	}
	if dot != last && length-prevLength > 63 { // "a.test" / "test\\."
		return len(s), dns.ErrRdata
	}
	return length + 1, nil // +1 accounts for either root label or last label length
}

type (
	// Host represents a host from the Corefile, may contain port.
	Host string
)

// Normalize will return the host portion of host, stripping
// of any port or transport. The host will also be fully qualified and lowercased.
// An empty string is returned on failure
// Deprecated: use OriginsFromArgsOrServerBlock or NormalizeExact
func (h Host) Normalize() string {
	var caller string
	if _, file, line, ok := runtime.Caller(1); ok {
		caller = fmt.Sprintf("(%v line %d) ", file, line)
	}
	log.Warning("An external plugin " + caller + "is using the deprecated function Normalize. " +
		"This will be removed in a future versions of CoreDNS. The plugin should be updated to use " +
		"OriginsFromArgsOrServerBlock or NormalizeExact instead.")

	s := string(h)
	_, s = parse.Transport(s)

	// The error can be ignored here, because this function is called after the corefile has already been vetted.
	hosts, _, err := SplitHostPort(s)
	if err != nil {
		return ""
	}
	return Name(hosts[0]).Normalize()
}

// MustNormalize will return the host portion of host, stripping
// of any port or transport. The host will also be fully qualified and lowercased.
// An error is returned on error
// Deprecated: use OriginsFromArgsOrServerBlock or NormalizeExact
func (h Host) MustNormalize() (string, error) {
	var caller string
	if _, file, line, ok := runtime.Caller(1); ok {
		caller = fmt.Sprintf("(%v line %d) ", file, line)
	}
	log.Warning("An external plugin " + caller + "is using the deprecated function MustNormalize. " +
		"This will be removed in a future versions of CoreDNS. The plugin should be updated to use " +
		"OriginsFromArgsOrServerBlock or NormalizeExact instead.")

	s := string(h)
	_, s = parse.Transport(s)

	// The error can be ignored here, because this function is called after the corefile has already been vetted.
	hosts, _, err := SplitHostPort(s)
	if err != nil {
		return "", err
	}
	return Name(hosts[0]).Normalize(), nil
}

// NormalizeExact will return the host portion of host, stripping
// of any port or transport. The host will also be fully qualified and lowercased.
// An empty slice is returned on failure
func (h Host) NormalizeExact() []string {
	// The error can be ignored here, because this function should only be called after the corefile has already been vetted.
	s := string(h)
	_, s = parse.Transport(s)

	hosts, _, err := SplitHostPort(s)
	if err != nil {
		return nil
	}
	for i := range hosts {
		hosts[i] = Name(hosts[i]).Normalize()
	}
	return hosts
}

// SplitHostPort splits s up in a host(s) and port portion, taking reverse address notation into account.
// String the string s should *not* be prefixed with any protocols, i.e. dns://. SplitHostPort can return
// multiple hosts when a reverse notation on a non-octet boundary is given.
func SplitHostPort(s string) (hosts []string, port string, err error) {
	// If there is: :[0-9]+ on the end we assume this is the port. This works for (ascii) domain
	// names and our reverse syntax, which always needs a /mask *before* the port.
	// So from the back, find first colon, and then check if it's a number.
	colon := strings.LastIndex(s, ":")
	if colon == len(s)-1 {
		return nil, "", fmt.Errorf("expecting data after last colon: %q", s)
	}
	if colon != -1 {
		if p, err := strconv.Atoi(s[colon+1:]); err == nil {
			port = strconv.Itoa(p)
			s = s[:colon]
		}
	}

	// TODO(miek): this should take escaping into account.
	if len(s) > 255 {
		return nil, "", fmt.Errorf("specified zone is too long: %d > 255", len(s))
	}

	if _, ok := dns.IsDomainName(s); !ok {
		return nil, "", fmt.Errorf("zone is not a valid domain name: %s", s)
	}

	// Check if it parses as a reverse zone, if so we use that. Must be fully specified IP and mask.
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		return []string{s}, port, nil
	}

	if s[0] == ':' || (s[0] == '0' && strings.Contains(s, ":")) {
		return nil, "", fmt.Errorf("invalid CIDR %s", s)
	}

	// now check if multiple hosts must be returned.
	nets := cidr.Split(n)
	hosts = cidr.Reverse(nets)
	return hosts, port, nil
}

// OriginsFromArgsOrServerBlock returns the normalized args if that slice
// is not empty, otherwise the serverblock slice is returned (in a newly copied slice).
func OriginsFromArgsOrServerBlock(args, serverblock []string) []string {
	if len(args) == 0 {
		s := make([]string, len(serverblock))
		copy(s, serverblock)
		for i := range s {
			sx := Host(s[i]).NormalizeExact() // expansion of these already happened in dnsserver/register.go
			if len(sx) == 0 {
				continue
			}
			s[i] = sx[0]
		}
		return s
	}
	s := []string{}
	for i := range args {
		sx := Host(args[i]).NormalizeExact()
		if len(sx) == 0 {
			continue // silently ignores errors.
		}
		s = append(s, sx...)
	}

	return s
}

var (
	normalizedEscapes [256]string   // presentation form miekg/dns gives each wire byte
	canonicalDDDFold  = [26]string{ // e.g. "\067" -> canonicalDDDFold[67 - 65] -> "\099"
		`\097`, `\098`, `\099`, `\100`, `\101`, `\102`, `\103`, `\104`, `\105`, `\106`, `\107`, `\108`, `\109`,
		`\110`, `\111`, `\112`, `\113`, `\114`, `\115`, `\116`, `\117`, `\118`, `\119`, `\120`, `\121`, `\122`,
	}
)

func init() {
	for b := range normalizedEscapes {
		s, _, _ := dns.UnpackDomainName([]byte{1, byte(b), 0}, 0)
		normalizedEscapes[b] = s[:len(s)-1]
	}
}

// nextNormalmizedByte returns normalized form of each byte in string.
func nextNormalmizedByte(s string, off, last int) (string, int) {
	c := s[off]
	off++
	switch c {
	case '.':
		return ".", off
	case '\\':
		c, off = nextEscapedByte(s, off, last)
		fallthrough
	default:
		return normalizedEscapes[c], off
	}
}

// stripTrailingBackslash removes hanging backslash that escapes nothing and returns index of the last character.
// Returns -1 if s is empty.
func stripTrailingBackslash(s string) (last int) {
	last = len(s) - 1
	for last >= 0 && s[last] == '\\' {
		last--
	}
	if (len(s)-last)%2 == 0 { // `...\` vs `...\\`
		return len(s) - 2
	}
	return len(s) - 1
}

// prevDot finds label-separator dot in [0, last].
func prevDot(s string, last int) (dot, first int) {
	for last >= 0 {
		if s[last] != '.' {
			last--
			continue
		}
		off1 := last - 1
		for off1 >= 0 && s[off1] == '\\' {
			off1--
		}
		if (last-off1)%2 != 0 { // `a\.example` vs `a\\.example`
			break
		}
		last = off1
	}
	return last, last + 1
}

// nextEscapedByte implements \DDD-aware and escape-aware advancement.
func nextEscapedByte(s string, off, last int) (byte, int) {
	if off+2 <= last {
		d0, d1, d2 := s[off]-'0', s[off+1]-'0', s[off+2]-'0'
		if d0 < 10 && d1 < 10 && d2 < 10 {
			return d0*100 + d1*10 + d2, off + 3
		}
	}
	return s[off], off + 1
}

// normalizeEscape ensures:
//   - Escapes follow decoding by [miekg/dns]
//   - fold: Fold A-Z to a-z
//   - fqdn: append . if needed
func normalizeEscape(n string, fold bool, fqdn bool) string {
	var (
		last = stripTrailingBackslash(n)
		b    strings.Builder // allocated only if there are substitutions
		cb   string
		i    int
		off  int
	)
	for j := 0; j <= last; j = off {
		cb, off = nextNormalmizedByte(n, j, last)
		if fold && len(cb) == 1 && cb[0]-'A' < 26 {
			cb = normalizedEscapes[cb[0]|0x20] // lookup to avoid allocation
		} else if cb == n[j:off] {
			continue // matched normalized form
		}
		if b.Cap() == 0 {
			b.Grow(len(n) + 1)
		}
		if i < j {
			b.WriteString(n[i:j])
		}
		if len(cb) == 1 {
			b.WriteByte(cb[0])
		} else {
			b.WriteString(cb)
		}
		i = off
	}

	dot := ""
	if fqdn && cb != "." { // cb is the last canonical token
		dot = "."
	}
	if b.Cap() == 0 {
		return n[:last+1] + dot
	}
	b.WriteString(n[i : last+1])
	b.WriteString(dot)
	return b.String()
}

// compareRelation returns the following facts:
//   - cmp: n<name (<), n=name (0) or n>name (>)
//   - nested: true if cmp!=0 and greater name is strict subdomain
//   - suffix: n[suffix:] is largest common suffix (name[suffix:] is, generally, invalid)
//   - parity: true if both n and name are either fqdn or non-fqdn
func (n Name) compareRelation(name string) (cmp int, nested bool, suffix int, parity bool) {
	var (
		a, b         = string(n), name
		adot, bdot   int
		aoff, boff   int
		alast, blast = stripTrailingBackslash(a), stripTrailingBackslash(b)
		ac, bc       byte
		afqdn, bfqdn bool
	)

	if adot, _ = prevDot(a, alast); alast >= 0 && alast == adot {
		alast--
		afqdn = true
	}
	if bdot, _ = prevDot(b, blast); blast >= 0 && blast == bdot {
		blast--
		bfqdn = true
	}
	parity = afqdn == bfqdn
	suffix = alast + 1

	//   dot       off
	//    ▼         ▼
	//  my.exampledomain.com.
	//     ▲           ▲
	//   first        last

	for alast >= 0 && blast >= 0 {
		adot, aoff = prevDot(a, alast)
		bdot, boff = prevDot(b, blast)

		for aoff <= alast && boff <= blast {
			ac, aoff = a[aoff], aoff+1
			if ac == '\\' {
				ac, aoff = nextEscapedByte(a, aoff, alast)
			}
			if ac-'A' < 26 {
				ac |= 0x20
			}

			bc, boff = b[boff], boff+1
			if bc == '\\' {
				bc, boff = nextEscapedByte(b, boff, blast)
			}
			if bc-'A' < 26 {
				bc |= 0x20
			}

			if ac != bc {
				return int(ac) - int(bc), false, suffix, parity
			}
		}

		// Shorter label means less.
		if cmp = (alast - aoff) - (blast - boff); cmp != 0 {
			return cmp, false, suffix, parity
		}

		alast = adot - 1
		blast = bdot - 1
		suffix = adot + 1
	}

	// Fewer labels means less.
	return alast - blast, true, suffix, parity
}
