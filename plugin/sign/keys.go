package sign

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/core/dnsserver"

	"github.com/miekg/dns"
)

// Pair holds DNSSEC key information, both the public and private components are stored here.
type Pair struct {
	Public  *dns.DNSKEY
	KeyTag  uint16
	Private crypto.Signer
}

// keyFile matches K<name>+<alg>+<id>.key, where <name> can hold a "+" too. Keys with any other name
// are only used when listed with "file".
var keyFile = regexp.MustCompile(`^K(.+)\+\d+\+\d+\.key$`)

// keyParse reads the public and private keys from disk and returns them per origin. Keys named
// with "file" sign every origin; keys found with "directory" only sign the origin in their name.
func keyParse(c *caddy.Controller, origins []string) ([][]Pair, error) {
	if !c.NextArg() {
		return nil, c.ArgErr()
	}
	keys := make([][]Pair, len(origins))
	config := dnsserver.GetConfig(c)

	switch c.Val() {
	case "file":
		ks := c.RemainingArgs()
		if len(ks) == 0 {
			return nil, c.ArgErr()
		}
		for _, k := range ks {
			base := k
			// Kmiek.nl.+013+26205.key, handle .private or without extension: Kmiek.nl.+013+26205
			if strings.HasSuffix(k, ".key") {
				base = k[:len(k)-4]
			}
			if strings.HasSuffix(k, ".private") {
				base = k[:len(k)-8]
			}
			if !filepath.IsAbs(base) && config.Root != "" {
				base = filepath.Join(config.Root, base)
			}

			pair, err := readKeyPair(base+".key", base+".private")
			if err != nil {
				return nil, err
			}
			for i := range keys {
				keys[i] = append(keys[i], pair)
			}
		}
	case "directory":
		ds := c.RemainingArgs()
		if len(ds) == 0 {
			return nil, c.ArgErr()
		}
		for _, d := range ds {
			dir := d
			if !filepath.IsAbs(dir) && config.Root != "" {
				dir = filepath.Join(config.Root, dir)
			}

			ks, err := filepath.Glob(filepath.Join(dir, "K*.key"))
			if err != nil {
				return nil, err
			}
			for _, k := range ks {
				m := keyFile.FindStringSubmatch(filepath.Base(k))
				if m == nil {
					continue
				}
				// Skip keys of zones we don't sign.
				name := m[1]
				var owners []int
				for i, origin := range origins {
					if strings.EqualFold(dns.Fqdn(name), origin) {
						owners = append(owners, i)
					}
				}
				if len(owners) == 0 {
					continue
				}
				base := strings.TrimSuffix(k, ".key")
				pair, err := readKeyPair(base+".key", base+".private")
				if err != nil {
					return nil, err
				}
				for _, i := range owners {
					keys[i] = append(keys[i], pair)
				}
			}
		}
	}

	return keys, nil
}

func readKeyPair(public, private string) (Pair, error) {
	rk, err := os.Open(filepath.Clean(public))
	if err != nil {
		return Pair{}, err
	}
	defer rk.Close()
	b, err := io.ReadAll(rk)
	if err != nil {
		return Pair{}, err
	}
	dnskey, err := dns.NewRR(string(b))
	if err != nil {
		return Pair{}, err
	}
	if _, ok := dnskey.(*dns.DNSKEY); !ok {
		return Pair{}, fmt.Errorf("RR in %q is not a DNSKEY: %d", public, dnskey.Header().Rrtype)
	}
	ksk := dnskey.(*dns.DNSKEY).Flags&(1<<8) == (1<<8) && dnskey.(*dns.DNSKEY).Flags&1 == 1
	if !ksk {
		return Pair{}, fmt.Errorf("DNSKEY in %q is not a CSK/KSK", public)
	}

	rp, err := os.Open(filepath.Clean(private))
	if err != nil {
		return Pair{}, err
	}
	defer rp.Close()
	privkey, err := dnskey.(*dns.DNSKEY).ReadPrivateKey(rp, private)
	if err != nil {
		return Pair{}, err
	}
	switch signer := privkey.(type) {
	case *ecdsa.PrivateKey:
		return Pair{Public: dnskey.(*dns.DNSKEY), KeyTag: dnskey.(*dns.DNSKEY).KeyTag(), Private: signer}, nil
	case ed25519.PrivateKey:
		return Pair{Public: dnskey.(*dns.DNSKEY), KeyTag: dnskey.(*dns.DNSKEY).KeyTag(), Private: signer}, nil
	case *rsa.PrivateKey:
		return Pair{Public: dnskey.(*dns.DNSKEY), KeyTag: dnskey.(*dns.DNSKEY).KeyTag(), Private: signer}, nil
	default:
		return Pair{}, fmt.Errorf("unsupported algorithm %s", signer)
	}
}

// keyTag returns the key tags of the keys in ps as a formatted string.
func keyTag(ps []Pair) string {
	if len(ps) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, p := range ps {
		sb.WriteString(strconv.Itoa(int(p.KeyTag)) + ",")
	}
	s := sb.String()
	return s[:len(s)-1]
}
