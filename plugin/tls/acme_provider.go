package tls

import "github.com/caddyserver/certmagic"

var acmeDNSProviders = make(map[string]func() (certmagic.DNSProvider, error))

// RegisterACMEDNSProvider makes a libdns adapter available to the dns_provider option.
// Call it from init. The factory reads credentials when a Corefile selects the provider;
// it must not change DNS records or contact the provider during configuration.
func RegisterACMEDNSProvider(name string, factory func() (certmagic.DNSProvider, error)) {
	if name == "" || factory == nil {
		panic("tls: invalid ACME DNS provider registration")
	}
	if _, exists := acmeDNSProviders[name]; exists {
		panic("tls: duplicate ACME DNS provider " + name)
	}
	acmeDNSProviders[name] = factory
}
