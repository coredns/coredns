package dnssec

import (
	"strings"

	"github.com/coredns/coredns/plugin/pkg/response"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

// nsec returns an NSEC useful for NXDOMAIN responses.
// See https://datatracker.ietf.org/doc/html/draft-valsorda-dnsop-black-lies-00
// For example, a request for the non-existing name a.example.com would
// cause the following NSEC record to be generated:
//
//	a.example.com. 3600 IN NSEC \000.a.example.com. ( RRSIG NSEC ... )
//
// This inturn makes every NXDOMAIN answer a NODATA one, don't forget to flip
// the header rcode to NOERROR.
func (d Dnssec) nsec(state request.Request, mt response.Type, ttl, incep, expir uint32, server string) ([]dns.RR, error) {
	nsec := &dns.NSEC{}
	nsec.Hdr = dns.RR_Header{Name: state.QName(), Ttl: ttl, Class: dns.ClassINET, Rrtype: dns.TypeNSEC}
	nsec.NextDomain = "\\000." + state.QName()
	if state.QName() == "." {
		nsec.NextDomain = "\\000." // If You want to play as root server
	}
	if state.Name() == state.Zone {
		nsec.TypeBitMap = filter(state.QType(), apexBitmap[:], mt)
	} else if mt == response.Delegation || state.QType() == dns.TypeDS {
		nsec.TypeBitMap = delegationBitmap[:]
		if mt == response.Delegation {
			labels := dns.SplitDomainName(state.QName())
			labels[0] += "\\000"
			nsec.NextDomain = strings.Join(labels, ".") + "."
		}
	} else {
		nsec.TypeBitMap = filter(state.QType(), zoneBitmap[:], mt)
	}

	sigs, err := d.sign([]dns.RR{nsec}, state.Zone, ttl, incep, expir, server)
	if err != nil {
		return nil, err
	}

	res := make([]dns.RR, len(sigs)+1)
	copy(res, sigs)
	res[len(sigs)] = nsec
	return res, nil
}

// The NSEC type bit maps we return. The server does not know which types a name really has, so these list the
// types a name may have. A validating resolver may answer "no data" from a cached NSEC for any type that is not
// listed (RFC 8198), so a type that is missing here can be denied even though the backend serves it. Listing a
// type the name does not have only makes the resolver ask. Keep the types in ascending numeric order.
var (
	delegationBitmap = [...]uint16{dns.TypeA, dns.TypeNS, dns.TypeHINFO, dns.TypeTXT, dns.TypeAAAA, dns.TypeLOC, dns.TypeSRV, dns.TypeCERT, dns.TypeSSHFP, dns.TypeRRSIG, dns.TypeNSEC, dns.TypeTLSA, dns.TypeHIP, dns.TypeOPENPGPKEY, dns.TypeSPF}
	zoneBitmap       = [...]uint16{dns.TypeA, dns.TypePTR, dns.TypeHINFO, dns.TypeMX, dns.TypeTXT, dns.TypeAAAA, dns.TypeLOC, dns.TypeSRV, dns.TypeNAPTR, dns.TypeCERT, dns.TypeSSHFP, dns.TypeRRSIG, dns.TypeNSEC, dns.TypeTLSA, dns.TypeSMIMEA, dns.TypeHIP, dns.TypeOPENPGPKEY, dns.TypeSVCB, dns.TypeHTTPS, dns.TypeSPF, dns.TypeURI, dns.TypeCAA}
	apexBitmap       = [...]uint16{dns.TypeA, dns.TypeNS, dns.TypeSOA, dns.TypePTR, dns.TypeHINFO, dns.TypeMX, dns.TypeTXT, dns.TypeAAAA, dns.TypeLOC, dns.TypeSRV, dns.TypeNAPTR, dns.TypeCERT, dns.TypeSSHFP, dns.TypeRRSIG, dns.TypeNSEC, dns.TypeDNSKEY, dns.TypeTLSA, dns.TypeSMIMEA, dns.TypeHIP, dns.TypeCDS, dns.TypeCDNSKEY, dns.TypeOPENPGPKEY, dns.TypeSVCB, dns.TypeHTTPS, dns.TypeSPF, dns.TypeURI, dns.TypeCAA}
)

// filter returns bitmap without t. If mt is not a NODATA or NXDOMAIN response, or t is NSEC, it returns the
// entire bitmap.
func filter(t uint16, bitmap []uint16, mt response.Type) []uint16 {
	if mt != response.NoData && mt != response.NameError || t == dns.TypeNSEC {
		return bitmap
	}
	out := make([]uint16, 0, len(bitmap))
	for _, b := range bitmap {
		if b != t {
			out = append(out, b)
		}
	}
	return out
}
