package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coredns/coredns/plugin/pkg/doh"
	"github.com/coredns/coredns/plugin/pkg/transport"
	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

// TestDoHTLSConfigNotShared verifies that every HTTP transport gets its own
// *tls.Config. net/http.Transport mutates TLSClientConfig.NextProtos on first
// use, so sharing one config between transports races.
func TestDoHTLSConfigNotShared(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msg, err := doh.RequestToMsg(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ret := new(dns.Msg)
		reply := ret.SetReply(msg)
		reply.Answer = append(reply.Answer, test.A("example.org. IN A 127.0.0.1"))
		buf, err := reply.Pack()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", doh.MimeType)
		w.Write(buf)
	}))
	defer s.Close()

	shared := s.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	p1 := NewProxy("TestDoHTLSConfigNotShared", s.URL, transport.HTTPS)
	p2 := NewProxy("TestDoHTLSConfigNotShared", s.URL, transport.HTTPS)
	for _, p := range []*Proxy{p1, p2} {
		p.SetHTTPClient(&http.Client{
			Transport: http.DefaultTransport.(*http.Transport).Clone(),
			Timeout:   2 * time.Second,
		})
		p.SetTLSConfig(shared)
	}

	queryTLS1 := p1.GetTransport().httpClient.Transport.(*http.Transport).TLSClientConfig
	queryTLS2 := p2.GetTransport().httpClient.Transport.(*http.Transport).TLSClientConfig
	healthTLS1 := p1.GetHealthchecker().GetTLSConfig()
	if queryTLS1 == shared {
		t.Error("query http.Transport shares the caller's *tls.Config")
	}
	if healthTLS1 == shared || healthTLS1 == queryTLS1 {
		t.Error("health check http.Transport shares a *tls.Config with the caller or the query transport")
	}
	if queryTLS1 == queryTLS2 {
		t.Error("two proxies share one *tls.Config between their query transports")
	}
	if queryTLS1.ServerName != shared.ServerName || healthTLS1.ServerName != shared.ServerName {
		t.Error("cloned tls.Config lost the original configuration")
	}

	m := new(dns.Msg)
	m.SetQuestion("example.org.", dns.TypeA)
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 8 {
		for _, p := range []*Proxy{p1, p2} {
			wg.Add(1)
			go func(p *Proxy) {
				defer wg.Done()
				req := request.Request{W: &test.ResponseWriter{TCP: true}, Req: m.Copy()}
				if _, _, _, err := p.Connect(context.Background(), req, Options{}); err != nil {
					errs <- err
				}
			}(p)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Connect failed: %v", err)
	}
}
