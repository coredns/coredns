package loadbalance

import (
	"testing"

	"github.com/coredns/coredns/plugin/test"

	"github.com/miekg/dns"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
)

func TestShuffleMetrics(t *testing.T) {
	inFlight := testutil.ToFloat64(shufflesInFlight)
	histogram := shuffleDuration.WithLabelValues("2-4").(prometheus.Histogram)
	var before dto.Metric
	if err := histogram.Write(&before); err != nil {
		t.Fatal(err)
	}

	w := &LoadBalanceResponseWriter{
		ResponseWriter: &test.ResponseWriter{},
		shuffle: func(msg *dns.Msg) *dns.Msg {
			if got := testutil.ToFloat64(shufflesInFlight); got != inFlight+1 {
				t.Errorf("shuffles in flight during policy = %v, want %v", got, inFlight+1)
			}
			return msg
		},
	}
	query := new(dns.Msg).SetQuestion("example.org.", dns.TypeA)
	reply := new(dns.Msg).SetReply(query)
	reply.Answer = []dns.RR{
		test.A("example.org. 60 IN A 192.0.2.1"),
		test.A("example.org. 60 IN A 192.0.2.2"),
	}
	if err := w.WriteMsg(reply); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(shufflesInFlight); got != inFlight {
		t.Errorf("shuffles in flight after policy = %v, want %v", got, inFlight)
	}
	var after dto.Metric
	if err := histogram.Write(&after); err != nil {
		t.Fatal(err)
	}
	if got, want := after.GetHistogram().GetSampleCount(), before.GetHistogram().GetSampleCount()+1; got != want {
		t.Errorf("shuffle duration observations for 2-4 answers = %d, want %d", got, want)
	}
}
