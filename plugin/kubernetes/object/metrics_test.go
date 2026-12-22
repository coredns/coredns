package object

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	dto "github.com/prometheus/client_model/go"
	api "k8s.io/api/core/v1"
)

// histSampleCount reads the sample count for a specific service_kind label
// from a HistogramVec.
func histSampleCount(t *testing.T, vec *prometheus.HistogramVec, label string) uint64 {
	t.Helper()
	obs, err := vec.GetMetricWithLabelValues(label)
	if err != nil {
		t.Fatalf("GetMetricWithLabelValues(%q): %v", label, err)
	}
	m, ok := obs.(prometheus.Metric)
	if !ok {
		t.Fatalf("observer for label %q does not implement prometheus.Metric", label)
	}
	pb := &dto.Metric{}
	if err := m.Write(pb); err != nil {
		t.Fatalf("Write metric for label %q: %v", label, err)
	}
	return pb.GetHistogram().GetSampleCount()
}

// useTestLatencyMetric replaces DNSProgrammingLatency with a fresh histogram
// and makes every latency one second, until the test ends. Tests that call it
// must NOT call t.Parallel(): it swaps package-level vars.
func useTestLatencyMetric(t *testing.T) {
	t.Helper()
	origMetric := DNSProgrammingLatency
	DNSProgrammingLatency = promauto.With(prometheus.NewRegistry()).NewHistogramVec(prometheus.HistogramOpts{
		Name:    "test_dns_programming_duration_seconds",
		Help:    "test histogram",
		Buckets: prometheus.ExponentialBuckets(0.001, 2, 20),
	}, []string{"service_kind"})
	t.Cleanup(func() { DNSProgrammingLatency = origMetric })

	origDurationSince := DurationSinceFunc
	DurationSinceFunc = func(time.Time) time.Duration { return time.Second }
	t.Cleanup(func() { DurationSinceFunc = origDurationSince })
}

func TestObserve(t *testing.T) {
	tests := []struct {
		name            string
		services        []*Service
		wantLabel       string
		wantSampleCount uint64
	}{
		{
			name:            "headless_with_selector: headless service",
			services:        []*Service{{ClusterIPs: []string{api.ClusterIPNone}}},
			wantLabel:       "headless_with_selector",
			wantSampleCount: 1,
		},
		{
			name:            "cluster_ip: ClusterIP service",
			services:        []*Service{{ClusterIPs: []string{"10.0.0.1"}}},
			wantLabel:       "cluster_ip",
			wantSampleCount: 1,
		},
		{
			name:            "informer lag: no backing service found, no observation",
			services:        nil,
			wantLabel:       "cluster_ip",
			wantSampleCount: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			useTestLatencyMetric(t)

			observe(time.Now().Add(-time.Second), tc.services)

			got := histSampleCount(t, DNSProgrammingLatency, tc.wantLabel)
			if got != tc.wantSampleCount {
				t.Errorf("sample count for label %q = %d, want %d", tc.wantLabel, got, tc.wantSampleCount)
			}
		})
	}
}
