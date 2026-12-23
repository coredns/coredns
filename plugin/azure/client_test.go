package azure

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coredns/caddy"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
)

func TestClientSecretCredential(t *testing.T) {
	groups, _, _, err := parse(caddy.NewTestController("dns", `azure rg:example.org {
        tenant tenant-id
        client client-id
        secret test-only
        subscription sub
    }`))
	if err != nil {
		t.Fatal(err)
	}
	cfg := groups[0].env
	cred, err := cfg.credential()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cred.(*azidentity.ClientSecretCredential); !ok {
		t.Fatalf("got %T", cred)
	}
	cfg.client = ""
	if _, err := cfg.credential(); err == nil {
		t.Fatal("secret without client must not fall back to managed identity")
	}
}

func TestManagedIdentity(t *testing.T) {
	for _, tc := range []struct{ name, client string }{
		{"system assigned", ""},
		{"user assigned", "11111111-1111-1111-1111-111111111111"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Use a local App Service identity endpoint so the actual SDK
			// request distinguishes an omitted ID from an empty client ID.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if q.Has("client_id") != (tc.client != "") || q.Get("client_id") != tc.client {
					t.Errorf("unexpected client_id %q", q["client_id"])
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"access_token":"fixture","token_type":"Bearer","expires_on":"%d","resource":"https://management.azure.com"}`, time.Now().Add(time.Hour).Unix())
			}))
			defer server.Close()
			t.Setenv("IDENTITY_ENDPOINT", server.URL)
			t.Setenv("IDENTITY_HEADER", "fixture-header")
			t.Setenv("IDENTITY_SERVER_THUMBPRINT", "")
			t.Setenv("MSI_ENDPOINT", "")
			cfg := clientConfig{client: tc.client, cloud: cloud.AzurePublic}
			cred, err := cfg.credential()
			if err != nil {
				t.Fatal(err)
			}
			token, err := cred.GetToken(t.Context(), policy.TokenRequestOptions{Scopes: []string{"https://management.azure.com/.default"}})
			if err != nil {
				t.Fatal(err)
			}
			if token.Token != "fixture" {
				t.Fatal("unexpected token")
			}
		})
	}
}

func TestAzureCloud(t *testing.T) {
	for _, tc := range []struct{ name, host string }{
		{"azurecloud", "https://management.azure.com"},
		{"AzurePublicCloud", "https://management.azure.com"},
		{"AzureChinaCloud", "https://management.chinacloudapi.cn"},
		{"AzureUSGovernment", "https://management.usgovcloudapi.net"},
		{"AzureUSGovernmentCloud", "https://management.usgovcloudapi.net"},
		{"AzureGermanCloud", "https://management.microsoftazure.de"},
	} {
		cfg, err := azureCloud(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Services[cloud.ResourceManager].Endpoint; got != tc.host {
			t.Errorf("%s endpoint %q, want %q", tc.name, got, tc.host)
		}
	}
	if _, err := azureCloud("invalid"); err == nil {
		t.Fatal("expected unknown environment to fail")
	}
	path := filepath.Join(t.TempDir(), "stack.json")
	data := []byte(`{"activeDirectoryEndpoint":"https://login.example/","resourceManagerEndpoint":"https://arm.example/","tokenAudience":"https://audience.example/"}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AZURE_ENVIRONMENT_FILEPATH", path)
	cfg, err := azureCloud("AzureStackCloud")
	if err != nil {
		t.Fatal(err)
	}
	rm := cfg.Services[cloud.ResourceManager]
	if cfg.ActiveDirectoryAuthorityHost != "https://login.example/" || rm.Endpoint != "https://arm.example" || rm.Audience != "https://audience.example/" {
		t.Fatal("Azure Stack endpoints were not loaded")
	}
}
