package kubernetes

import (
	"slices"
	"strings"
	"testing"

	"github.com/coredns/coredns/plugin/kubernetes/object"

	"k8s.io/client-go/tools/cache"
)

// podsConnector serves PodIndex from the real pod IP index over pods.
type podsConnector struct {
	mockAPIConnector
	dns *dnsControl
}

func newPodsConnector(t *testing.T, pods ...*object.Pod) *podsConnector {
	t.Helper()
	idx := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{podIPIndex: podIPIndexFunc})
	for _, p := range pods {
		if err := idx.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	return &podsConnector{dns: &dnsControl{podLister: idx}}
}

func (c *podsConnector) PodIndex(ip string) []*object.Pod { return c.dns.PodIndex(ip) }

// TestTerminatingPodLookups checks that a terminating pod still answers for
// its IP unless a running pod holds it too, that a terminating hostNetwork
// pod keeps answering for its node's IP, and that podWithIP finds no client
// pod for a node's IP or when more than one pod can be the sender.
func TestTerminatingPodLookups(t *testing.T) {
	draining := &object.Pod{Name: "draining", Namespace: "ns1", PodIPs: []string{"10.0.0.1"}, Terminating: true}
	stale := &object.Pod{Name: "stale", Namespace: "ns1", PodIPs: []string{"10.0.0.2"}, Terminating: true}
	reuser := &object.Pod{Name: "reuser", Namespace: "ns2", PodIPs: []string{"10.0.0.2"}}
	hostDraining := &object.Pod{Name: "host-draining", Namespace: "ns1", PodIPs: []string{"192.168.0.1"}, Terminating: true, HostNetwork: true}
	hostRunning := &object.Pod{Name: "host-running", Namespace: "ns2", PodIPs: []string{"192.168.0.1"}, HostNetwork: true}
	hostAgent := &object.Pod{Name: "host-agent", Namespace: "ns1", PodIPs: []string{"192.168.0.2"}, HostNetwork: true}
	hostProxy := &object.Pod{Name: "host-proxy", Namespace: "ns2", PodIPs: []string{"192.168.0.2"}, HostNetwork: true}
	hostOnly := &object.Pod{Name: "host-only", Namespace: "ns1", PodIPs: []string{"192.168.0.3"}, HostNetwork: true}
	staleA := &object.Pod{Name: "stale-a", Namespace: "ns1", PodIPs: []string{"10.0.0.3"}, Terminating: true}
	staleB := &object.Pod{Name: "stale-b", Namespace: "ns2", PodIPs: []string{"10.0.0.3"}, Terminating: true}
	k := &Kubernetes{
		podMode: podModeVerified,
		APIConn: newPodsConnector(t, draining, stale, reuser, hostDraining, hostRunning, hostAgent, hostProxy, hostOnly, staleA, staleB),
	}

	tests := []struct {
		ip        string
		wantPod   *object.Pod
		namespace string
		wantFound bool
	}{
		// Only a terminating pod holds the IP: it answers during graceful shutdown.
		{"10.0.0.1", draining, "ns1", true},
		// The IP was reused: the terminating pod no longer answers for it.
		{"10.0.0.2", reuser, "ns1", false},
		{"10.0.0.2", reuser, "ns2", true},
		// A draining hostNetwork pod keeps answering for its node's IP. It
		// may still send queries too, so podWithIP doesn't pick the running pod.
		{"192.168.0.1", nil, "ns1", true},
		{"192.168.0.1", nil, "ns2", true},
		// Several hostNetwork pods run on the node: the query may come from any
		// of them or from the node itself, so podWithIP finds no client pod.
		// Each pod still answers for the IP in its namespace.
		{"192.168.0.2", nil, "ns1", true},
		{"192.168.0.2", nil, "ns2", true},
		{"192.168.0.2", nil, "ns3", false},
		// A single hostNetwork pod still shares the IP with the node itself.
		{"192.168.0.3", nil, "ns1", true},
		{"192.168.0.3", nil, "ns2", false},
		// Only terminating pods hold the IP, and there are two of them.
		{"10.0.0.3", nil, "ns1", true},
		{"10.0.0.3", nil, "ns2", true},
	}
	for _, tc := range tests {
		t.Run(tc.ip+"/"+tc.namespace, func(t *testing.T) {
			if got := k.podWithIP(tc.ip); got != tc.wantPod {
				t.Errorf("podWithIP(%s) = %v, want %v", tc.ip, got, tc.wantPod)
			}
			r := recordRequest{service: strings.ReplaceAll(tc.ip, ".", "-"), namespace: tc.namespace, podOrSvc: Pod}
			pods, err := k.findPods(r, "cluster.local.")
			if found := err == nil && len(pods) > 0; found != tc.wantFound {
				t.Errorf("findPods(%s in %s): found %v (%v), want %v", tc.ip, tc.namespace, found, err, tc.wantFound)
			}
		})
	}
}

func TestIPOwners(t *testing.T) {
	running := &object.Pod{Name: "running"}
	terminating := &object.Pod{Name: "terminating", Terminating: true}
	hostRunning := &object.Pod{Name: "host-running", HostNetwork: true}
	hostTerminating := &object.Pod{Name: "host-terminating", Terminating: true, HostNetwork: true}
	tests := []struct {
		name string
		ps   []*object.Pod
		want []*object.Pod
	}{
		{"none", nil, nil},
		{"running", []*object.Pod{running}, []*object.Pod{running}},
		{"only terminating", []*object.Pod{terminating}, []*object.Pod{terminating}},
		{"reused", []*object.Pod{terminating, running}, []*object.Pod{running}},
		{"all terminating", []*object.Pod{hostTerminating, terminating}, []*object.Pod{hostTerminating, terminating}},
		{"node IP", []*object.Pod{hostTerminating, hostRunning}, []*object.Pod{hostTerminating, hostRunning}},
		{"node IP held by a stale pod", []*object.Pod{hostTerminating, terminating, hostRunning}, []*object.Pod{hostTerminating, hostRunning}},
		{"node IP reused by a pod", []*object.Pod{hostTerminating, running}, []*object.Pod{running}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ipOwners(tc.ps); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
