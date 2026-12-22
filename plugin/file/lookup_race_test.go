package file

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

const dbSwapA = `
$TTL 30M
$ORIGIN example.org.
@  IN SOA ns.example.org. admin.example.org. ( 1 1H 15M 7D 4H )
   IN NS  ns.example.org.
ns IN A   192.0.2.1
mail IN A 192.0.2.2
@  IN MX  10 mail.example.org.
www IN CNAME www.example.net.
`

const dbSwapB = `
$TTL 30M
$ORIGIN example.org.
@  IN SOA ns.example.org. admin.example.org. ( 2 1H 15M 7D 4H )
   IN NS  ns2.example.org.
ns2 IN A  192.0.2.3
mail IN A 192.0.2.4
@  IN MX  10 mail.example.org.
www IN CNAME www.example.net.
`

// TestLookupDuringZoneSwap runs lookups while the zone data is replaced. It is meant to be run with -race.
func TestLookupDuringZoneSwap(t *testing.T) {
	za, err := Parse(strings.NewReader(dbSwapA), "example.org.", "stdin", 0)
	if err != nil {
		t.Fatal(err)
	}
	zb, err := Parse(strings.NewReader(dbSwapB), "example.org.", "stdin", 0)
	if err != nil {
		t.Fatal(err)
	}

	z := za.Copy()
	ctx := context.TODO()
	stop := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			src := za
			if i%2 == 1 {
				src = zb
			}
			z.setData(src.Apex, src.Tree)
		}
	}()

	queries := []struct {
		name  string
		qtype uint16
	}{
		{"www.example.org.", dns.TypeA},
		{"example.org.", dns.TypeMX},
		{"nonexistent.example.org.", dns.TypeA},
	}

	var qwg sync.WaitGroup
	for range 4 {
		qwg.Add(1)
		go func() {
			defer qwg.Done()
			for range 2000 {
				for _, q := range queries {
					m := new(dns.Msg)
					m.SetQuestion(q.name, q.qtype)
					z.Lookup(ctx, request.Request{Req: m, W: &test.ResponseWriter{}}, q.name)
				}
			}
		}()
	}
	qwg.Wait()
	close(stop)
	wg.Wait()
}
