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

	url := "http://" + readyAddr + "/ready"

	waitForHTTPBody(t, url, "erratic") // listed once while both are not ready
	sendQueries(t, udp, "b.example.org.", 3)
	waitForHTTPBody(t, url, "erratic") // the first block is still not ready

	sendQueries(t, udp, "a.example.org.", 3)
	waitForHTTPBody(t, url, "OK")
}

// TestReadyAfterFailedReload checks that a failed reload leaves no readiness
// checks of the discarded instance behind, and keeps those of the running one.
func TestReadyAfterFailedReload(t *testing.T) {
	readyAddr := fmt.Sprintf("127.0.0.1:%d", pickPort(t))
	block := func(zone, mode string) string {
		return zone + `:0 {
			erratic {
				drop 0
			}
			ready ` + readyAddr + ` {
				monitor ` + mode + `
			}
		}
		`
	}
	running := block("a.example.org", "continuously") + block("b.example.org", "until-ready")

	i, udp, _, err := CoreDNSServerAndPorts(running)
	if err != nil {
		t.Fatalf("Could not get CoreDNS serving instance: %s", err)
	}
	defer i.Stop()

	url := "http://" + readyAddr + "/ready"

	// The new block on a busy port makes the reload fail after startup callbacks ran.
	busy, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("Failed to listen: %v", err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	corefile := running + block("c.example.org", "until-ready") + fmt.Sprintf("d.example.org:%d {\n whoami\n }\n", port)
	if _, err := i.Restart(NewInput(corefile)); err == nil {
		t.Fatal("Expected the reload to fail")
	}

	sendQueries(t, udp, "b.example.org.", 3)
	waitForHTTPBody(t, url, "erratic") // the first block is checked again
	sendQueries(t, udp, "a.example.org.", 3)
	waitForHTTPBody(t, url, "OK")

	sendQueries(t, udp, "b.example.org.", 2) // until-ready, not checked again
	waitForHTTPBody(t, url, "OK")
	sendQueries(t, udp, "a.example.org.", 2) // continuously
	waitForHTTPBody(t, url, "erratic")
}

// TestReadyReportsOnlyItsOwnPort checks that an endpoint does not wait for the
// server blocks that report to another one.
func TestReadyReportsOnlyItsOwnPort(t *testing.T) {
	addrA := fmt.Sprintf("127.0.0.1:%d", pickPort(t))
	addrB := fmt.Sprintf("127.0.0.1:%d", pickPort(t))
	corefile := `a.example.org:0 {
		erratic {
			drop 0
		}
		ready ` + addrA + `
	}
	b.example.org:0 {
		erratic {
			drop 0
		}
		ready ` + addrB + `
	}`

	i, udp, _, err := CoreDNSServerAndPorts(corefile)
	if err != nil {
		t.Fatalf("Could not get CoreDNS serving instance: %s", err)
	}
	defer i.Stop()

	sendQueries(t, udp, "b.example.org.", 3)
	waitForHTTPBody(t, "http://"+addrB+"/ready", "OK")
	waitForHTTPBody(t, "http://"+addrA+"/ready", "erratic")
}

// TestReadySamePortDifferentHost checks that blocks which write the host of one port
// differently report together, as their listeners can run side by side.
func TestReadySamePortDifferentHost(t *testing.T) {
	port := pickPort(t)
	corefile := fmt.Sprintf(`a.example.org:0 {
		erratic {
			drop 0
		}
		ready :%d
	}
	b.example.org:0 {
		erratic {
			drop 0
		}
		ready 127.0.0.1:%d
	}`, port, port)

	i, udp, _, err := CoreDNSServerAndPorts(corefile)
	if err != nil {
		t.Fatalf("Could not get CoreDNS serving instance: %s", err)
	}
	defer i.Stop()

	url := fmt.Sprintf("http://127.0.0.1:%d/ready", port)
	sendQueries(t, udp, "b.example.org.", 3)
	waitForHTTPBody(t, url, "erratic") // the first block is not ready

	sendQueries(t, udp, "a.example.org.", 3)
	waitForHTTPBody(t, url, "OK")
}

// TestReadyMonitorModePerServerBlock checks that each server block keeps its own
// monitor mode on a shared endpoint.
func TestReadyMonitorModePerServerBlock(t *testing.T) {
	tests := []struct {
		modeA, modeB string
		want         string // once the first block stops being ready
	}{
		{"until-ready", "continuously", "OK"},
		{"continuously", "until-ready", "erratic"},
	}
	for _, tc := range tests {
		t.Run(tc.modeA+" then "+tc.modeB, func(t *testing.T) {
			readyAddr := fmt.Sprintf("127.0.0.1:%d", pickPort(t))
			block := func(zone, mode string) string {
				return zone + `:0 {
					erratic {
						drop 0
					}
					ready ` + readyAddr + ` {
						monitor ` + mode + `
					}
				}
				`
			}

			i, udp, _, err := CoreDNSServerAndPorts(block("a.example.org", tc.modeA) + block("b.example.org", tc.modeB))
			if err != nil {
				t.Fatalf("Could not get CoreDNS serving instance: %s", err)
			}
			defer i.Stop()

			url := "http://" + readyAddr + "/ready"
			sendQueries(t, udp, "a.example.org.", 3)
			sendQueries(t, udp, "b.example.org.", 3)
			waitForHTTPBody(t, url, "OK")

			sendQueries(t, udp, "a.example.org.", 2) // erratic is not ready after five queries
			waitForHTTPBody(t, url, tc.want)
		})
	}
}

func sendQueries(t *testing.T, addr, name string, n int) {
	t.Helper()

	m := new(dns.Msg)
	m.SetQuestion(name, dns.TypeA)
	for range n {
		if _, err := dns.Exchange(m, addr); err != nil {
			t.Fatalf("Failed to query %s: %v", name, err)
		}
	}
}
