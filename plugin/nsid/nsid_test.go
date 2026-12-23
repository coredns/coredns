package nsid

import (
	"context"
	"encoding/hex"
	"testing"

	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/cache"
	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/plugin/whoami"

	"github.com/miekg/dns"
)

func TestNsid(t *testing.T) {
	em := Nsid{
		Data: "NSID",
	}

	tests := []struct {
		next          plugin.Handler
		qname         string
		qtype         uint16
		expectedCode  int
		expectedReply string
		expectedErr   error
	}{
		{
			next:          whoami.Whoami{},
			qname:         ".",
			expectedCode:  dns.RcodeSuccess,
			expectedReply: hex.EncodeToString([]byte("NSID")),
			expectedErr:   nil,
		},
	}

	ctx := context.TODO()

	for i, tc := range tests {
		req := new(dns.Msg)
		if tc.qtype == 0 {
			tc.qtype = dns.TypeA
		}
		req.SetQuestion(dns.Fqdn(tc.qname), tc.qtype)
		req.Question[0].Qclass = dns.ClassINET

		req.SetEdns0(4096, false)
		option := req.Extra[0].(*dns.OPT)
		option.Option = append(option.Option, &dns.EDNS0_NSID{Code: dns.EDNS0NSID, Nsid: ""})
		em.Next = tc.next

		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		code, err := em.ServeDNS(ctx, rec, req)

		if err != tc.expectedErr {
			t.Errorf("Test %d: Expected error %v, but got %v", i, tc.expectedErr, err)
		}
		if code != tc.expectedCode {
			t.Errorf("Test %d: Expected status code %d, but got %d", i, tc.expectedCode, code)
		}
		if tc.expectedReply != "" {
			for _, extra := range rec.Msg.Extra {
				if option, ok := extra.(*dns.OPT); ok {
					e := option.Option[0].(*dns.EDNS0_NSID)
					if e.Nsid != tc.expectedReply {
						t.Errorf("Test %d: Expected answer %s, but got %s", i, tc.expectedReply, e.Nsid)
					}
				}
			}
		}
	}
}

func TestNsidCache(t *testing.T) {
	em := Nsid{
		Data: "NSID",
	}
	c := cache.New()

	tests := []struct {
		next          plugin.Handler
		qname         string
		qtype         uint16
		expectedCode  int
		expectedReply string
		expectedErr   error
	}{
		{
			next:          whoami.Whoami{},
			qname:         ".",
			expectedCode:  dns.RcodeSuccess,
			expectedReply: hex.EncodeToString([]byte("NSID")),
			expectedErr:   nil,
		},
	}

	ctx := context.TODO()

	for i, tc := range tests {
		req := new(dns.Msg)
		if tc.qtype == 0 {
			tc.qtype = dns.TypeA
		}
		req.SetQuestion(dns.Fqdn(tc.qname), tc.qtype)
		req.Question[0].Qclass = dns.ClassINET

		req.SetEdns0(4096, false)
		option := req.Extra[0].(*dns.OPT)
		option.Option = append(option.Option, &dns.EDNS0_NSID{Code: dns.EDNS0NSID, Nsid: ""})
		em.Next = tc.next

		rec := dnstest.NewRecorder(&test.ResponseWriter{})

		c.Next = em
		code, err := c.ServeDNS(ctx, rec, req)

		if err != tc.expectedErr {
			t.Errorf("Test %d: Expected error %v, but got %v", i, tc.expectedErr, err)
		}
		if code != tc.expectedCode {
			t.Errorf("Test %d: Expected status code %d, but got %d", i, tc.expectedCode, code)
		}
		if tc.expectedReply != "" {
			for _, extra := range rec.Msg.Extra {
				if option, ok := extra.(*dns.OPT); ok {
					e := option.Option[0].(*dns.EDNS0_NSID)
					if e.Nsid != tc.expectedReply {
						t.Errorf("Test %d: Expected answer %s, but got %s", i, tc.expectedReply, e.Nsid)
					}
				}
			}
		}
	}
}

func TestNsidPreservesEDNS0Fields(t *testing.T) {
	wantNSID := hex.EncodeToString([]byte("NSID"))

	tests := []struct {
		name     string
		reqSize  uint16
		reqDo    bool
		wantSize uint16
		wantDo   bool
	}{
		{
			name:     "DO false preserved",
			reqSize:  4096,
			reqDo:    false,
			wantSize: 4096,
			wantDo:   false,
		},
		{
			name:     "DO true preserved",
			reqSize:  1232,
			reqDo:    true,
			wantSize: 1232,
			wantDo:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			em := Nsid{Data: "NSID", Next: whoami.Whoami{}}
			req := new(dns.Msg)
			req.SetQuestion(".", dns.TypeA)
			req.SetEdns0(tc.reqSize, tc.reqDo)
			opt := req.IsEdns0()
			opt.Option = append(opt.Option, &dns.EDNS0_NSID{Code: dns.EDNS0NSID})

			rec := dnstest.NewRecorder(&test.ResponseWriter{})
			code, err := em.ServeDNS(context.Background(), rec, req)
			if err != nil {
				t.Fatalf("ServeDNS returned error: %v", err)
			}
			if code != dns.RcodeSuccess {
				t.Fatalf("ServeDNS code = %d, want %d", code, dns.RcodeSuccess)
			}

			resOpt := rec.Msg.IsEdns0()
			if resOpt == nil {
				t.Fatalf("expected OPT record in response")
			}
			if resOpt.Do() != tc.wantDo {
				t.Errorf("response DO = %t, want %t", resOpt.Do(), tc.wantDo)
			}
			if resOpt.UDPSize() != tc.wantSize {
				t.Errorf("response UDPSize = %d, want %d", resOpt.UDPSize(), tc.wantSize)
			}
			if len(resOpt.Option) != 1 {
				t.Fatalf("expected 1 EDNS0 option, got %d", len(resOpt.Option))
			}
			nsidOpt, ok := resOpt.Option[0].(*dns.EDNS0_NSID)
			if !ok || nsidOpt.Nsid != wantNSID {
				t.Errorf("response NSID = %#v, want %q", resOpt.Option[0], wantNSID)
			}
		})
	}
}

func TestNsidPreservesTrailingTSIG(t *testing.T) {
	wantNSID := hex.EncodeToString([]byte("NSID"))
	next := plugin.HandlerFunc(func(_ context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
		resp := new(dns.Msg)
		resp.SetReply(r)
		resp.SetTsig("key.example.", dns.HmacSHA256, 300, 0)
		return dns.RcodeSuccess, w.WriteMsg(resp)
	})

	em := Nsid{Data: "NSID", Next: next}
	req := new(dns.Msg)
	req.SetQuestion("example.org.", dns.TypeA)
	req.SetEdns0(1232, false)
	req.IsEdns0().Option = append(req.IsEdns0().Option, &dns.EDNS0_NSID{Code: dns.EDNS0NSID})

	rec := dnstest.NewRecorder(&test.ResponseWriter{})
	if _, err := em.ServeDNS(context.Background(), rec, req); err != nil {
		t.Fatalf("ServeDNS returned error: %v", err)
	}

	if rec.Msg.IsTsig() == nil {
		t.Fatalf("expected TSIG to remain the last RR in Extra, got %v", rec.Msg.Extra)
	}
	resOpt := rec.Msg.IsEdns0()
	if resOpt == nil {
		t.Fatalf("expected OPT record in response")
	}
	if resOpt.Do() {
		t.Errorf("response DO = true, want false")
	}
	if len(resOpt.Option) != 1 {
		t.Fatalf("expected 1 EDNS0 option, got %d", len(resOpt.Option))
	}
	nsidOpt, ok := resOpt.Option[0].(*dns.EDNS0_NSID)
	if !ok || nsidOpt.Nsid != wantNSID {
		t.Errorf("response NSID = %#v, want %q", resOpt.Option[0], wantNSID)
	}
}

func TestNsidEmptyAdditional(t *testing.T) {
	wantNSID := hex.EncodeToString([]byte("NSID"))
	next := plugin.HandlerFunc(func(_ context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
		resp := new(dns.Msg)
		resp.SetReply(r)
		return dns.RcodeSuccess, w.WriteMsg(resp)
	})

	req := new(dns.Msg)
	req.SetQuestion("example.org.", dns.TypeA)
	req.SetEdns0(1232, false)
	req.IsEdns0().Option = append(req.IsEdns0().Option, &dns.EDNS0_NSID{Code: dns.EDNS0NSID})

	rec := dnstest.NewRecorder(&test.ResponseWriter{})
	if _, err := (Nsid{Data: "NSID", Next: next}).ServeDNS(context.Background(), rec, req); err != nil {
		t.Fatal(err)
	}
	if len(rec.Msg.Extra) != 1 || rec.Msg.IsEdns0() == nil {
		t.Fatalf("expected only the OPT in Extra, got %v", rec.Msg.Extra)
	}
	resOpt := rec.Msg.IsEdns0()
	if resOpt.Do() {
		t.Errorf("response DO = true, want false")
	}
	if len(resOpt.Option) != 1 {
		t.Fatalf("expected 1 EDNS0 option, got %d", len(resOpt.Option))
	}
	nsidOpt, ok := resOpt.Option[0].(*dns.EDNS0_NSID)
	if !ok || nsidOpt.Nsid != wantNSID {
		t.Errorf("response NSID = %#v, want %q", resOpt.Option[0], wantNSID)
	}
}
