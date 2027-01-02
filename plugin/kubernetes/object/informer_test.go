package object

import (
	"slices"
	"testing"
	"time"

	api "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/cache"
	mcs "sigs.k8s.io/mcs-api/pkg/apis/v1alpha1"
)

func TestTransform(t *testing.T) {
	tr := transform(&api.Service{}, ToService)

	got, err := tr(&api.Service{ObjectMeta: meta.ObjectMeta{Name: "svc", Namespace: "ns"}, Spec: api.ServiceSpec{ClusterIPs: []string{"10.0.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	svc, ok := got.(*Service)
	if !ok {
		t.Fatalf("got %T, want *Service", got)
	}

	// Already transformed objects are returned unchanged.
	again, err := tr(svc)
	if err != nil {
		t.Fatal(err)
	}
	if again != svc {
		t.Error("transforming a *Service did not return it unchanged")
	}

	// So are tombstones.
	tomb := cache.DeletedFinalStateUnknown{Key: "ns/svc", Obj: svc}
	if got, err := tr(tomb); err != nil || got != tomb {
		t.Errorf("tombstone: got %v, %v; want it unchanged", got, err)
	}
}

func testSlice(annotations map[string]string, labels map[string]string) *discovery.EndpointSlice {
	return &discovery.EndpointSlice{
		ObjectMeta:  meta.ObjectMeta{Name: "svc-abcde", Namespace: "ns", Labels: labels, Annotations: annotations},
		AddressType: discovery.AddressTypeIPv4,
		Endpoints:   []discovery.Endpoint{{Addresses: []string{"10.0.0.1"}}},
	}
}

func TestEndpointSliceLastChangeTriggerTime(t *testing.T) {
	tt := time.Date(2026, 11, 1, 12, 0, 0, 123, time.UTC)
	tests := []struct {
		name        string
		annotations map[string]string
		want        int64
	}{
		{"unset", nil, 0},
		{"valid", map[string]string{api.EndpointsLastChangeTriggerTime: tt.Format(time.RFC3339Nano)}, tt.UnixNano()},
		{"invalid", map[string]string{api.EndpointsLastChangeTriggerTime: "yesterday"}, 0},
		{"zero time", map[string]string{api.EndpointsLastChangeTriggerTime: "0001-01-01T00:00:00Z"}, 0},
		{"out of range", map[string]string{api.EndpointsLastChangeTriggerTime: "2300-01-01T00:00:00Z"}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			obj, err := EndpointSliceToEndpoints(testSlice(tc.annotations, map[string]string{discovery.LabelServiceName: "svc"}))
			if err != nil {
				t.Fatal(err)
			}
			if got := obj.(*Endpoints).LastChangeTriggerTime; got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestMultiClusterEndpointsServiceIndex(t *testing.T) {
	labels := map[string]string{
		discovery.LabelServiceName: "derived-svc",
		mcs.LabelServiceName:       "svc",
		mcs.LabelSourceCluster:     "east",
	}
	obj, err := EndpointSliceToMultiClusterEndpoints(testSlice(nil, labels))
	if err != nil {
		t.Fatal(err)
	}
	e := obj.(*MultiClusterEndpoints)
	if e.ClusterId != "east" {
		t.Errorf("got ClusterId %q, want east", e.ClusterId)
	}
	if e.Index != "svc.ns" || e.ServiceIndex != "derived-svc.ns" {
		t.Errorf("got Index %q, ServiceIndex %q; want svc.ns, derived-svc.ns", e.Index, e.ServiceIndex)
	}
}

func BenchmarkEndpointSliceToMultiClusterEndpoints(b *testing.B) {
	slice := testSlice(nil, map[string]string{
		discovery.LabelServiceName: "derived-svc",
		discovery.LabelManagedBy:   "endpointslice-controller.k8s.io",
		mcs.LabelServiceName:       "svc",
		mcs.LabelSourceCluster:     "east",
		"app.kubernetes.io/name":   "web",
	})
	b.ReportAllocs()
	for b.Loop() {
		// Conversion clears the input, so give it a fresh shallow copy.
		input := *slice
		if _, err := EndpointSliceToMultiClusterEndpoints(&input); err != nil {
			b.Fatal(err)
		}
	}
}

func TestLatencyHandler(t *testing.T) {
	useTestLatencyMetric(t)

	var keys []string
	services := func(key string) []*Service {
		keys = append(keys, key)
		return []*Service{{ClusterIPs: []string{"10.96.0.1"}}}
	}
	var calls int
	h := LatencyHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { calls++ },
		UpdateFunc: func(any, any) { calls++ },
		DeleteFunc: func(any) { calls++ },
	}, services)

	tt := time.Now().UnixNano()
	ep := &Endpoints{Name: "svc-abcde", Namespace: "ns", Index: "svc.ns", LastChangeTriggerTime: tt}
	changed := &Endpoints{Name: "svc-abcde", Namespace: "ns", Index: "svc.ns", LastChangeTriggerTime: tt + 1}
	noTT := &Endpoints{Name: "other-abcde", Namespace: "ns", Index: "other.ns"}
	mc := &MultiClusterEndpoints{Endpoints: Endpoints{Index: "svc.ns", LastChangeTriggerTime: tt}, ServiceIndex: "derived-svc.ns"}

	h.OnAdd(ep, true)       // initial list: changed before CoreDNS started
	h.OnUpdate(ep, ep)      // relist or unrelated edit: same trigger time
	h.OnUpdate(ep, changed) // recorded
	h.OnAdd(noTT, false)
	h.OnUpdate(noTT, noTT)
	h.OnDelete(cache.DeletedFinalStateUnknown{Key: "ns/svc-abcde", Obj: ep})
	h.OnDelete(ep)
	h.OnAdd(mc, false) // recorded

	if calls != 8 {
		t.Errorf("inner handler called %d times, want 8", calls)
	}
	if got := histSampleCount(t, DNSProgrammingLatency, "cluster_ip"); got != 2 {
		t.Errorf("got %d samples, want 2", got)
	}
	if want := []string{"svc.ns", "derived-svc.ns"}; !slices.Equal(keys, want) {
		t.Errorf("looked up services %v, want %v", keys, want)
	}
}
