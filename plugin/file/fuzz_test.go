package file

import (
	"strings"
	"testing"

	"github.com/coredns/coredns/plugin/pkg/fuzz"
	"github.com/coredns/coredns/plugin/test"

	"github.com/miekg/dns"
)

// FuzzFile feeds arbitrary DNS messages to the file plugin, loaded with a small
// zone, so that `go test -fuzz=FuzzFile ./plugin/file` works without go-fuzz.
func FuzzFile(f *testing.F) {
	name := "miek.nl."
	zone, err := Parse(strings.NewReader(fuzzMiekNL), name, "stdin", 0)
	if err != nil {
		f.Fatalf("parsing the test zone: %v", err)
	}
	filePlugin := File{Next: test.ErrorHandler(), Zones: Zones{Z: map[string]*Zone{name: zone}, Names: []string{name}}}

	for _, q := range [][2]string{
		{"miek.nl.", "A"}, {"a.miek.nl.", "AAAA"}, {"www.miek.nl.", "CNAME"},
		{"mx.miek.nl.", "MX"}, {"srv.miek.nl.", "SRV"}, {"miek.nl.", "ANY"},
	} {
		if seed, ok := packQuery(q[0], q[1]); ok {
			f.Add(seed)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		fuzz.Do(filePlugin, data)
	})
}

func packQuery(name, qtype string) ([]byte, bool) {
	qtypeValue, ok := dns.StringToType[qtype]
	if !ok {
		return nil, false
	}
	m := new(dns.Msg)
	m.SetQuestion(name, qtypeValue)
	m.SetEdns0(4096, true)
	b, err := m.Pack()
	if err != nil {
		return nil, false
	}
	return b, true
}

const fuzzMiekNL = `
$TTL    30M
$ORIGIN miek.nl.
@       IN      SOA     linode.atoom.net. miek.miek.nl. (
                             1282630057 ; Serial
                             4H         ; Refresh
                             1H         ; Retry
                             7D         ; Expire
                             4H )       ; Negative Cache TTL
                IN      NS      linode.atoom.net.
                IN      NS      ns-ext.nlnetlabs.nl.
                IN      NS      omval.tednet.nl.
                IN      NS      ext.ns.whyscream.net.

                IN      MX      1  aspmx.l.google.com.
                IN      MX      5  alt1.aspmx.l.google.com.
                IN      MX      5  alt2.aspmx.l.google.com.
                IN      MX      10 aspmx2.googlemail.com.
                IN      MX      10 aspmx3.googlemail.com.

		IN      A       139.162.196.78
		IN      AAAA    2a01:7e00::f03c:91ff:fef1:6735

a               IN      A       139.162.196.78
                IN      AAAA    2a01:7e00::f03c:91ff:fef1:6735
www             IN      CNAME   a
archive         IN      CNAME   a

srv		IN	SRV     10 10 8080 a.miek.nl.
mx		IN	MX      10 a.miek.nl.`
