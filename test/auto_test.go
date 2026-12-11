package test

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestAuto(t *testing.T) {
	t.Parallel()
	tmpdir := t.TempDir()

	corefile := `org:0 {
		auto {
			directory ` + tmpdir + ` db\.(.*) {1}
			reload 0.01s
		}
	}`

	i, udp, _, err := CoreDNSServerAndPorts(corefile)
	if err != nil {
		t.Fatalf("Could not get CoreDNS serving instance: %s", err)
	}
	defer i.Stop()

	m := new(dns.Msg)
	m.SetQuestion("www.example.org.", dns.TypeA)
	resp, err := dns.Exchange(m, udp)
	if err != nil {
		t.Fatal("Expected to receive reply, but didn't")
	}
	if resp.Rcode != dns.RcodeRefused {
		t.Fatalf("Expected reply to be REFUSED, got %d", resp.Rcode)
	}

	// Write db.example.org to get example.org.
	if err = os.WriteFile(filepath.Join(tmpdir, "db.example.org"), []byte(zoneContent), 0644); err != nil {
		t.Fatal(err)
	}

	for start := time.Now(); time.Since(start) < 5*time.Second; {
		resp, err = dns.Exchange(m, udp)
		if err != nil {
			t.Fatal("Expected to receive reply, but didn't")
		}
		if len(resp.Answer) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(resp.Answer) != 1 {
		t.Fatalf("Expected 1 RR in the answer section, got %d", len(resp.Answer))
	}

	// Remove db.example.org again.
	os.Remove(filepath.Join(tmpdir, "db.example.org"))

	for start := time.Now(); time.Since(start) < 5*time.Second; {
		resp, err = dns.Exchange(m, udp)
		if err != nil {
			t.Fatal("Expected to receive reply, but didn't")
		}
		if resp.Rcode == dns.RcodeRefused {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if resp.Rcode != dns.RcodeRefused {
		t.Fatalf("Expected reply to be REFUSED, got %d", resp.Rcode)
	}
}

func TestAutoNonExistentZone(t *testing.T) {
	t.Parallel()
	tmpdir := t.TempDir()

	corefile := `.:0 {
		auto {
			directory ` + tmpdir + ` (.*) {1}
			reload 0.01s
		}
		errors stdout
	}`

	i, err := CoreDNSServer(corefile)
	if err != nil {
		t.Fatalf("Could not get CoreDNS serving instance: %s", err)
	}

	udp, _ := CoreDNSServerPorts(i, 0)
	if udp == "" {
		t.Fatal("Could not get UDP listening port")
	}
	defer i.Stop()

	m := new(dns.Msg)
	m.SetQuestion("example.org.", dns.TypeA)
	resp, err := dns.Exchange(m, udp)
	if err != nil {
		t.Fatal("Expected to receive reply, but didn't")
	}
	if resp.Rcode != dns.RcodeRefused {
		t.Fatalf("Expected reply to be REFUSED, got %d", resp.Rcode)
	}
}

func TestAutoAXFR(t *testing.T) {
	t.Parallel()

	tmpdir := t.TempDir()

	corefile := `org:0 {
		auto {
			directory ` + tmpdir + ` db\.(.*) {1}
			reload 0.01s
		}
		transfer {
			to *
		}
	}`

	i, err := CoreDNSServer(corefile)
	if err != nil {
		t.Fatalf("Could not get CoreDNS serving instance: %s", err)
	}

	_, tcp := CoreDNSServerPorts(i, 0)
	if tcp == "" {
		t.Fatal("Could not get TCP listening port")
	}
	defer i.Stop()

	// Write db.example.org to get example.org.
	if err = os.WriteFile(filepath.Join(tmpdir, "db.example.org"), []byte(zoneContent), 0644); err != nil {
		t.Fatal(err)
	}

	time.Sleep(50 * time.Millisecond) // wait for it to be picked up

	tr := new(dns.Transfer)
	m := new(dns.Msg)
	m.SetAxfr("example.org.")
	c, err := tr.In(m, tcp)
	if err != nil {
		t.Fatal("Expected to receive reply, but didn't")
	}
	l := 0
	for e := range c {
		l += len(e.RR)
	}

	if l != 5 {
		t.Fatalf("Expected response with %d RRs, got %d", 5, l)
	}
}

func TestAutoNotifyOnlyNewZones(t *testing.T) {
	t.Parallel()

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	notifies := map[string]int{}
	secondary := &dns.Server{PacketConn: pc, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		if r.Opcode == dns.OpcodeNotify && len(r.Question) == 1 {
			mu.Lock()
			notifies[r.Question[0].Name]++
			mu.Unlock()
		}
		w.WriteMsg(new(dns.Msg).SetReply(r))
	})}
	go secondary.ActivateAndServe()
	defer secondary.Shutdown()

	count := func(zone string) int {
		mu.Lock()
		defer mu.Unlock()
		return notifies[zone]
	}
	waitFor := func(zone string) {
		for start := time.Now(); time.Since(start) < 5*time.Second; {
			if count(zone) > 0 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("Expected a NOTIFY for %s, got none", zone)
	}

	tmpdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpdir, "db.example.org"), []byte(zoneContent), 0644); err != nil {
		t.Fatal(err)
	}

	corefile := `org:0 {
		auto {
			directory ` + tmpdir + ` db\.(.*) {1}
			reload 0.01s
		}
		transfer {
			to ` + pc.LocalAddr().String() + `
		}
	}`

	i, err := CoreDNSServer(corefile)
	if err != nil {
		t.Fatalf("Could not get CoreDNS serving instance: %s", err)
	}
	// Stop does not run the shutdown callbacks, which stop the directory scanner.
	t.Cleanup(func() { i.Stop(); i.ShutdownCallbacks() })

	waitFor("example.org.")

	// Add another zone, only that zone should be notified.
	if err := os.WriteFile(filepath.Join(tmpdir, "db.example2.org"), []byte(zoneContent), 0644); err != nil {
		t.Fatal(err)
	}
	waitFor("example2.org.")

	// Give the directory scanner plenty of reload intervals; unchanged zones must not be notified again.
	time.Sleep(300 * time.Millisecond)

	for _, zone := range []string{"example.org.", "example2.org."} {
		if n := count(zone); n != 1 {
			t.Errorf("Expected 1 NOTIFY for %s, got %d", zone, n)
		}
	}
}

// A secondary that is notified at startup must be able to query the new instance right away.
func TestAutoStartupNotifyAfterListening(t *testing.T) {
	// Not parallel: the port picked below must not be handed to another test's server in the meantime.

	// Pick a port for the primary up front, the secondary has to query it while CoreDNS starts.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	primary := l.Addr().String()
	_, port, _ := net.SplitHostPort(primary)
	l.Close()

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serials := make(chan string, 10)
	secondary := &dns.Server{PacketConn: pc, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		if r.Opcode == dns.OpcodeNotify && len(r.Question) == 1 {
			// Like a real secondary, ask the primary for the SOA before answering the NOTIFY.
			m := new(dns.Msg)
			m.SetQuestion(r.Question[0].Name, dns.TypeSOA)
			c := &dns.Client{Net: "tcp", Timeout: time.Second}
			resp, _, err := c.Exchange(m, primary)
			switch {
			case err != nil:
				serials <- err.Error()
			case len(resp.Answer) != 1:
				serials <- fmt.Sprintf("%d SOA records", len(resp.Answer))
			default:
				serials <- fmt.Sprint(resp.Answer[0].(*dns.SOA).Serial)
			}
		}
		w.WriteMsg(new(dns.Msg).SetReply(r))
	})}
	go secondary.ActivateAndServe()
	defer secondary.Shutdown()

	tmpdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpdir, "db.example.org"), []byte(zoneContent), 0644); err != nil {
		t.Fatal(err)
	}

	corefile := `org:` + port + ` {
		bind 127.0.0.1
		auto {
			directory ` + tmpdir + ` db\.(.*) {1}
			reload 0
		}
		transfer {
			to ` + pc.LocalAddr().String() + `
		}
	}`

	i, err := CoreDNSServer(corefile)
	if err != nil {
		t.Fatalf("Could not get CoreDNS serving instance: %s", err)
	}
	t.Cleanup(func() { i.Stop(); i.ShutdownCallbacks() })

	select {
	case got := <-serials:
		if got != "2016082534" {
			t.Errorf("Expected the secondary to see serial 2016082534 after the startup NOTIFY, got %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Expected a NOTIFY at startup, got none")
	}
}

const zoneContent = `; testzone
@   IN SOA sns.dns.icann.org. noc.dns.icann.org. 2016082534 7200 3600 1209600 3600
    IN NS  a.iana-servers.net.
    IN NS  b.iana-servers.net.

www IN A   127.0.0.1
`
