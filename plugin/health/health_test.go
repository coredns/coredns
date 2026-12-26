package health

import (
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestHealth(t *testing.T) {
	h := &health{Addr: ":0"}

	if err := h.OnStartup(); err != nil {
		t.Fatalf("Unable to startup the health server: %v", err)
	}
	defer h.OnFinalShutdown()

	address := fmt.Sprintf("http://%s%s", h.ln.Addr().String(), "/health")

	response, err := http.Get(address)
	if err != nil {
		t.Fatalf("Unable to query %s: %v", address, err)
	}
	if response.StatusCode != http.StatusOK {
		t.Errorf("Invalid status code: expecting '200', got '%d'", response.StatusCode)
	}
	content, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("Unable to get response body from %s: %v", address, err)
	}
	response.Body.Close()

	if string(content) != http.StatusText(http.StatusOK) {
		t.Errorf("Invalid response body: expecting 'OK', got '%s'", string(content))
	}
}

func TestHealthLameduck(t *testing.T) {
	h := &health{Addr: ":0", lameduck: 250 * time.Millisecond}

	if err := h.OnStartup(); err != nil {
		t.Fatalf("Unable to startup the health server: %v", err)
	}

	h.OnFinalShutdown()
}

func TestHealthURI(t *testing.T) {
	tests := []struct {
		addr     string
		wantHost string
	}{
		{addr: ":0", wantHost: "localhost"},
		{addr: "127.0.0.1:0", wantHost: "127.0.0.1"},
	}

	for _, tc := range tests {
		h := &health{Addr: tc.addr}
		if err := h.OnStartup(); err != nil {
			t.Fatalf("OnStartup(%q) failed: %v", tc.addr, err)
		}
		defer h.OnFinalShutdown()

		if got := h.healthURI.Hostname(); got != tc.wantHost {
			t.Errorf("Addr %q: hostname = %q, want %q", tc.addr, got, tc.wantHost)
		}
		if port := h.healthURI.Port(); port == "" || port == "0" {
			t.Errorf("Addr %q: invalid port %q in healthURI %q", tc.addr, port, h.healthURI.String())
		}

		resp, err := http.Get(h.healthURI.String())
		if err != nil {
			t.Fatalf("GET %s failed: %v", h.healthURI.String(), err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", h.healthURI.String(), resp.StatusCode)
		}
	}
}
