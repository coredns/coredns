//go:build acme_digitalocean

package tls

import (
	"errors"
	"os"

	"github.com/caddyserver/certmagic"
	"github.com/libdns/digitalocean"
)

func init() {
	RegisterACMEDNSProvider("digitalocean", func() (certmagic.DNSProvider, error) {
		token := os.Getenv("DO_AUTH_TOKEN")
		if token == "" {
			return nil, errors.New("DO_AUTH_TOKEN is not set")
		}
		return &digitalocean.Provider{APIToken: token}, nil
	})
}
