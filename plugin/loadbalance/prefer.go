package loadbalance

import (
	"net"

	"github.com/miekg/dns"
)

func reorderPreferredSubnets(msg *dns.Msg, subnets []*net.IPNet) *dns.Msg {
	msg.Answer = reorderRecords(msg.Answer, subnets)
	msg.Extra = reorderRecords(msg.Extra, subnets)
	return msg
}

func reorderRecords(records []dns.RR, subnets []*net.IPNet) []dns.RR {
	out := make([]dns.RR, 0, len(records))
	if len(records) <= 1 {
		return append(out, records...)
	}

	var address, mx, rest []dns.RR
	for i, r := range records {
		switch r.Header().Rrtype {
		case dns.TypeCNAME:
			out = append(out, r)
		case dns.TypeA, dns.TypeAAAA:
			if address == nil {
				address = make([]dns.RR, 0, len(records)-i)
			}
			address = append(address, r)
		case dns.TypeMX:
			mx = append(mx, r)
		default:
			rest = append(rest, r)
		}
	}

	// Compact the private address slice after each subnet. Only unmatched
	// records reach the next subnet, in their original order.
	for _, subnet := range subnets {
		unmatched := address[:0]
		for _, r := range address {
			if ip := extractIP(r); ip != nil && subnet.Contains(ip) {
				out = append(out, r)
			} else {
				unmatched = append(unmatched, r)
			}
		}
		address = unmatched
	}

	out = append(out, address...)
	out = append(out, mx...)
	out = append(out, rest...)
	return out
}

func extractIP(rr dns.RR) net.IP {
	switch r := rr.(type) {
	case *dns.A:
		return r.A
	case *dns.AAAA:
		return r.AAAA
	default:
		return nil
	}
}
