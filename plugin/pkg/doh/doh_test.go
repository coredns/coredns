package doh

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/miekg/dns"
)

func TestDoH(t *testing.T) {
	tests := map[string]struct {
		method string
		url    string
	}{
		"POST request over HTTPS":       {method: http.MethodPost, url: "https://example.org:443"},
		"POST request over HTTP":        {method: http.MethodPost, url: "http://example.org:443"},
		"POST request without protocol": {method: http.MethodPost, url: "example.org:443"},
		"GET request over HTTPS":        {method: http.MethodGet, url: "https://example.org:443"},
		"GET request over HTTP":         {method: http.MethodGet, url: "http://example.org"},
		"GET request without protocol":  {method: http.MethodGet, url: "example.org:443"},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			m := new(dns.Msg)
			m.SetQuestion("example.org.", dns.TypeDNSKEY)

			req, err := NewRequest(test.method, test.url, "example.org", m)
			if err != nil {
				t.Errorf("Failure to make request: %s", err)
			}

			m, err = RequestToMsg(req)
			if err != nil {
				t.Fatalf("Failure to get message from request: %s", err)
			}

			if x := m.Question[0].Name; x != "example.org." {
				t.Errorf("Qname expected %s, got %s", "example.org.", x)
			}
			if x := m.Question[0].Qtype; x != dns.TypeDNSKEY {
				t.Errorf("Qname expected %d, got %d", x, dns.TypeDNSKEY)
			}
		})
	}
}

func TestDoHGETRejectsOversizedDNSQuery(t *testing.T) {
	// Exceeding max size 65536
	raw := make([]byte, 65536+1)
	b64 := b64Enc.EncodeToString(raw)

	req, err := http.NewRequest(
		http.MethodGet,
		"https://example.org"+Path+"?dns="+b64,
		nil,
	)
	if err != nil {
		t.Fatalf("failed to build request: %v", err)
	}

	_, err = RequestToMsg(req)
	if err == nil {
		t.Fatalf("expected oversized GET dns query to be rejected")
	}
	if err.Error() != "dns query too large" {
		t.Fatalf("expected %q, got %v", "dns query too large", err)
	}
}

func TestResponseToMsgNon2xxStatus(t *testing.T) {
	reply := new(dns.Msg)
	reply.SetQuestion("example.org.", dns.TypeA)
	reply.Response = true
	reply.Answer = []dns.RR{&dns.A{
		Hdr: dns.RR_Header{Name: "example.org.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
		A:   []byte{192, 0, 2, 1},
	}}
	validBody, err := reply.Pack()
	if err != nil {
		t.Fatalf("failed to pack DNS reply: %v", err)
	}

	tests := map[string]struct {
		status int
		body   []byte
	}{
		"HTTP 500 with DNS body":     {status: http.StatusInternalServerError, body: validBody},
		"HTTP 500 with 12-byte text": {status: http.StatusInternalServerError, body: []byte("No response\n")},
		"HTTP 503 with DNS body":     {status: http.StatusServiceUnavailable, body: validBody},
		"HTTP 404 with empty body":   {status: http.StatusNotFound, body: nil},
		"HTTP 302 with DNS body":     {status: http.StatusFound, body: validBody},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			resp := &http.Response{
				StatusCode: test.status,
				Status:     http.StatusText(test.status),
				Body:       io.NopCloser(bytes.NewReader(test.body)),
			}
			m, err := ResponseToMsg(resp)
			if err == nil {
				t.Fatalf("expected error for HTTP %d, got message %v", test.status, m)
			}
		})
	}
}

func TestResponseToMsg2xxStatus(t *testing.T) {
	reply := new(dns.Msg)
	reply.SetQuestion("example.org.", dns.TypeA)
	reply.Response = true
	buf, err := reply.Pack()
	if err != nil {
		t.Fatalf("failed to pack DNS reply: %v", err)
	}

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Body:       io.NopCloser(bytes.NewReader(buf)),
	}
	m, err := ResponseToMsg(resp)
	if err != nil {
		t.Fatalf("unexpected error for HTTP 200: %v", err)
	}
	if m == nil || len(m.Question) != 1 || m.Question[0].Name != "example.org." {
		t.Fatalf("unexpected response message: %v", m)
	}
}
