package file

import (
	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/pkg/dnsutil"

	"github.com/miekg/dns"
)

// maxDomainNameWireLength is the maximum length of a domain name in wire
// format, including the label length octets and the root label (RFC 1035,
// section 2.3.4).
const maxDomainNameWireLength = 255

// fitsInDomainNameWireFormat reports whether the presentation form name fits
// in the DNS wire format limit. Packing checks the escapes as well, so labels
// written as \DDD are measured by their decoded size.
func fitsInDomainNameWireFormat(name string) bool {
	buf := make([]byte, maxDomainNameWireLength)
	_, err := dns.PackDomainName(name, buf, 0, nil, false)
	return err == nil
}

// substituteDNAME performs the DNAME substitution defined by RFC 6672,
// assuming the QTYPE of the query is not DNAME. It returns an empty
// string if there is no match. The ok result is false when the substituted
// name exceeds the wire format limit, which RFC 6672 section 2.2 answers with
// YXDOMAIN.
func substituteDNAME(qname, owner, target string) (name string, ok bool) {
	if plugin.Name(owner).Contains(qname) {
		labels := dns.SplitDomainName(qname)
		labels = append(labels[0:len(labels)-dns.CountLabel(owner)], dns.SplitDomainName(target)...)

		name = dnsutil.Join(labels...)
		return name, fitsInDomainNameWireFormat(name)
	}

	return "", true
}

// synthesizeCNAME returns a CNAME RR pointing to the resulting name of
// the DNAME substitution. The owner name of the CNAME is the QNAME of
// the query and the TTL is the same as the corresponding DNAME RR.
//
// It returns a nil record if the DNAME substitution has no match. The ok
// result is false when the substitution result is too long to be encoded.
func synthesizeCNAME(qname string, d *dns.DNAME) (*dns.CNAME, bool) {
	target, ok := substituteDNAME(qname, d.Header().Name, d.Target)
	if target == "" || !ok {
		return nil, ok
	}

	r := new(dns.CNAME)
	r.Hdr = dns.RR_Header{
		Name:   qname,
		Rrtype: dns.TypeCNAME,
		Class:  dns.ClassINET,
		Ttl:    d.Header().Ttl,
	}
	r.Target = target

	return r, true
}
