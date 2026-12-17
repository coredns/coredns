package dnsserver

import "github.com/miekg/dns"

// tsigResponse retains the verified request data needed to sign one response.
// The tsig plugin removes the TSIG record from the request before dispatch.
type tsigResponse struct {
	key, algorithm     string
	secret, requestMAC string
	fudge              uint16
	badTime            bool
}

func (t *tsigResponse) verify(wire []byte, req *dns.TSIG, secret string) error {
	err := dns.TsigVerify(wire, secret, "", false)
	// TsigVerify checks the MAC before the time. BADTIME replies must also
	// be signed and must carry the client's fudge (RFC 8945, section 5.2.3).
	if err == nil || err == dns.ErrTime {
		t.key, t.algorithm = req.Hdr.Name, req.Algorithm
		t.secret, t.requestMAC = secret, req.MAC
		t.fudge, t.badTime = req.Fudge, err == dns.ErrTime
	}
	return err
}

// pack signs the final DNS message on transports that don't use the
// miekg/dns response writer. The plugin decides whether to attach a TSIG.
func (t *tsigResponse) pack(m *dns.Msg) ([]byte, error) {
	rr := m.IsTsig()
	if rr == nil {
		return m.Pack()
	}
	if rr.Error == dns.RcodeBadKey || rr.Error == dns.RcodeBadSig {
		// An unsigned error must not echo the request MAC (RFC 8945, section 5.3.2).
		reply := m.Copy()
		sig := reply.IsTsig()
		sig.MAC, sig.MACSize = "", 0
		return reply.Pack()
	}
	// Never use the request's secret for another key or algorithm.
	if t.requestMAC == "" || rr.Hdr.Name != t.key || rr.Algorithm != t.algorithm {
		return m.Pack()
	}
	if t.badTime && rr.Error != dns.RcodeBadTime {
		return m.Pack()
	}

	// TsigGenerate removes the TSIG and fills in fields on the record.
	reply := m.Copy()
	if t.badTime {
		reply.IsTsig().Fudge = t.fudge
	}
	wire, _, err := dns.TsigGenerate(reply, t.secret, t.requestMAC, false)
	return wire, err
}
