package azure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/core/dnsserver"

	"github.com/Azure/go-autorest/autorest/azure/auth"
)

func TestZoneSubscriptions(t *testing.T) {
	const public = `azure rg-a:alpha.example rg-a:other.example {
    subscription sub-a
    tenant tenant-a
    client client-a
    secret test-a
}
`
	const private = `azure rg-b:beta.example {
    subscription sub-b
    tenant tenant-b
    client client-b
    secret test-b
    environment AzureChinaCloud
    access private
}
`
	for _, tc := range []struct{ name, input string }{
		{"public first", public + private},
		{"private first", private + public},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := caddy.NewTestController("dns", tc.input)
			if err := setup(c); err != nil {
				t.Fatal(err)
			}
			h := dnsserver.GetConfig(c).Plugin[0](nil).(*Azure)
			if h.zones["alpha.example."][0].clients != h.zones["other.example."][0].clients {
				t.Fatal("expected zones in the same directive to share clients")
			}
			if h.zones["alpha.example."][0].clients.public.BaseURI == h.zones["beta.example."][0].clients.private.BaseURI {
				t.Fatal("expected different Azure endpoints for the two clouds")
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := strings.ToLower(r.URL.Path)
				switch {
				case strings.HasPrefix(path, "/subscriptions/sub-a/resourcegroups/rg-a/providers/microsoft.network/dnszones/alpha.example/"):
					writeAzureRecords(t, w, false, "alpha.example", "", true, true)
				case strings.HasPrefix(path, "/subscriptions/sub-a/resourcegroups/rg-a/providers/microsoft.network/dnszones/other.example/"):
					writeAzureRecords(t, w, false, "other.example", "", true, true)
				case strings.HasPrefix(path, "/subscriptions/sub-b/resourcegroups/rg-b/providers/microsoft.network/privatednszones/beta.example/"):
					writeAzureRecords(t, w, true, "beta.example", "", true, true)
				default:
					t.Errorf("unexpected Azure request %s", r.URL.Path)
					writeAzureError(t, w, http.StatusNotFound)
				}
			}))
			defer server.Close()
			// Keep the clients and subscription IDs created by setup, but send
			// the SDK requests to the local fixture without authenticating.
			for _, zs := range h.zones {
				for _, z := range zs {
					clients := z.clients
					clients.public.BaseURI, clients.private.BaseURI = server.URL, server.URL
					clients.public.Authorizer, clients.private.Authorizer = nil, nil
					clients.public.Sender, clients.private.Sender = server.Client(), server.Client()
				}
			}
			if err := h.updateZones(t.Context()); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"alpha.example", "other.example", "beta.example"} {
				if !hasAzureAnswer(h, name) {
					t.Errorf("missing answer for %s", name)
				}
			}
		})
	}
}

func TestAzureDirectiveCredentials(t *testing.T) {
	c := caddy.NewTestController("dns", `azure rg:first.example {
    subscription first
    tenant first-tenant
    client first-client
    secret test-secret
    environment AzureChinaCloud
}
azure rg:second.example {
    subscription second
}`)
	groups, _, _, err := parse(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 {
		t.Fatalf("got %d groups, want 2", len(groups))
	}
	first, second := groups[0].env, groups[1].env
	if first.Environment.Name == second.Environment.Name || first.Values[auth.Resource] == second.Values[auth.Resource] {
		t.Fatal("expected separate Azure environments")
	}
	for _, field := range []string{auth.TenantID, auth.ClientID, auth.ClientSecret} {
		if first.Values[field] == "" || second.Values[field] != "" {
			t.Errorf("%s must only be set on the first directive", field)
		}
	}
}
