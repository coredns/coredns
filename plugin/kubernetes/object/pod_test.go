package object

import (
	"slices"
	"testing"
	"time"

	api "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestToPod(t *testing.T) {
	tests := []struct {
		name              string
		deletionTimestamp *meta.Time
		hostNetwork       bool
		wantTerminating   bool
	}{
		{"running", nil, false, false},
		{"zero deletion timestamp", &meta.Time{}, false, false},
		{"terminating", &meta.Time{Time: time.Now()}, false, true},
		{"host network", nil, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			obj, err := ToPod(&api.Pod{
				ObjectMeta: meta.ObjectMeta{Name: "pod", Namespace: "ns", DeletionTimestamp: tc.deletionTimestamp},
				Spec:       api.PodSpec{HostNetwork: tc.hostNetwork},
				Status:     api.PodStatus{PodIPs: []api.PodIP{{IP: "10.0.0.1"}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			p := obj.(*Pod)
			if p.Terminating != tc.wantTerminating {
				t.Errorf("got Terminating %v, want %v", p.Terminating, tc.wantTerminating)
			}
			if p.HostNetwork != tc.hostNetwork {
				t.Errorf("got HostNetwork %v, want %v", p.HostNetwork, tc.hostNetwork)
			}
			// A terminating pod keeps its IPs until it is deleted.
			if !slices.Equal(p.PodIPs, []string{"10.0.0.1"}) {
				t.Errorf("got PodIPs %v, want [10.0.0.1]", p.PodIPs)
			}
		})
	}
}

func TestToPodTerminalPhaseDropsIPs(t *testing.T) {
	tests := []struct {
		phase   api.PodPhase
		wantIPs int
	}{
		{api.PodPending, 1},
		{api.PodRunning, 1},
		{api.PodSucceeded, 0},
		{api.PodFailed, 0},
	}
	for _, tc := range tests {
		t.Run(string(tc.phase), func(t *testing.T) {
			apiPod := &api.Pod{
				ObjectMeta: meta.ObjectMeta{Name: "pod", Namespace: "ns"},
				Status: api.PodStatus{
					Phase:  tc.phase,
					PodIPs: []api.PodIP{{IP: "10.0.0.1"}},
				},
			}
			obj, err := ToPod(apiPod)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if pod := obj.(*Pod); len(pod.PodIPs) != tc.wantIPs {
				t.Errorf("expected %d pod IPs, got %v", tc.wantIPs, pod.PodIPs)
			}
		})
	}
}
