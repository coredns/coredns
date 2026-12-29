package reload

import (
	"context"
	"crypto/sha512"
	"fmt"
	golog "log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/core/dnsserver"
	_ "github.com/coredns/coredns/plugin/bind"
	_ "github.com/coredns/coredns/plugin/template"
	_ "github.com/coredns/coredns/plugin/whoami"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// Isolate the process-global Caddyfile loader and metrics from the other tests.
func TestFailedReloadKeepsVersionInfo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Caddy restart requires passing listener file descriptors")
	}
	const helper = "COREDNS_TEST_RELOAD_VERSION_INFO"
	if os.Getenv(helper) != "1" {
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, "-test.run=^TestFailedReloadKeepsVersionInfo$", "-test.count=1", "-test.timeout=45s", "-test.v")
		cmd.Env = append(os.Environ(), helper+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("reload subprocess: %v\n%s", err, output)
		}
		return
	}
	golog.SetOutput(os.Stderr)
	if err := dnsserver.Register(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	corefile := func(directive string) caddy.Input {
		return caddy.CaddyfileInput{
			Filepath:       filepath.Join(dir, "Corefile"),
			Contents:       fmt.Appendf(nil, ".:0 {\n    bind 127.0.0.1\n    reload 2s 0s\n    %s\n}\n", directive),
			ServerTypeName: "dns",
		}
	}
	var mu sync.Mutex
	current := corefile("whoami")
	load := func(input caddy.Input) {
		mu.Lock()
		defer mu.Unlock()
		current = input
	}
	caddy.SetDefaultCaddyfileLoader("reload-version-info-test", caddy.LoaderFunc(func(string) (caddy.Input, error) {
		mu.Lock()
		defer mu.Unlock()
		return current, nil
	}))
	started := make(chan struct{}, 3)
	caddy.RegisterEventHook("test_reload_version_info_started", func(event caddy.EventName, _ any) error {
		if event == caddy.InstanceStartupEvent {
			started <- struct{}{}
		}
		return nil
	})
	instance, err := caddy.Start(current)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	t.Cleanup(func() {
		for _, inst := range caddy.Instances() {
			for _, err := range inst.ShutdownCallbacks() {
				if err != nil {
					t.Error(err)
				}
			}
		}
		if err := caddy.Stop(); err != nil {
			t.Error(err)
		}
		instance.Wait()
	})

	valid := corefile(`template IN A {
        answer "{{ .Name }} 60 IN A 192.0.2.1"
    }`)
	load(valid)
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("valid reload did not start a new instance")
	}

	failed := testutil.ToFloat64(failedCount)
	load(corefile("no_such_plugin"))
	deadline := time.Now().Add(10 * time.Second)
	for testutil.ToFloat64(failedCount) == failed {
		if time.Now().After(deadline) {
			t.Fatal("invalid reload was not attempted")
		}
		time.Sleep(10 * time.Millisecond)
	}

	compareVersionInfo := func(input caddy.Input) error {
		parsed, err := parse(input)
		if err != nil {
			return err
		}
		want := fmt.Sprintf(`# HELP coredns_reload_version_info A metric with a constant '1' value labeled by hash, and value which type of hash generated.
# TYPE coredns_reload_version_info gauge
coredns_reload_version_info{hash="sha512",value="%x"} 1
`, sha512.Sum512(parsed))
		return testutil.CollectAndCompare(reloadInfo, strings.NewReader(want))
	}
	if err := compareVersionInfo(valid); err != nil {
		t.Fatal(err)
	}

	original := corefile("whoami")
	load(original)
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("reload after a failed one did not start a new instance")
	}
	// The old watcher sets the gauge after Restart emits the startup event.
	deadline = time.Now().Add(10 * time.Second)
	for {
		err := compareVersionInfo(original)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
