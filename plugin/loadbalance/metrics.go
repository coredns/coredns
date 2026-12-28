package loadbalance

import (
	"time"

	"github.com/coredns/coredns/plugin"

	"github.com/miekg/dns"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var shufflesInFlight = promauto.NewGauge(prometheus.GaugeOpts{
	Namespace: plugin.Namespace,
	Subsystem: "loadbalance",
	Name:      "shuffles_in_flight",
	Help:      "Number of responses currently executing the load balancing policy.",
})

var shuffleDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
	Namespace: plugin.Namespace,
	Subsystem: "loadbalance",
	Name:      "shuffle_duration_seconds",
	Buckets:   []float64{0.00001, 0.0001, 0.001, 0.01, 0.1, 1, 5},
	Help:      "Duration of the load balancing policy by answer record count bucket, excluding the response write.",
}, []string{"answer_size"})

// Cache the bounded series so the hot path does not look up labels on every answer.
var shuffleDurations = struct {
	single, small, medium, large prometheus.Observer
}{
	shuffleDuration.WithLabelValues("0-1"),
	shuffleDuration.WithLabelValues("2-4"),
	shuffleDuration.WithLabelValues("5-16"),
	shuffleDuration.WithLabelValues("17+"),
}

func shuffle(policy func(*dns.Msg) *dns.Msg, response *dns.Msg) *dns.Msg {
	duration := shuffleDurations.single
	switch count := len(response.Answer); {
	case count > 16:
		duration = shuffleDurations.large
	case count > 4:
		duration = shuffleDurations.medium
	case count > 1:
		duration = shuffleDurations.small
	}

	shufflesInFlight.Inc()
	defer shufflesInFlight.Dec()
	start := time.Now()
	result := policy(response)
	duration.Observe(time.Since(start).Seconds())
	return result
}
