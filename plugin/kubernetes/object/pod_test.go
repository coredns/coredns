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
		wantTerminating   bool
	}{
		{"running", nil, false},
		{"zero deletion timestamp", &meta.Time{}, false},
		{"terminating", &meta.Time{Time: time.Now()}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			obj, err := ToPod(&api.Pod{
				ObjectMeta: meta.ObjectMeta{Name: "pod", Namespace: "ns", DeletionTimestamp: tc.deletionTimestamp},
				Status:     api.PodStatus{PodIPs: []api.PodIP{{IP: "10.0.0.1"}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			p := obj.(*Pod)
			if p.Terminating != tc.wantTerminating {
				t.Errorf("got Terminating %v, want %v", p.Terminating, tc.wantTerminating)
			}
			// A terminating pod keeps its IPs until it is deleted.
			if !slices.Equal(p.PodIPs, []string{"10.0.0.1"}) {
				t.Errorf("got PodIPs %v, want [10.0.0.1]", p.PodIPs)
			}
		})
	}
}
