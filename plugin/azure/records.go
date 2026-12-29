package azure

import (
	"fmt"
	"math"
	"net/netip"

	"github.com/coredns/coredns/plugin/file"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/privatedns/armprivatedns/v2"
	"github.com/miekg/dns"
)

// The private SDK uses distinct Go types for the same record payloads.
// Convert those pointers once so both APIs use the same DNS validation.
func privateRecords(p *armprivatedns.RecordSetProperties) *armdns.RecordSetProperties {
	r := &armdns.RecordSetProperties{
		Fqdn: p.Fqdn, TTL: p.TTL,
		CnameRecord: (*armdns.CnameRecord)(p.CnameRecord),
		SoaRecord:   (*armdns.SoaRecord)(p.SoaRecord),
	}
	for _, a := range p.ARecords {
		r.ARecords = append(r.ARecords, (*armdns.ARecord)(a))
	}
	for _, a := range p.AaaaRecords {
		r.AaaaRecords = append(r.AaaaRecords, (*armdns.AaaaRecord)(a))
	}
	for _, mx := range p.MxRecords {
		r.MxRecords = append(r.MxRecords, (*armdns.MxRecord)(mx))
	}
	for _, ptr := range p.PtrRecords {
		r.PtrRecords = append(r.PtrRecords, (*armdns.PtrRecord)(ptr))
	}
	for _, srv := range p.SrvRecords {
		r.SrvRecords = append(r.SrvRecords, (*armdns.SrvRecord)(srv))
	}
	for _, txt := range p.TxtRecords {
		r.TxtRecords = append(r.TxtRecords, (*armdns.TxtRecord)(txt))
	}
	return r
}

func valid16(n *int32) bool {
	return n != nil && *n >= 0 && *n <= math.MaxUint16
}

func valid32(n *int64) bool {
	return n != nil && *n >= 0 && *n <= math.MaxUint32
}

// insertRecords rejects an incomplete record set so a failed refresh cannot
// replace the last good zone with a partial one.
func insertRecords(z *file.Zone, p *armdns.RecordSetProperties) error {
	if p.Fqdn == nil || *p.Fqdn == "" || !valid32(p.TTL) {
		return fmt.Errorf("missing record name or invalid TTL")
	}
	name := dns.Fqdn(*p.Fqdn)
	header := func(kind uint16) dns.RR_Header {
		return dns.RR_Header{Name: name, Rrtype: kind, Class: dns.ClassINET, Ttl: uint32(*p.TTL)} // #nosec G115 -- checked by valid32
	}
	for _, a := range p.ARecords {
		if a == nil || a.IPv4Address == nil {
			return fmt.Errorf("missing A record address for %s", name)
		}
		ip, err := netip.ParseAddr(*a.IPv4Address)
		if err != nil || !ip.Is4() {
			return fmt.Errorf("invalid A record address for %s", name)
		}
		z.Insert(&dns.A{Hdr: header(dns.TypeA), A: ip.AsSlice()})
	}
	for _, a := range p.AaaaRecords {
		if a == nil || a.IPv6Address == nil {
			return fmt.Errorf("missing AAAA record address for %s", name)
		}
		ip, err := netip.ParseAddr(*a.IPv6Address)
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return fmt.Errorf("invalid AAAA record address for %s", name)
		}
		z.Insert(&dns.AAAA{Hdr: header(dns.TypeAAAA), AAAA: ip.AsSlice()})
	}
	if c := p.CnameRecord; c != nil {
		if c.Cname == nil {
			return fmt.Errorf("missing CNAME target for %s", name)
		}
		z.Insert(&dns.CNAME{Hdr: header(dns.TypeCNAME), Target: dns.Fqdn(*c.Cname)})
	}
	for _, mx := range p.MxRecords {
		if mx == nil || mx.Exchange == nil || !valid16(mx.Preference) {
			return fmt.Errorf("invalid MX record for %s", name)
		}
		z.Insert(&dns.MX{Hdr: header(dns.TypeMX), Mx: dns.Fqdn(*mx.Exchange),
			Preference: uint16(*mx.Preference)}) // #nosec G115 -- checked by valid16
	}
	for _, ns := range p.NsRecords {
		if ns == nil || ns.Nsdname == nil {
			return fmt.Errorf("invalid NS record for %s", name)
		}
		z.Insert(&dns.NS{Hdr: header(dns.TypeNS), Ns: dns.Fqdn(*ns.Nsdname)})
	}
	for _, ptr := range p.PtrRecords {
		if ptr == nil || ptr.Ptrdname == nil {
			return fmt.Errorf("invalid PTR record for %s", name)
		}
		z.Insert(&dns.PTR{Hdr: header(dns.TypePTR), Ptr: dns.Fqdn(*ptr.Ptrdname)})
	}
	if soa := p.SoaRecord; soa != nil {
		if soa.Host == nil || soa.Email == nil || !valid32(soa.SerialNumber) || !valid32(soa.MinimumTTL) ||
			!valid32(soa.ExpireTime) || !valid32(soa.RetryTime) || !valid32(soa.RefreshTime) {
			return fmt.Errorf("invalid SOA record for %s", name)
		}
		z.Insert(&dns.SOA{Hdr: header(dns.TypeSOA), Ns: dns.Fqdn(*soa.Host), Mbox: dns.Fqdn(*soa.Email),
			Serial:  uint32(*soa.SerialNumber), // #nosec G115 -- checked by valid32
			Minttl:  uint32(*soa.MinimumTTL),   // #nosec G115 -- checked by valid32
			Expire:  uint32(*soa.ExpireTime),   // #nosec G115 -- checked by valid32
			Retry:   uint32(*soa.RetryTime),    // #nosec G115 -- checked by valid32
			Refresh: uint32(*soa.RefreshTime),  // #nosec G115 -- checked by valid32
		})
	}
	for _, srv := range p.SrvRecords {
		if srv == nil || srv.Target == nil || !valid16(srv.Port) || !valid16(srv.Weight) || !valid16(srv.Priority) {
			return fmt.Errorf("invalid SRV record for %s", name)
		}
		z.Insert(&dns.SRV{Hdr: header(dns.TypeSRV), Target: dns.Fqdn(*srv.Target),
			Priority: uint16(*srv.Priority), // #nosec G115 -- checked by valid16
			Weight:   uint16(*srv.Weight),   // #nosec G115 -- checked by valid16
			Port:     uint16(*srv.Port),     // #nosec G115 -- checked by valid16
		})
	}
	for _, txt := range p.TxtRecords {
		if txt == nil || txt.Value == nil {
			return fmt.Errorf("invalid TXT record for %s", name)
		}
		parts := make([]string, len(txt.Value))
		for i, part := range txt.Value {
			if part == nil {
				return fmt.Errorf("missing TXT value for %s", name)
			}
			parts[i] = *part
		}
		z.Insert(&dns.TXT{Hdr: header(dns.TypeTXT), Txt: parts})
	}
	return nil
}
