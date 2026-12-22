package azure

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/test"

	"github.com/miekg/dns"
)

func TestAzureRecordTypes(t *testing.T) {
	testAzureModes(t, func(t *testing.T, private bool) {
		t.Helper()
		const zone = "healthy.example."
		records := azureRecords(private, "healthy.example", true, true)
		add := func(name, kind string, data any) {
			ttl := "TTL"
			if private {
				ttl, kind = "ttl", strings.ToLower(kind)
			}
			field := kind + "Record"
			if !strings.EqualFold(kind, "CNAME") {
				field += "s"
				data = []any{data}
			}
			records = append(records, map[string]any{"properties": map[string]any{
				"fqdn": name + zone, ttl: 60, field: data,
			}})
		}
		add("v6.", "AAAA", map[string]any{"ipv6Address": "2001:db8::1"})
		add("mapped.", "AAAA", map[string]any{"ipv6Address": "::ffff:192.0.2.1"})
		add("alias.", "CNAME", map[string]any{"cname": "www.healthy.example"})
		add("", "MX", map[string]any{"exchange": "www.healthy.example", "preference": 10})
		add("ptr.", "PTR", map[string]any{"ptrdname": "www.healthy.example"})
		add("_dns._udp.", "SRV", map[string]any{"priority": 1, "weight": 2, "port": 53, "target": "www.healthy.example"})
		add("text.", "TXT", map[string]any{"value": []string{"one", "two"}})
		want := []string{
			"healthy.example. 60 IN SOA ns.healthy.example. hostmaster.healthy.example. 1 3600 300 86400 60",
			"www.healthy.example. 60 IN A 192.0.2.10",
			"v6.healthy.example. 60 IN AAAA 2001:db8::1",
			"mapped.healthy.example. 60 IN AAAA ::ffff:192.0.2.1",
			"alias.healthy.example. 60 IN CNAME www.healthy.example.",
			"healthy.example. 60 IN MX 10 www.healthy.example.",
			"ptr.healthy.example. 60 IN PTR www.healthy.example.",
			"_dns._udp.healthy.example. 60 IN SRV 1 2 53 www.healthy.example.",
			`text.healthy.example. 60 IN TXT "one" "two"`,
		}
		if !private {
			add("", "NS", map[string]any{"nsdname": "ns.healthy.example"})
			want = append(want, "healthy.example. 60 IN NS ns.healthy.example.")
		}

		h, _ := newTestAzure(t, private, func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.Contains(r.URL.Path, "/healthy.example/") {
				return false
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"value": records}); err != nil {
				t.Error(err)
			}
			return true
		})
		if err := h.updateZones(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, line := range want {
			rr, err := dns.NewRR(line)
			if err != nil {
				t.Fatal(err)
			}
			q := new(dns.Msg).SetQuestion(rr.Header().Name, rr.Header().Rrtype)
			w := dnstest.NewRecorder(&test.ResponseWriter{})
			code, err := h.ServeDNS(t.Context(), w, q)
			if err != nil || code != dns.RcodeSuccess || w.Msg == nil || len(w.Msg.Answer) != 1 || w.Msg.Answer[0].String() != rr.String() {
				t.Errorf("want %s, got code %d, msg %v, error %v", line, code, w.Msg, err)
			}
		}
	})
}

func TestMalformedPagePreservesZone(t *testing.T) {
	testAzureModes(t, func(t *testing.T, private bool) {
		t.Helper()
		for _, tc := range []struct{ name, body string }{
			{"missing page values", `{}`},
			{"missing properties", `{"value":[{}]}`},
			{"missing TTL", `{"value":[{"properties":{"fqdn":"www.missing.example."}}]}`},
			{"invalid address", `{"value":[{"properties":{"fqdn":"www.missing.example.","TTL":60,"ARecords":[{"ipv4Address":"::1"}]}}]}`},
			{"overflow", `{"value":[{"properties":{"fqdn":"missing.example.","TTL":60,"MXRecords":[{"preference":65536,"exchange":"mail.example."}]}}]}`},
			{"missing TXT part", `{"value":[{"properties":{"fqdn":"missing.example.","TTL":60,"TXTRecords":[{"value":[null]}]}}]}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				body := tc.body
				if private {
					body = strings.NewReplacer("TTL", "ttl", "ARecords", "aRecords", "MXRecords", "mxRecords", "TXTRecords", "txtRecords").Replace(body)
				}
				var fail atomic.Bool
				h, _ := newTestAzure(t, private, func(w http.ResponseWriter, r *http.Request) bool {
					if !fail.Load() || !strings.Contains(r.URL.Path, "/missing.example/") {
						return false
					}
					if r.URL.Query().Get("page") == "2" {
						w.Header().Set("Content-Type", "application/json")
						w.Write([]byte(body))
					} else {
						writeAzureRecords(t, w, private, "missing.example", "https://"+r.Host+r.URL.Path+"?page=2", true, false)
					}
					return true
				})
				if err := h.updateZones(t.Context()); err != nil {
					t.Fatal(err)
				}
				old := h.zones["missing.example."][0].z
				fail.Store(true)
				if err := h.updateZones(t.Context()); err == nil {
					t.Fatal("accepted malformed second page")
				}
				if h.zones["missing.example."][0].z != old || !hasAzureAnswer(h, "missing.example") {
					t.Fatal("malformed page replaced the last good zone")
				}
			})
		}
	})
}
