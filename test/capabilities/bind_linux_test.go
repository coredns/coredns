package capabilities

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
)

type bindCase struct {
	name       string
	port       int
	threshold  int
	permit     bool
	denied     bool
	ipv6       bool
	root       bool
	noNewPrivs bool
	extra      string
	check      func(*testing.T, string)
}

var sharedCases = []bindCase{
	{name: "high-port-cap-drop-all", port: 1053, threshold: 1024},
	{name: "low-port-permitted", port: 53, threshold: 1024, permit: true},
	{name: "low-port-relaxed-cap-drop-all", port: 53},
	{name: "low-port-denied-control", port: 53, threshold: 1024, denied: true},
}

func command(t *testing.T, name string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s%s", name, args, err, out, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

func writeCorefile(t *testing.T, path string, port int, extra string) {
	t.Helper()
	body := fmt.Sprintf(`.:%d {
	%s
	template IN A {
		answer "{{ .Name }} 60 IN A 192.0.2.1"
	}
}`, port, extra)
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func checkDNS(t *testing.T, udp, tcp string) {
	t.Helper()
	q := new(dns.Msg)
	q.SetQuestion("probe.example.", dns.TypeA)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	for _, endpoint := range []struct{ network, address string }{{"udp", udp}, {"tcp", tcp}} {
		client := &dns.Client{Net: endpoint.network, Timeout: 300 * time.Millisecond}
		for {
			reply, _, err := client.ExchangeContext(ctx, q, endpoint.address)
			if err == nil {
				if !reply.Response || reply.Rcode != dns.RcodeSuccess || len(reply.Answer) != 1 {
					t.Fatalf("unexpected %s reply: %v", endpoint.network, reply)
				}
				a, ok := reply.Answer[0].(*dns.A)
				if !ok || a.A.String() != "192.0.2.1" {
					t.Fatalf("unexpected %s answer: %v", endpoint.network, reply.Answer)
				}
				break
			}
			if ctx.Err() != nil {
				t.Fatalf("%s %s did not become ready: %v", endpoint.network, endpoint.address, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// TestBinary runs inside the capability job's private mount and network namespaces.
func TestBinary(t *testing.T) {
	binary := os.Getenv("COREDNS_CAPABILITY_BINARY")
	if binary == "" {
		t.Skip("requires the Linux capability job")
	}
	self, err := os.Stat("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	initNet, err := os.Stat("/proc/1/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(self, initNet) {
		t.Fatal("refusing to change the privileged port threshold outside a private network namespace")
	}

	for _, flag := range []string{"-version", "-plugins", "-help"} {
		t.Run(flag[1:]+"-cap-drop-all", func(t *testing.T) {
			command(t, "setpriv", "--reuid=65532", "--regid=65532", "--clear-groups",
				"--bounding-set=-all", "--inh-caps=-all", "--ambient-caps=-all", binary, flag)
		})
	}
	binaryCases := []bindCase{
		{name: "ipv6-low-port-permitted", port: 53, threshold: 1024, permit: true, ipv6: true},
		{name: "ipv6-high-port-cap-drop-all", port: 1053, threshold: 1024, ipv6: true},
		{name: "custom-privileged-range", port: 1053, threshold: 2048, permit: true},
		{name: "no-new-privs-high-port", port: 1053, threshold: 1024, noNewPrivs: true},
		{name: "no-new-privs-relaxed-low-port", port: 53, noNewPrivs: true},
		{name: "no-new-privs-permitted-low-port", port: 53, threshold: 1024, noNewPrivs: true, permit: true},
		{name: "no-new-privs-denied-control", port: 53, threshold: 1024, noNewPrivs: true, permit: true, denied: true},
		{name: "root-low-port", port: 53, threshold: 1024, root: true, permit: true},
		{name: "reload-low-port", port: 53, threshold: 1024, permit: true, extra: "reload 2s 0s", check: checkReload},
		{name: "health-low-port", port: 1053, threshold: 1024, permit: true, extra: "health 127.0.0.1:81", check: checkHealth},
		{name: "dnstap-low-port", port: 1053, threshold: 1024, permit: true, extra: "dnstap listen tcp://127.0.0.1:82", check: checkDnstap},
		{name: "dnstap-tls-low-port", port: 1053, threshold: 1024, permit: true,
			extra: "dnstap listen tls://127.0.0.1:83 {\n tls /tmp/test_cert.pem /tmp/test_key.pem\n }", check: checkDnstapTLS},
	}
	for _, tc := range append(sharedCases, binaryCases...) {
		t.Run(tc.name, func(t *testing.T) { runBinary(t, binary, tc) })
	}
}

func runBinary(t *testing.T, binary string, tc bindCase) {
	t.Helper()
	command(t, "sysctl", "-qw", "net.ipv4.ip_unprivileged_port_start="+strconv.Itoa(tc.threshold))
	uid := "65532"
	if tc.root {
		uid = "0"
	}
	bounding := "-all"
	if tc.permit {
		bounding += ",+net_bind_service"
	}
	args := []string{"--reuid=" + uid, "--regid=" + uid, "--clear-groups", "--bounding-set=" + bounding,
		"--inh-caps=-all", "--ambient-caps=-all"}
	if tc.noNewPrivs {
		args = append(args, "--no-new-privs")
		if tc.denied {
			// An ordinary exec first clears permitted capabilities retained by setpriv.
			args = append(args, "/bin/sh", "-c", `exec "$@"`, "sh")
		}
	}

	host := "127.0.0.1"
	if tc.ipv6 {
		host = "::1"
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "Corefile")
	writeCorefile(t, path, tc.port, "bind "+host+"\n"+tc.extra)
	args = append(args, binary, "-conf", "Corefile")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "setpriv", args...)
	cmd.Dir = dir // Enter the test directory before switching to the nonroot user.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	if tc.denied {
		out, err := cmd.CombinedOutput()
		if err == nil || ctx.Err() != nil || !bytes.Contains(out, []byte("bind: permission denied")) {
			t.Fatalf("expected bind permission failure, got %v\n%s", err, out)
		}
		return
	}
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		cmd.Wait()
		if t.Failed() {
			t.Log(log.String())
		}
	}()
	address := net.JoinHostPort(host, strconv.Itoa(tc.port))
	checkDNS(t, address, address)
	if tc.check != nil {
		tc.check(t, path)
	}
}

func checkReload(t *testing.T, path string) {
	t.Helper()
	writeCorefile(t, path, 54, "bind 127.0.0.1\nreload 2s 0s")
	checkDNS(t, "127.0.0.1:54", "127.0.0.1:54")
}

func checkHealth(t *testing.T, _ string) {
	t.Helper()
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Get("http://127.0.0.1:81/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "OK" {
		t.Fatalf("health response: %d %q, %v", resp.StatusCode, body, err)
	}
}

func checkDnstap(t *testing.T, _ string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", "127.0.0.1:82", 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

func checkDnstapTLS(t *testing.T, _ string) {
	t.Helper()
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", "127.0.0.1:83",
		&tls.Config{InsecureSkipVerify: true, ServerName: "localhost"}) // Test certificate.
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

func TestImage(t *testing.T) {
	image := os.Getenv("COREDNS_CAPABILITY_IMAGE")
	if image == "" {
		t.Skip("requires the CoreDNS image built by the capability job")
	}
	for _, tc := range sharedCases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "Corefile")
			writeCorefile(t, path, tc.port, "")
			port := strconv.Itoa(tc.port)
			args := []string{"run", "--pull=never", "-d", "--cap-drop=ALL", "--sysctl", "net.ipv4.ip_unprivileged_port_start=" + strconv.Itoa(tc.threshold),
				"-v", path + ":/Corefile:ro", "-p", "127.0.0.1::" + port + "/tcp", "-p", "127.0.0.1::" + port + "/udp"}
			if tc.permit {
				args = append(args, "--cap-add=NET_BIND_SERVICE")
			}
			id := command(t, "docker", append(args, image, "-conf", "/Corefile")...)
			defer command(t, "docker", "rm", "-f", id)
			if tc.denied {
				status := command(t, "docker", "wait", id)
				log, err := exec.CommandContext(t.Context(), "docker", "logs", id).CombinedOutput()
				if err != nil || status == "0" || !bytes.Contains(log, []byte("bind: permission denied")) {
					t.Fatalf("expected bind permission failure, got status %s, log error %v\n%s", status, err, log)
				}
				return
			}
			checkDNS(t, command(t, "docker", "port", id, port+"/udp"), command(t, "docker", "port", id, port+"/tcp"))
		})
	}
}
