package cache

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/metadata"
	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/test"

	"github.com/miekg/dns"
)

// A background refresh triggered by prefetch or serve_stale must outlive the
// client request that started it. DoH/gRPC requests end as soon as the answer
// is written and the cancel plugin cancels its timeout context when ServeDNS
// returns, so a refresh using that context is aborted before it reaches the
// upstream. See https://github.com/coredns/coredns/issues/9038.
func TestRefreshOutlivesClientContext(t *testing.T) {
	modes := []struct {
		name    string
		ttl     int
		advance time.Duration
		setup   func(c *Cache)
	}{
		{
			name:    "prefetch",
			ttl:     80,
			advance: 73 * time.Second,
			setup: func(c *Cache) {
				c.prefetch = 1
				c.percentage = 10
				c.duration = time.Minute
			},
		},
		{
			name:    "serve_stale immediate",
			ttl:     30,
			advance: 40 * time.Second,
			setup: func(c *Cache) {
				c.staleUpTo = time.Hour
			},
		},
		{
			name:    "serve_stale verify timeout",
			ttl:     30,
			advance: 40 * time.Second,
			setup: func(c *Cache) {
				c.staleUpTo = time.Hour
				c.verifyStale = true
				c.verifyStaleTimeout = 20 * time.Millisecond
			},
		},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			base := time.Unix(1800000000, 0)
			var nowUnix atomic.Int64
			nowUnix.Store(base.Unix())

			c := New()
			c.now = func() time.Time { return time.Unix(nowUnix.Load(), 0) }
			mode.setup(c)

			var calls atomic.Int32
			started := make(chan struct{})
			release := make(chan struct{})
			refreshErr := make(chan error, 1)
			refreshMetadata := make(chan string, 1)
			done := make(chan struct{})
			c.Next = plugin.HandlerFunc(func(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
				n := calls.Add(1)
				ip := "127.0.0.1"
				if n > 1 {
					close(started)
					<-release
					refreshErr <- ctx.Err()
					if f := metadata.ValueFunc(ctx, "test/request"); f != nil {
						refreshMetadata <- f()
					} else {
						refreshMetadata <- ""
					}
					metadata.SetValueFunc(ctx, "test/refresh", func() string { return "refresh" })
					ip = "127.0.0.2"
					defer close(done)
				}
				m := new(dns.Msg)
				m.SetReply(r)
				m.Response, m.RecursionAvailable = true, true
				m.Answer = []dns.RR{test.A(fmt.Sprintf("%s %d IN A %s", r.Question[0].Name, mode.ttl, ip))}
				return dns.RcodeSuccess, w.WriteMsg(m)
			})

			primeCtx := metadata.ContextWithMetadata(context.Background())
			metadata.SetValueFunc(primeCtx, "test/request", func() string { return "preserved" })

			req := new(dns.Msg)
			req.SetQuestion("refresh.example.org.", dns.TypeA)
			if _, err := c.ServeDNS(primeCtx, dnstest.NewRecorder(&test.ResponseWriter{}), req); err != nil {
				t.Fatal(err)
			}

			nowUnix.Store(base.Add(mode.advance).Unix())
			ctx, cancel := context.WithCancel(primeCtx)
			rec := dnstest.NewRecorder(&test.ResponseWriter{})
			if _, err := c.ServeDNS(ctx, rec, req.Copy()); err != nil {
				t.Fatal(err)
			}
			if rec.Msg == nil {
				t.Fatal("expected a response for the triggering request")
			}
			// The client request ends as soon as the answer has been written.
			cancel()

			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("background refresh did not start")
			}
			close(release)
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("background refresh did not finish")
			}
			if err := <-refreshErr; err != nil {
				t.Fatalf("background refresh inherited the client context: %v", err)
			}
			if got := <-refreshMetadata; got != "preserved" {
				t.Fatalf("background refresh lost request metadata: got %q", got)
			}

			deadline := time.Now().Add(time.Second)
			want := fmt.Sprintf("refresh.example.org.\t%d\tIN\tA\t127.0.0.2", mode.ttl)
			for {
				i := c.exists("refresh.example.org.", dns.TypeA, dns.ClassINET, false)
				if i != nil && len(i.Answer) == 1 && i.Answer[0].String() == want {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("refreshed entry was not cached, got %v", i)
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}
