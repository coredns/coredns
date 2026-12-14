package azure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coredns/caddy"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
)

type azureTransport func(r *http.Request) (*http.Response, error)

func (f azureTransport) Do(r *http.Request) (*http.Response, error) { return f(r) }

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
			groups, _, refresh, err := parse(c)
			if err != nil {
				t.Fatal(err)
			}
			h := newAzure(refresh)
			opts := arm.ClientOptions{}
			opts.Retry.MaxRetries = -1
			opts.Transport = azureTransport(func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				path := strings.ToLower(r.URL.Host + r.URL.Path)
				switch {
				case strings.HasPrefix(path, "management.azure.com/subscriptions/sub-a/resourcegroups/rg-a/providers/microsoft.network/dnszones/alpha.example/"):
					writeAzureRecords(t, w, false, "alpha.example", "", true, true)
				case strings.HasPrefix(path, "management.azure.com/subscriptions/sub-a/resourcegroups/rg-a/providers/microsoft.network/dnszones/other.example/"):
					writeAzureRecords(t, w, false, "other.example", "", true, true)
				case strings.HasPrefix(path, "management.chinacloudapi.cn/subscriptions/sub-b/resourcegroups/rg-b/providers/microsoft.network/privatednszones/beta.example/"):
					writeAzureRecords(t, w, true, "beta.example", "", true, true)
				default:
					t.Errorf("unexpected Azure request %s", r.URL.Path)
					writeAzureError(t, w, http.StatusNotFound)
				}
				return w.Result(), nil
			})
			for _, group := range groups {
				if err := h.addGroup(group, testCredential{}, opts); err != nil {
					t.Fatal(err)
				}
			}
			if h.zones["alpha.example."][0].clients != h.zones["other.example."][0].clients {
				t.Fatal("expected zones in the same directive to share clients")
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
	if first.cloud.Services[cloud.ResourceManager].Endpoint == second.cloud.Services[cloud.ResourceManager].Endpoint {
		t.Fatal("expected separate Azure environments")
	}
	if first.tenant == "" || first.client == "" || first.secret == "" || second.tenant != "" || second.client != "" || second.secret != "" {
		t.Error("expected credentials only on the first directive")
	}
}
