package metrics

import (
	"bytes"
	"strings"
	"testing"

	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

type inmemoryWriter struct {
	test.ResponseWriter
	written []byte
}

func (r *inmemoryWriter) WriteMsg(m *dns.Msg) error {
	r.written, _ = m.Pack()
	return r.ResponseWriter.WriteMsg(m)
}

func (r *inmemoryWriter) Write(buf []byte) (int, error) {
	r.written = buf
	return r.ResponseWriter.Write(buf)
}

func TestRecorder_PluginTracker(t *testing.T) {
	tw := inmemoryWriter{ResponseWriter: test.ResponseWriter{}}
	rec := NewRecorder(&tw)

	// Initially Plugin should be empty
	if rec.Plugin != "" {
		t.Errorf("Expected empty Plugin, got %q", rec.Plugin)
	}
	if rec.GetPlugin() != "" {
		t.Errorf("Expected GetPlugin() to return empty string, got %q", rec.GetPlugin())
	}

	// SetPlugin should set the plugin name
	rec.SetPlugin("whoami")
	if rec.Plugin != "whoami" {
		t.Errorf("Expected Plugin to be 'whoami', got %q", rec.Plugin)
	}
	if rec.GetPlugin() != "whoami" {
		t.Errorf("Expected GetPlugin() to return 'whoami', got %q", rec.GetPlugin())
	}

	// SetPlugin should overwrite previous value
	rec.SetPlugin("cache")
	if rec.Plugin != "cache" {
		t.Errorf("Expected Plugin to be 'cache', got %q", rec.Plugin)
	}
}

func TestRecorder_WriteMsg(t *testing.T) {
	successResp := dns.Msg{}
	successResp.Answer = []dns.RR{
		test.A("a.example.org. 	1800	IN	A 127.0.0.53"),
	}

	nxdomainResp := dns.Msg{}
	nxdomainResp.Rcode = dns.RcodeNameError

	tests := []struct {
		name string
		msg  *dns.Msg
	}{
		{
			name: "should record successful response",
			msg:  &successResp,
		},
		{
			name: "should record nxdomain response",
			msg:  &nxdomainResp,
		},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tw := inmemoryWriter{ResponseWriter: test.ResponseWriter{}}
			rec := NewRecorder(&tw)

			if err := rec.WriteMsg(tt.msg); err != nil {
				t.Errorf("Test %d: WriteMsg() unexpected error %v", i, err)
			}

			if rec.Msg != tt.msg {
				t.Errorf("Test %d: Expected value %v for msg, but got %v", i, tt.msg, rec.Msg)
			}
			if rec.Len != tt.msg.Len() {
				t.Errorf("Test %d: Expected value %d for len, but got %d", i, tt.msg.Len(), rec.Len)
			}
			if rec.Rcode != tt.msg.Rcode {
				t.Errorf("Test %d: Expected value %d for rcode, but got %d", i, tt.msg.Rcode, rec.Rcode)
			}
		})
	}
}

func TestRecorderMeasuresFinalDNSPayload(t *testing.T) {
	for _, tc := range []struct {
		name string
		tcp  bool
		edns bool
	}{
		{name: "legacy UDP"},
		{name: "EDNS UDP", edns: true},
		{name: "TCP", tcp: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := new(dns.Msg).SetQuestion("metrics.example.", dns.TypeTXT)
			if tc.edns {
				req.SetEdns0(1232, false)
			}
			reply := new(dns.Msg).SetReply(req)
			for range 8 {
				reply.Answer = append(reply.Answer, &dns.TXT{
					Hdr: dns.RR_Header{Name: req.Question[0].Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60},
					Txt: []string{strings.Repeat("a", 100)},
				})
			}

			want := &inmemoryWriter{ResponseWriter: test.ResponseWriter{TCP: tc.tcp}}
			if err := request.NewScrubWriter(req.Copy(), want).WriteMsg(reply.Copy()); err != nil {
				t.Fatal(err)
			}
			got := &inmemoryWriter{ResponseWriter: test.ResponseWriter{TCP: tc.tcp}}
			rec := NewRecorder(request.NewScrubWriter(req, got))
			if err := rec.WriteMsg(reply); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.written, want.written) {
				t.Fatal("recording changed the encoded reply")
			}
			if rec.Len != len(got.written) {
				t.Errorf("recorded %d bytes, sent %d", rec.Len, len(got.written))
			}
		})
	}
}
