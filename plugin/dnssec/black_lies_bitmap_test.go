package dnssec

import (
	"testing"
	"time"

	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

const server = "dns//."

func TestBlackLiesBitmapNoData(t *testing.T) {
	d, rm1, rm2 := newDnssec(t, []string{"example.org."})
	defer rm1()
	defer rm2()

	m := testTLSAMsg()
	state := request.Request{Req: m, Zone: "example.org."}
	m = d.Sign(state, time.Now().UTC(), server)

	var nsec *dns.NSEC
	for _, r := range m.Ns {
		if r.Header().Rrtype == dns.TypeNSEC {
			nsec = r.(*dns.NSEC)
		}
	}
	for _, b := range nsec.TypeBitMap {
		if b == dns.TypeTLSA {
			t.Errorf("Type TLSA should not be present in the type bitmap: %v", nsec.TypeBitMap)
		}
	}
}
func TestBlackLiesBitmapNameError(t *testing.T) {
	d, rm1, rm2 := newDnssec(t, []string{"example.org."})
	defer rm1()
	defer rm2()

	m := testTLSAMsg()
	m.Rcode = dns.RcodeNameError // change to name error
	state := request.Request{Req: m, Zone: "example.org."}
	m = d.Sign(state, time.Now().UTC(), server)

	var nsec *dns.NSEC
	for _, r := range m.Ns {
		if r.Header().Rrtype == dns.TypeNSEC {
			nsec = r.(*dns.NSEC)
		}
	}
	for _, b := range nsec.TypeBitMap {
		if b == dns.TypeTLSA {
			t.Errorf("Type TLSA should not be present in the type bitmap: %v", nsec.TypeBitMap)
		}
	}
}

// TestBlackLiesBitmapListsServedTypes checks that the NSEC of a NODATA answer lists the types a backend commonly
// serves. A validating resolver that reuses the NSEC (RFC 8198) answers "no data" for every type that is missing.
func TestBlackLiesBitmapListsServedTypes(t *testing.T) {
	d, rm1, rm2 := newDnssec(t, []string{"example.org."})
	defer rm1()
	defer rm2()

	common := []uint16{dns.TypeA, dns.TypePTR, dns.TypeMX, dns.TypeTXT, dns.TypeAAAA, dns.TypeSRV, dns.TypeNAPTR,
		dns.TypeSSHFP, dns.TypeRRSIG, dns.TypeNSEC, dns.TypeSMIMEA, dns.TypeSVCB, dns.TypeHTTPS, dns.TypeURI, dns.TypeCAA}
	tests := []struct {
		qname string
		want  []uint16
	}{
		{"www.example.org.", common},
		{"example.org.", append([]uint16{dns.TypeNS, dns.TypeSOA, dns.TypeDNSKEY, dns.TypeCDS, dns.TypeCDNSKEY}, common...)},
	}
	for _, tc := range tests {
		m := &dns.Msg{MsgHdr: dns.MsgHdr{Rcode: dns.RcodeSuccess},
			Question: []dns.Question{{Name: tc.qname, Qclass: dns.ClassINET, Qtype: dns.TypeTLSA}},
			Ns:       []dns.RR{test.SOA("example.org.	1800	IN	SOA	linode.example.org. miek.example.org. 1461471181 14400 3600 604800 14400")},
		}
		state := request.Request{Req: m, Zone: "example.org."}
		m = d.Sign(state, time.Now().UTC(), server)

		var nsec *dns.NSEC
		for _, r := range m.Ns {
			if r.Header().Rrtype == dns.TypeNSEC {
				nsec = r.(*dns.NSEC)
			}
		}
		if nsec == nil {
			t.Fatalf("%s: no NSEC in the authority section", tc.qname)
		}
		have := map[uint16]bool{}
		for i, b := range nsec.TypeBitMap {
			have[b] = true
			if i > 0 && nsec.TypeBitMap[i-1] >= b {
				t.Errorf("%s: type bitmap is not in ascending order: %v", tc.qname, nsec.TypeBitMap)
			}
		}
		for _, w := range tc.want {
			if !have[w] {
				t.Errorf("%s: type %s should be present in the type bitmap: %v", tc.qname, dns.TypeToString[w], nsec.TypeBitMap)
			}
		}
		if have[dns.TypeTLSA] {
			t.Errorf("%s: the queried type TLSA should not be present in the type bitmap: %v", tc.qname, nsec.TypeBitMap)
		}
	}
}

func testTLSAMsg() *dns.Msg {
	return &dns.Msg{MsgHdr: dns.MsgHdr{Rcode: dns.RcodeSuccess},
		Question: []dns.Question{{Name: "25._tcp.example.org.", Qclass: dns.ClassINET, Qtype: dns.TypeTLSA}},
		Ns:       []dns.RR{test.SOA("example.org.	1800	IN	SOA	linode.example.org. miek.example.org. 1461471181 14400 3600 604800 14400")},
	}
}

func TestBlackLiesBitmapNoDataBelowApexKeepsMX(t *testing.T) {
	d, rm1, rm2 := newDnssec(t, []string{"example.org."})
	defer rm1()
	defer rm2()

	m := &dns.Msg{MsgHdr: dns.MsgHdr{Rcode: dns.RcodeSuccess},
		Question: []dns.Question{{Name: "host.example.org.", Qclass: dns.ClassINET, Qtype: dns.TypeA}},
		Ns:       []dns.RR{test.SOA("example.org.	1800	IN	SOA	linode.example.org. miek.example.org. 1461471181 14400 3600 604800 14400")},
	}
	state := request.Request{Req: m, Zone: "example.org."}
	m = d.Sign(state, time.Now().UTC(), server)

	var nsec *dns.NSEC
	for _, r := range m.Ns {
		if r.Header().Rrtype == dns.TypeNSEC {
			nsec = r.(*dns.NSEC)
		}
	}
	if nsec == nil {
		t.Fatal("expected an NSEC record in the authority section")
	}
	hasMX := false
	for _, b := range nsec.TypeBitMap {
		if b == dns.TypeA {
			t.Errorf("Type A should not be present in the type bitmap: %v", nsec.TypeBitMap)
		}
		if b == dns.TypeMX {
			hasMX = true
		}
	}
	if !hasMX {
		t.Errorf("Type MX should be present in the type bitmap: %v", nsec.TypeBitMap)
	}
}
