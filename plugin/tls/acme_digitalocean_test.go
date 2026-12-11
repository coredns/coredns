//go:build acme_digitalocean

package tls

import (
	"strings"
	"testing"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/core/dnsserver"
)

func TestACMEDigitalOcean(t *testing.T) {
	const external = "tls {\n acme dns.example\n dns_provider digitalocean\n}"
	t.Setenv("DO_AUTH_TOKEN", "")
	if err := setup(caddy.NewTestController("dns", external)); err == nil || !strings.Contains(err.Error(), "DO_AUTH_TOKEN") {
		t.Fatalf("expected a missing credential error, got %v", err)
	}

	t.Setenv("DO_AUTH_TOKEN", "test-token")
	c := caddy.NewTestController("dns", external)
	if err := setup(c); err != nil {
		t.Fatal(err)
	}
	if n := len(dnsserver.GetConfig(c).Plugin); n != 0 {
		t.Fatalf("external DNS provider installed %d local challenge handlers", n)
	}
	runtime := c.Get(acmeRuntimeStorageKey{}).(*acmeRuntime)
	self := caddy.NewTestController("dns", "tls {\n acme dns.example\n}")
	self.Set(acmeRuntimeStorageKey{}, runtime)
	if err := setup(self); err == nil || !strings.Contains(err.Error(), "conflicting options") {
		t.Fatalf("expected conflicting solvers for the same name to be rejected, got %v", err)
	}
}
