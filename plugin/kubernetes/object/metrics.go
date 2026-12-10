package object

import (
	"time"

	"github.com/coredns/coredns/plugin"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"k8s.io/client-go/tools/cache"
)

var (
	// DNSProgrammingLatency is defined as the time it took to program a DNS instance - from the time
	// a service or pod has changed to the time the change was propagated and was available to be
	// served by a DNS server.
	// The definition of this SLI can be found at https://github.com/kubernetes/community/blob/master/sig-scalability/slos/dns_programming_latency.md
	// Note that the metrics is partially based on the time exported by the endpoints controller on
	// the master machine. The measurement may be inaccurate if there is a clock drift between the
	// node and master machine.
	// The service_kind label can be one of:
	//   * cluster_ip
	//   * headless_with_selector
	//   * headless_without_selector
	DNSProgrammingLatency = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: plugin.Namespace,
		Subsystem: "kubernetes",
		Name:      "dns_programming_duration_seconds",
		// From 1 millisecond to ~17 minutes.
		Buckets:                     prometheus.ExponentialBuckets(0.001, 2, 20),
		NativeHistogramBucketFactor: plugin.NativeHistogramBucketFactor,
		Help:                        "Histogram of the time (in seconds) it took to program a dns instance.",
	}, []string{"service_kind"})

	// DurationSinceFunc returns the duration elapsed since the given time.
	// Added as a global variable to allow injection for testing.
	DurationSinceFunc = time.Since
)

// LatencyHandler returns a cache.ResourceEventHandler that calls h and then
// records the DNS programming latency of each added, updated or deleted
// *Endpoints or *MultiClusterEndpoints, once it is in the informer's cache.
// services returns the Services with the given index key.
func LatencyHandler(h cache.ResourceEventHandler, services func(key string) []*Service) cache.ResourceEventHandler {
	return cache.ResourceEventHandlerDetailedFuncs{
		AddFunc: func(obj any, isInInitialList bool) {
			h.OnAdd(obj, isInInitialList)
			recordLatency(obj, services)
		},
		UpdateFunc: func(oldObj, newObj any) {
			h.OnUpdate(oldObj, newObj)
			recordLatency(newObj, services)
		},
		DeleteFunc: func(obj any) {
			h.OnDelete(obj)
			// A tombstone's final state is unknown, so is not a *Endpoints: nothing is recorded.
			recordLatency(obj, services)
		},
	}
}

func recordLatency(obj any, services func(key string) []*Service) {
	var tt int64
	var key string
	switch e := obj.(type) {
	case *Endpoints:
		tt, key = e.LastChangeTriggerTime, e.Index
	case *MultiClusterEndpoints:
		tt, key = e.LastChangeTriggerTime, e.ServiceIndex
	}
	if tt == 0 {
		return
	}
	observe(time.Unix(0, tt), services(key))
}

func observe(tt time.Time, services []*Service) {
	// Note: len(services) != 1 can be a false negative if the service informer is lagging,
	// i.e. we may not see a recently created service. Given that services don't change very
	// often (compared to much more frequent endpoint changes), cases when this method skips
	// recording should be relatively rare. We intentionally accept this flaw to keep the
	// solution simple.
	if len(services) != 1 {
		return
	}

	// If we're here it means that the Endpoints object was created by the endpoints-controller
	// (because the LastChangeTriggerTime annotation is set) and the backing Service is known.
	// For headless services this means the service has a selector ("headless_with_selector").
	// For non-headless services the service kind is "cluster_ip".
	serviceKind := "cluster_ip"
	if services[0].Headless() {
		serviceKind = "headless_with_selector"
	}
	DNSProgrammingLatency.WithLabelValues(serviceKind).
		Observe(DurationSinceFunc(tt).Seconds())
}
