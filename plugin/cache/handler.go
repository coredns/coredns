package cache

import (
	"context"
	"math"
	"time"

	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/metadata"
	"github.com/coredns/coredns/plugin/metrics"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

// ServeDNS implements the plugin.Handler interface.
func (c *Cache) ServeDNS(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
	// The cache only handles QUERY messages. In particular, an UPDATE can
	// have the same zone name and QTYPE as a cached query, but must always
	// reach the authoritative handler instead of being answered from cache.
	if r.Opcode != dns.OpcodeQuery {
		return plugin.NextOrFailure(c.Name(), c.Next, ctx, w, r)
	}

	// The cache does not change r. A refresh or prefetch copies r before it
	// changes the request.
	state := request.Request{W: w, Req: r}
	do := state.Do()
	cd := r.CheckingDisabled
	ad := r.AuthenticatedData

	if !plugin.Zones(c.Zones).Contains(state.Name()) || plugin.Zones(c.bypass).Contains(state.Name()) {
		return plugin.NextOrFailure(c.Name(), c.Next, ctx, w, r.Copy())
	}

	now := c.now()
	server := metrics.WithServer(ctx)

	// A DO=1 acquisition can also answer DO=0 clients. A DO=0 entry cannot
	// answer DO=1: that miss upgrades the shared slot without forcing DO on
	// ordinary misses. Failures are shared the other way, see item.servesDO.

	i := c.getIfNotStale(now, state, server)
	if i == nil {
		refreshState := authenticatedRefreshState(state)
		crr := &ResponseWriter{ResponseWriter: w, Cache: c, state: refreshState, server: server, do: do, ad: ad, cd: cd,
			nexcept: c.nexcept, pexcept: c.pexcept, wildcardFunc: wildcardFunc(ctx)}
		ret, err := c.doRefresh(ctx, refreshState, crr)
		// The next plugin can fail without writing a response, e.g. forward when
		// the upstream times out. In that case the failure never reaches
		// ResponseWriter.WriteMsg, so it is not cached and every client retry
		// hits the upstream again. Store a SERVFAIL bounded by the servfail TTL
		// so identical queries are answered from the cache while it is valid.
		// A canceled request context (e.g. a canceled DoH request) is not an
		// upstream failure, so it must not poison the shared failure cache.
		if err != nil && ret == dns.RcodeServerFailure && ctx.Err() == nil && crr.lastResponse == nil && c.failttl > 0 {
			crr.cacheServerFailure(refreshState.Req)
		}
		return ret, err
	}
	stale := !i.withinLifetime(now, 0)
	if stale {
		// serve stale behavior
		if c.verifyStale {
			failureRecheck := c.staleRecheck
			nowFunc := c.now
			trackRefresh := failureRecheck > 0 || c.verifyStaleTimeout > 0
			if !trackRefresh || i.beginRefresh(now, failureRecheck) {
				refreshState := authenticatedRefreshState(state)
				refreshState = dnssecRefreshState(refreshState, i.do)
				crr := &ResponseWriter{ResponseWriter: w, Cache: c, state: refreshState, server: server, do: do, ad: ad, cd: cd, refreshItem: i}
				if c.verifyStaleTimeout > 0 {
					// Background verify: cache the response but do not write to the wire.
					// On timeout, we serve the stale entry below and let the goroutine continue.
					crr.prefetch = true
				}
				cw := newVerifyStaleResponseWriter(crr)
				if c.verifyStaleTimeout == 0 {
					ret, err := c.doRefresh(ctx, refreshState, cw)
					if trackRefresh {
						i.endRefresh(nowFunc(), failureRecheck, cw.refreshed)
					}
					if cw.refreshed {
						return ret, err
					}
				} else if served, ret, err := c.verifyWithTimeout(ctx, refreshState, w, cw, r, do, ad, i, failureRecheck, nowFunc); served {
					return ret, err
				}
			} else if c.awaitRefresh(ctx, i) {
				// A refresh was already running for this entry: wait for it and
				// serve whatever is cached now instead of the stale entry, so a
				// verify that succeeds is not hidden behind a stale answer. When
				// only the failure recheck delay is active (no refresh running)
				// this returns immediately and the stale entry below is served.
				now = nowFunc()
				if ni, _ := c.lookupIfNotStale(now, state); ni != nil {
					i = ni
				}
				stale = !i.withinLifetime(now, 0)
			}
		}

		if stale {
			// Adjust the time to get a 0 TTL in the reply built from a stale item.
			// A request that waited for an in-flight refresh may have been handed
			// a fresh entry above, in which case it keeps its real TTL and is not
			// counted as served stale.
			now = now.Add(time.Duration(i.ttl(now)) * time.Second)
			if !c.verifyStale {
				c.tryPrefetch(ctx, i, server, r, do, cd, now, true)
			}
			servedStale.WithLabelValues(server, c.zonesMetricLabel, c.viewMetricLabel).Inc()
		}
	} else if c.shouldPrefetch(i, now) {
		c.tryPrefetch(ctx, i, server, r, do, cd, now, false)
	}

	if i.wildcard != "" {
		// Set wildcard source record name to metadata
		metadata.SetValueFunc(ctx, "zone/wildcard", func() string {
			return i.wildcard
		})
	}

	if c.keepttl {
		// If keepttl is enabled we fake the current time to the stored
		// one so that we always get the original TTL
		now = i.stored
	}
	var resp *dns.Msg
	if stale && c.staleTTL > 0 {
		staleTTL := uint32(c.staleTTL / time.Second) // #nosec G115 -- configuration parsing bounds this to the DNS TTL range.
		resp = i.toMsgWithTTL(r, staleTTL, do, ad)
	} else {
		resp = i.toMsg(r, now, do, ad)
	}
	w.WriteMsg(resp)
	return dns.RcodeSuccess, nil
}

func wildcardFunc(ctx context.Context) func() string {
	return func() string {
		// Get wildcard source record name from metadata
		if f := metadata.ValueFunc(ctx, "zone/wildcard"); f != nil {
			return f()
		}
		return ""
	}
}

// tryPrefetch dispatches a background prefetch for i if one is not already in
// flight. The CAS on i.refreshing ensures at most one prefetch goroutine per
// item, so prefetch load scales with distinct stale keys rather than QPS.
func (c *Cache) tryPrefetch(ctx context.Context, i *item, server string, req *dns.Msg, do, cd bool, now time.Time, stale bool) {
	failureRecheck := time.Duration(0)
	if stale {
		failureRecheck = c.staleRecheck
	}
	nowFunc := c.now
	if !i.beginRefresh(nowFunc(), failureRecheck) {
		return
	}
	cw := newPrefetchResponseWriter(server, req, do, cd, c)
	cw.refreshItem = i
	cw.state = dnssecRefreshState(cw.state, i.do)
	// Build the detached context before starting the goroutine: the metadata
	// map of ctx is still written by the foreground request.
	refreshCtx := refreshContext(ctx)
	go func() {
		refreshed := c.doPrefetch(refreshCtx, cw, i, now, stale)
		i.endRefresh(nowFunc(), failureRecheck, refreshed)
	}()
}

// refreshContext returns the context for a background cache refresh. The
// refresh outlives the client request that triggered it (a DoH or gRPC request
// whose context ends with the response, or the cancel plugin), so it must not
// inherit that cancellation. Upstream plugins bound the refresh themselves
// (forward has its own timeout), so the client's deadline is dropped as well.
// Request metadata is copied into a fresh map so the refresh can write its own
// labels without racing the foreground request.
func refreshContext(ctx context.Context) context.Context {
	refreshCtx := metadata.ContextWithMetadata(context.WithoutCancel(ctx))
	for label, valueFunc := range metadata.ValueFuncs(ctx) {
		metadata.SetValueFunc(refreshCtx, label, valueFunc)
	}
	return refreshCtx
}

func (c *Cache) doPrefetch(ctx context.Context, cw *ResponseWriter, i *item, now time.Time, stale bool) bool {
	cachePrefetches.WithLabelValues(cw.server, c.zonesMetricLabel, c.viewMetricLabel).Inc()
	refreshed := true
	if stale {
		refreshWriter := newVerifyStaleResponseWriter(cw)
		c.doRefresh(ctx, cw.state, refreshWriter)
		refreshed = refreshWriter.refreshed
	} else {
		c.doRefresh(ctx, cw.state, cw)
	}
	if !refreshed {
		return false
	}

	// When prefetching we loose the item i, and with it the frequency
	// that we've gathered sofar. See we copy the frequencies info back
	// into the new item that was stored in the cache.
	if i1 := c.exists(cw.state.Name(), cw.state.QType(), cw.state.QClass(), cw.cd); i1 != nil {
		i1.Reset(now, i.Hits())
	}
	return true
}

func (c *Cache) doRefresh(ctx context.Context, state request.Request, cw dns.ResponseWriter) (int, error) {
	return plugin.NextOrFailure(c.Name(), c.Next, ctx, cw, state.Req)
}

// verifyWithTimeout runs the upstream verify in a background goroutine and races it
// against verifyStaleTimeout. If the verify completes within the timeout and the
// response is accepted by verifyStaleResponseWriter, the freshly cached entry is
// served to the client and served is true. Otherwise served is false and the caller
// falls through to serve stale; the goroutine continues to run and any cacheable
// response updates the cache without writing to the detached client connection.
func (c *Cache) verifyWithTimeout(ctx context.Context, state request.Request, w dns.ResponseWriter, cw *verifyStaleResponseWriter, r *dns.Msg, do, ad bool, i *item, failureRecheck time.Duration, now func() time.Time) (served bool, code int, err error) {
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	refreshCtx := refreshContext(ctx)
	go func() {
		rc, re := c.doRefresh(refreshCtx, state, cw)
		i.endRefresh(now(), failureRecheck, cw.refreshed)
		done <- result{rc, re}
	}()
	timer := time.NewTimer(c.verifyStaleTimeout)
	defer timer.Stop()
	select {
	case res := <-done:
		if !cw.refreshed {
			return false, 0, nil
		}
		if cw.response == nil {
			return true, res.code, res.err
		}
		response := cw.response
		if cw.item != nil {
			now := c.now()
			if c.keepttl {
				now = cw.item.stored
			}
			response = cw.item.toMsg(r, now, do, ad)
		}
		if err := w.WriteMsg(response); err != nil {
			return true, dns.RcodeServerFailure, err
		}
		return true, dns.RcodeSuccess, nil
	case <-timer.C:
		return false, 0, nil
	}
}

// awaitRefresh waits for an in-flight refresh of i to finish and reports
// whether it finished. The wait is bounded by the configured verify timeout
// when set, and is abandoned when ctx is done. When no refresh is running it
// returns immediately. The refresher signals completion by closing the
// channel published by beginRefresh, so waiting requests sleep instead of
// polling.
func (c *Cache) awaitRefresh(ctx context.Context, i *item) bool {
	var timeout <-chan time.Time
	if c.verifyStaleTimeout > 0 {
		timer := time.NewTimer(c.verifyStaleTimeout)
		defer timer.Stop()
		timeout = timer.C
	}
	for i.refreshing.Load() {
		ch := i.refreshDone.Load()
		if ch == nil {
			// The refresh just started and has not published its done
			// channel yet; yield briefly and retry.
			select {
			case <-ctx.Done():
				return false
			case <-timeout:
				return false
			case <-time.After(time.Microsecond):
			}
			continue
		}
		select {
		case <-ctx.Done():
			return false
		case <-timeout:
			return false
		case <-*ch:
		}
	}
	return true
}

func (c *Cache) shouldPrefetch(i *item, now time.Time) bool {
	if c.prefetch <= 0 {
		return false
	}
	i.Update(c.duration, now)
	threshold := int(math.Ceil(float64(c.percentage) / 100 * float64(i.origTTL/time.Second)))
	return i.Hits() >= c.prefetch && i.ttl(now) <= threshold
}

func authenticatedRefreshState(state request.Request) request.Request {
	state.Req = state.Req.Copy()
	state.Req.AuthenticatedData = true
	return state
}

// dnssecRefreshState preserves an entry's acquisition capability when an
// unsigned client triggers refresh. The caller already owns the request copy.
func dnssecRefreshState(state request.Request, do bool) request.Request {
	if do {
		if opt := state.Req.IsEdns0(); opt != nil {
			opt.SetDo()
		} else {
			state.Req.SetEdns0(dns.DefaultMsgSize, true)
		}
		// Request caches its EDNS lookup; discard it after changing the OPT.
		state = request.Request{Req: state.Req, W: state.W}
	}
	return state
}

// Name implements the Handler interface.
func (c *Cache) Name() string { return "cache" }

// getIfNotStale returns an item if it exists in the cache and has not expired.
func (c *Cache) getIfNotStale(now time.Time, state request.Request, server string) *item {
	cacheRequests.WithLabelValues(server, c.zonesMetricLabel, c.viewMetricLabel).Inc()

	i, hit := c.lookupIfNotStale(now, state)
	if i == nil {
		cacheMisses.WithLabelValues(server, c.zonesMetricLabel, c.viewMetricLabel).Inc()
		return nil
	}
	cacheHits.WithLabelValues(server, hit, c.zonesMetricLabel, c.viewMetricLabel).Inc()
	return i
}

// lookupIfNotStale returns an item if it exists in the cache and has not
// expired, without recording any metrics. It applies the same selection as
// getIfNotStale: prefer_positive checks the success cache first, and a cached
// SERVFAIL never shadows a usable positive entry. The second return value is
// the hit class (Success or Denial) for the metrics recorded by getIfNotStale.
// Callers that already counted the request, such as a request that waited for
// an in-flight refresh, use this to avoid counting the same request twice.
func (c *Cache) lookupIfNotStale(now time.Time, state request.Request) (*item, string) {
	k := hash(state.Name(), state.QType(), state.QClass(), state.Req.CheckingDisabled)

	if c.preferPositive && c.staleUpTo > 0 {
		if i, ok := c.pcache.Get(k); ok {
			i = i.answeringItem(state)
			if i != nil {
				if i.withinLifetime(now, c.staleUpTo) {
					return i, Success
				}
			}
		}
	}

	if i, ok := c.ncache.Get(k); ok {
		if i.matches(state) && i.withinLifetime(now, c.staleUpTo) {
			// SERVFAIL is transient; prefer a valid positive cache entry if one
			// exists, so a cached SERVFAIL does not shadow a previously good answer.
			if i.Rcode == dns.RcodeServerFailure {
				if p, pok := c.pcache.Get(k); pok {
					if p.matches(state) && p.withinLifetime(now, c.staleUpTo) {
						return p, Success
					}
				}
			}
			return i, Denial
		}
	}
	if i, ok := c.pcache.Get(k); ok {
		if i.matches(state) && i.withinLifetime(now, c.staleUpTo) {
			return i, Success
		}
	}
	return nil, ""
}

// exists unconditionally returns an item if it exists in the cache.
func (c *Cache) exists(name string, qtype, qclass uint16, cd bool) *item {
	k := hash(name, qtype, qclass, cd)
	if i, ok := c.ncache.Get(k); ok {
		return i
	}
	if i, ok := c.pcache.Get(k); ok {
		return i
	}
	return nil
}
