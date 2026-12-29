package nomad

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/test"

	nomad "github.com/hashicorp/nomad/api"
	"github.com/miekg/dns"
)

func TestNomad(t *testing.T) {
	var demoNomad = Nomad{
		Next:    test.ErrorHandler(),
		ttl:     uint32(defaultTTL),
		Zone:    "service.nomad",
		clients: make([]*nomad.Client, 0),
	}

	var cases = []test.Case{
		{
			Qname: "example.default.service.nomad.",
			Qtype: dns.TypeA,
			Rcode: dns.RcodeSuccess,
			Answer: []dns.RR{
				test.A("example.default.service.nomad.	30	IN	A	1.2.3.4"),
			},
		},
		{
			Qname:  "example.default.service.nomad.",
			Qtype:  dns.TypeAAAA,
			Rcode:  dns.RcodeSuccess,
			Answer: []dns.RR{},
		},
		{
			Qname: "fakeipv6.default.service.nomad.",
			Qtype: dns.TypeAAAA,
			Rcode: dns.RcodeSuccess,
			Answer: []dns.RR{
				test.AAAA("fakeipv6.default.service.nomad.	30	IN	AAAA	1:2:3::4"),
			},
		},
		{
			Qname:  "fakeipv6.default.service.nomad.",
			Qtype:  dns.TypeA,
			Rcode:  dns.RcodeSuccess,
			Answer: []dns.RR{},
		},
		{
			Qname: "multi.default.service.nomad.",
			Qtype: dns.TypeA,
			Rcode: dns.RcodeSuccess,
			Answer: []dns.RR{
				test.A("multi.default.service.nomad.	30	IN	A	1.2.3.4"),
				test.A("multi.default.service.nomad.	30	IN	A	1.2.3.5"),
				test.A("multi.default.service.nomad.	30	IN	A	1.2.3.6"),
			},
		},
		{
			// The SOA bounding an NXDOMAIN goes in the authority section,
			// not the answer section.
			Qname:  "nonexistent.default.service.nomad.",
			Qtype:  dns.TypeA,
			Rcode:  dns.RcodeNameError,
			Answer: []dns.RR{},
			Ns: []dns.RR{
				test.SOA("nonexistent.default.service.nomad.	30	IN	SOA	ns1.nonexistent.default.service.nomad. hostmaster.service.nomad. 0 3600 600 86400 30"),
			},
		},
		{
			Qname:  "example.default.service.nomad.",
			Qtype:  dns.TypeSRV,
			Rcode:  dns.RcodeSuccess,
			Answer: []dns.RR{test.SRV("example.default.service.nomad.	30	IN	SRV	10 10 23202 example.default.service.nomad.")},
			Extra:  []dns.RR{test.A("example.default.service.nomad.  30       IN      A       1.2.3.4")},
		},
		{
			// The service exists, so a type the plugin does not serve must
			// get NODATA, not NXDOMAIN.
			Qname:  "example.default.service.nomad.",
			Qtype:  dns.TypeTXT,
			Rcode:  dns.RcodeSuccess,
			Answer: []dns.RR{},
		},
	}

	ctx := context.Background()

	// Setup a fake Nomad servers.
	nomadServer1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/service/example":
			w.Write([]byte(`[{"Address":"1.2.3.4","Namespace":"default","Port":23202,"ServiceName":"example"}]`))
		case "/v1/service/fakeipv6":
			w.Write([]byte(`[{"Address":"1:2:3::4","Namespace":"default","Port":8000,"ServiceName":"fakeipv6"}]`))
		case "/v1/service/multi":
			w.Write([]byte(`[{"Address":"1.2.3.4","Namespace":"default","Port":25395,"ServiceName":"multi"},{"Address":"1.2.3.5","Namespace":"default","Port":20888,"ServiceName":"multi"},{"Address":"1.2.3.6","Namespace":"default","Port":26292,"ServiceName":"multi"}]`))
		case "/v1/service/nonexistent":
			w.Write([]byte(`[]`))
		case "/v1/agent/self":
			w.Write([]byte(`{"Member":{"Name":"foobar1"}}`))
		}
	}))
	defer nomadServer1.Close()
	nomadServer2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/service/example":
			w.Write([]byte(`[{"Address":"1.2.3.4","Namespace":"default","Port":23202,"ServiceName":"example"}]`))
		case "/v1/service/fakeipv6":
			w.Write([]byte(`[{"Address":"1:2:3::4","Namespace":"default","Port":8000,"ServiceName":"fakeipv6"}]`))
		case "/v1/service/multi":
			w.Write([]byte(`[{"Address":"1.2.3.4","Namespace":"default","Port":25395,"ServiceName":"multi"},{"Address":"1.2.3.5","Namespace":"default","Port":20888,"ServiceName":"multi"},{"Address":"1.2.3.6","Namespace":"default","Port":26292,"ServiceName":"multi"}]`))
		case "/v1/service/nonexistent":
			w.Write([]byte(`[]`))
		case "/v1/agent/self":
			w.Write([]byte(`{"Member":{"Name":"foobar2"}}`))
		}
	}))
	defer nomadServer2.Close()
	nomadServer3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/service/example":
			w.Write([]byte(`[{"Address":"1.2.3.4","Namespace":"default","Port":23202,"ServiceName":"example"}]`))
		case "/v1/service/fakeipv6":
			w.Write([]byte(`[{"Address":"1:2:3::4","Namespace":"default","Port":8000,"ServiceName":"fakeipv6"}]`))
		case "/v1/service/multi":
			w.Write([]byte(`[{"Address":"1.2.3.4","Namespace":"default","Port":25395,"ServiceName":"multi"},{"Address":"1.2.3.5","Namespace":"default","Port":20888,"ServiceName":"multi"},{"Address":"1.2.3.6","Namespace":"default","Port":26292,"ServiceName":"multi"}]`))
		case "/v1/service/nonexistent":
			w.Write([]byte(`[]`))
		case "/v1/agent/self":
			w.Write([]byte(`{"Member":{"Name":"foobar3"}}`))
		}
	}))
	defer nomadServer3.Close()

	// Configure the plugin to use the fake Nomad server.
	cfg := nomad.DefaultConfig()
	cfg.Address = nomadServer1.URL
	client1, err := nomad.NewClient(cfg)
	if err != nil {
		t.Errorf("Failed to create Nomad client: %v", err)
		return
	}

	demoNomad.clients = append(demoNomad.clients, client1)

	cfg = nomad.DefaultConfig()
	cfg.Address = nomadServer2.URL
	client2, err := nomad.NewClient(cfg)
	if err != nil {
		t.Errorf("Failed to create Nomad client: %v", err)
		return
	}

	demoNomad.clients = append(demoNomad.clients, client2)

	cfg = nomad.DefaultConfig()
	cfg.Address = nomadServer3.URL
	client3, err := nomad.NewClient(cfg)
	if err != nil {
		t.Errorf("Failed to create Nomad client: %v", err)
		return
	}
	demoNomad.clients = append(demoNomad.clients, client3)

	client, _ := demoNomad.getClient()
	if client != client1 {
		t.Errorf("Expected client1")
	}

	nomadServer1.Close()

	client, _ = demoNomad.getClient()
	if client == client1 {
		t.Errorf("Expected client2")
	}

	client, err = demoNomad.getClient()
	if err != nil {
		t.Errorf("Expected no error, but got %v", err)
	}
	if client == nil {
		t.Errorf("Expected client2 but got nil")
	}
	if client != client2 {
		t.Errorf("Expected client2")
	}

	runTests(ctx, t, &demoNomad, cases)
}

// TestNomadConfiguredNamespaceOverridesQuery is a request-level regression test for the
// configured `namespace` directive: it must override the namespace segment carried in
// the query name, and must leave existing per-query behavior untouched when unset.
func TestNomadConfiguredNamespaceOverridesQuery(t *testing.T) {
	var gotNamespace string
	nomadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/service/example":
			gotNamespace = r.URL.Query().Get("namespace")
			w.Write([]byte(`[{"Address":"1.2.3.4","Namespace":"` + gotNamespace + `","Port":23202,"ServiceName":"example"}]`))
		case "/v1/agent/self":
			w.Write([]byte(`{"Member":{"Name":"foobar"}}`))
		}
	}))
	defer nomadServer.Close()

	cfg := nomad.DefaultConfig()
	cfg.Address = nomadServer.URL
	client, err := nomad.NewClient(cfg)
	if err != nil {
		t.Fatalf("Failed to create Nomad client: %v", err)
	}

	qname := "example.development.service.nomad."

	t.Run("configured_namespace_overrides_query", func(t *testing.T) {
		n := &Nomad{
			Next:      test.ErrorHandler(),
			ttl:       uint32(defaultTTL),
			Zone:      "service.nomad",
			clients:   []*nomad.Client{client},
			namespace: "production",
		}

		w := dnstest.NewRecorder(&test.ResponseWriter{})
		req := new(dns.Msg)
		req.SetQuestion(qname, dns.TypeA)

		if _, err := n.ServeDNS(context.Background(), w, req); err != nil {
			t.Fatalf("ServeDNS returned error: %v", err)
		}
		if gotNamespace != "production" {
			t.Errorf("expected configured namespace %q to be sent, got %q", "production", gotNamespace)
		}
	})

	t.Run("omitted_namespace_preserves_query_namespace", func(t *testing.T) {
		n := &Nomad{
			Next:    test.ErrorHandler(),
			ttl:     uint32(defaultTTL),
			Zone:    "service.nomad",
			clients: []*nomad.Client{client},
		}

		w := dnstest.NewRecorder(&test.ResponseWriter{})
		req := new(dns.Msg)
		req.SetQuestion(qname, dns.TypeA)

		if _, err := n.ServeDNS(context.Background(), w, req); err != nil {
			t.Fatalf("ServeDNS returned error: %v", err)
		}
		if gotNamespace != "development" {
			t.Errorf("expected query namespace %q to be sent, got %q", "development", gotNamespace)
		}
	})
}

// TestNomadSkipsNonIPAddress checks that a registration whose address is not an IP,
// such as a hostname set as the service address in the job, does not hide the other
// instances of the service.
func TestNomadSkipsNonIPAddress(t *testing.T) {
	nomadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/service/mixed":
			w.Write([]byte(`[{"Address":"web.example.com","Namespace":"default","Port":80,"ServiceName":"mixed"},` +
				`{"Address":"1.2.3.4","Namespace":"default","Port":23202,"ServiceName":"mixed"}]`))
		case "/v1/agent/self":
			w.Write([]byte(`{"Member":{"Name":"foobar"}}`))
		}
	}))
	defer nomadServer.Close()

	cfg := nomad.DefaultConfig()
	cfg.Address = nomadServer.URL
	client, err := nomad.NewClient(cfg)
	if err != nil {
		t.Fatalf("Failed to create Nomad client: %v", err)
	}

	n := &Nomad{
		Next:    test.ErrorHandler(),
		ttl:     uint32(defaultTTL),
		Zone:    "service.nomad",
		clients: []*nomad.Client{client},
	}
	qname := "mixed.default.service.nomad."

	query := func(t *testing.T, qtype uint16) *dns.Msg {
		t.Helper()
		w := dnstest.NewRecorder(&test.ResponseWriter{})
		req := new(dns.Msg)
		req.SetQuestion(qname, qtype)
		_, err := n.ServeDNS(context.Background(), w, req)
		if w.Msg == nil {
			t.Fatalf("no response written (ServeDNS error: %v)", err)
		}
		if w.Msg.Rcode != dns.RcodeSuccess {
			t.Fatalf("expected rcode %s, got %s (ServeDNS error: %v)",
				dns.RcodeToString[dns.RcodeSuccess], dns.RcodeToString[w.Msg.Rcode], err)
		}
		if err != nil {
			t.Fatalf("ServeDNS returned error: %v", err)
		}
		return w.Msg
	}

	t.Run("A", func(t *testing.T) {
		m := query(t, dns.TypeA)
		if len(m.Answer) != 1 {
			t.Fatalf("expected 1 answer, got %d: %v", len(m.Answer), m.Answer)
		}
		a, ok := m.Answer[0].(*dns.A)
		if !ok || a.A.String() != "1.2.3.4" {
			t.Errorf("expected A 1.2.3.4, got %v", m.Answer[0])
		}
	})

	t.Run("SRV", func(t *testing.T) {
		m := query(t, dns.TypeSRV)
		if len(m.Answer) != 1 {
			t.Fatalf("expected 1 answer, got %d: %v", len(m.Answer), m.Answer)
		}
		srv, ok := m.Answer[0].(*dns.SRV)
		if !ok || srv.Port != 23202 {
			t.Errorf("expected SRV on port 23202, got %v", m.Answer[0])
		}
		if len(m.Extra) != 1 {
			t.Fatalf("expected 1 extra record, got %d: %v", len(m.Extra), m.Extra)
		}
		if a, ok := m.Extra[0].(*dns.A); !ok || a.A.String() != "1.2.3.4" {
			t.Errorf("expected extra A 1.2.3.4, got %v", m.Extra[0])
		}
	})
}

// TestNomadLookupErrorIsServerFailure checks that a failed Nomad API call is
// left to the server to answer with SERVFAIL. Writing an empty NOERROR reply
// first would tell the client the name has no records. The error must be
// returned for the cache plugin to store the failure.
func TestNomadLookupErrorIsServerFailure(t *testing.T) {
	nomadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nomad unavailable", http.StatusInternalServerError)
	}))
	defer nomadServer.Close()

	cfg := nomad.DefaultConfig()
	cfg.Address = nomadServer.URL
	client, err := nomad.NewClient(cfg)
	if err != nil {
		t.Fatalf("Failed to create Nomad client: %v", err)
	}

	n := &Nomad{
		Next:    test.ErrorHandler(),
		ttl:     uint32(defaultTTL),
		Zone:    "service.nomad",
		clients: []*nomad.Client{client},
	}

	w := dnstest.NewRecorder(&test.ResponseWriter{})
	req := new(dns.Msg)
	req.SetQuestion("example.default.service.nomad.", dns.TypeA)

	rcode, err := n.ServeDNS(context.Background(), w, req)
	if err == nil {
		t.Error("expected the lookup error to be returned, got nil")
	}
	if rcode != dns.RcodeServerFailure {
		t.Errorf("expected rcode %s, got %s", dns.RcodeToString[dns.RcodeServerFailure], dns.RcodeToString[rcode])
	}
	if w.Msg != nil {
		t.Errorf("expected no reply to be written, got one with rcode %s", dns.RcodeToString[w.Msg.Rcode])
	}
}

func runTests(ctx context.Context, t *testing.T, n *Nomad, cases []test.Case) {
	t.Helper()
	for i, tc := range cases {
		r := tc.Msg()
		w := dnstest.NewRecorder(&test.ResponseWriter{})

		_, err := n.ServeDNS(ctx, w, r)
		if err != tc.Error {
			t.Errorf("Test %d: %v (%v) (%v)", i, err, w, r)
			return
		}

		if w.Msg == nil {
			t.Errorf("Test %d: nil message", i)
		}
		if err := test.SortAndCheck(w.Msg, tc); err != nil {
			t.Errorf("Test %d: %v", i, err)
		}
	}
}
