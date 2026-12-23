package test

import (
	"fmt"
	"net"
	"testing"

	"github.com/miekg/dns"
)

// TestReadySamePluginInTwoServerBlocks checks that /ready waits for every server
// block, also when the blocks use the same plugin.
func TestReadySamePluginInTwoServerBlocks(t *testing.T) {
	readyAddr := fmt.Sprintf("127.0.0.1:%d", pickPort(t))
	// erratic is ready once it has seen three queries.
	corefile := `a.example.org:0 {
		erratic {
			drop 0
		}
		ready ` + readyAddr + `
	}
	b.example.org:0 {
		erratic {
			drop 0
		}
		ready ` + readyAddr + `
	}`

	i, udp, _, err := CoreDNSServerAndPorts(corefile)
	if err != nil {
		t.Fatalf("Could not get CoreDNS serving instance: %s", err)
	}
	defer i.Stop()

	makeReady := func(name string) {
		m := new(dns.Msg)
		m.SetQuestion(name, dns.TypeA)
		for range 3 {
			if _, err := dns.Exchange(m, udp); err != nil {
				t.Fatalf("Failed to query %s: %v", name, err)
			}
		}
	}
	url := "http://" + readyAddr + "/ready"

	waitForHTTPBody(t, url, "erratic") // listed once while both are not ready
	makeReady("b.example.org.")
	waitForHTTPBody(t, url, "erratic") // the first block is still not ready

	makeReady("a.example.org.")
	waitForHTTPBody(t, url, "OK")
}

// TestReadyAfterFailedReload checks that a failed reload leaves no readiness
// checks of the discarded instance behind.
func TestReadyAfterFailedReload(t *testing.T) {
	readyAddr := fmt.Sprintf("127.0.0.1:%d", pickPort(t))
	block := func(zone string) string {
		return zone + `:0 {
			erratic {
				drop 0
			}
			ready ` + readyAddr + `
		}
		`
	}

	i, udp, _, err := CoreDNSServerAndPorts(block("a.example.org"))
	if err != nil {
		t.Fatalf("Could not get CoreDNS serving instance: %s", err)
	}
	defer i.Stop()

	m := new(dns.Msg)
	m.SetQuestion("a.example.org.", dns.TypeA)
	for range 3 {
		if _, err := dns.Exchange(m, udp); err != nil {
			t.Fatalf("Failed to query: %v", err)
		}
	}
	url := "http://" + readyAddr + "/ready"
	waitForHTTPBody(t, url, "OK")

	// The new block on a busy port makes the reload fail after startup callbacks ran.
	busy, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("Failed to listen: %v", err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	corefile := block("a.example.org") + block("b.example.org") + fmt.Sprintf("c.example.org:%d {\n whoami\n }\n", port)
	if _, err := i.Restart(NewInput(corefile)); err == nil {
		t.Fatal("Expected the reload to fail")
	}

	waitForHTTPBody(t, url, "OK")
}
