package kubernetes

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/coredns/coredns/plugin/etcd/msg"
	"github.com/coredns/coredns/plugin/kubernetes/object"
	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
	api "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	mcsClientsetFake "sigs.k8s.io/mcs-api/pkg/client/clientset/versioned/fake"
)

var extCases = []struct {
	Qname string
	Qtype uint16
	Msg   []msg.Service
	Rcode int
}{
	{
		Qname: "svc1.testns.example.org.", Rcode: dns.RcodeSuccess,
		Msg: []msg.Service{
			{Host: "1.2.3.4", Port: 80, TTL: 5, Key: "/c/org/example/testns/svc1"},
		},
	},
	{
		Qname: "svc6.testns.example.org.", Rcode: dns.RcodeSuccess,
		Msg: []msg.Service{
			{Host: "1:2::5", Port: 80, TTL: 5, Key: "/c/org/example/testns/svc6"},
		},
	},
	{
		Qname: "_http._tcp.svc1.testns.example.com.", Rcode: dns.RcodeSuccess,
		Msg: []msg.Service{
			{Host: "1.2.3.4", Port: 80, TTL: 5, Key: "/c/org/example/testns/svc1"},
		},
	},
	{
		Qname: "svc0.testns.example.com.", Rcode: dns.RcodeNameError,
	},
	{
		Qname: "svc0.svc-nons.example.com.", Rcode: dns.RcodeNameError,
	},
	{
		Qname: "svc-headless.testns.example.com.", Rcode: dns.RcodeSuccess,
		Msg: []msg.Service{
			{Host: "1.2.3.4", Port: 80, TTL: 5, Weight: 50, Key: "/c/org/example/testns/svc-headless/endpoint-svc-0"},
			{Host: "1.2.3.5", Port: 80, TTL: 5, Weight: 50, Key: "/c/org/example/testns/svc-headless/endpoint-svc-1"},
		},
	},
	{
		Qname: "endpoint-svc-0.svc-headless.testns.example.com.", Rcode: dns.RcodeSuccess,
		Msg: []msg.Service{
			{Host: "1.2.3.4", Port: 80, TTL: 5, Weight: 100, Key: "/c/org/example/testns/svc-headless/endpoint-svc-0"},
		},
	},
	{
		Qname: "endpoint-1.svc-nons.testns.example.com.", Rcode: dns.RcodeNameError,
	},
}

func TestExternal(t *testing.T) {
	k := New([]string{"cluster.local."})
	k.APIConn = &external{}
	k.Next = test.NextHandler(dns.RcodeSuccess, nil)
	k.Namespaces = map[string]struct{}{"testns": {}}

	for i, tc := range extCases {
		state := testRequest(tc.Qname)

		svc, rcode := k.External(state, true)

		if x := tc.Rcode; x != rcode {
			t.Errorf("Test %d, expected rcode %d, got %d", i, x, rcode)
		}

		if len(svc) != len(tc.Msg) {
			t.Errorf("Test %d, expected %d for messages, got %d", i, len(tc.Msg), len(svc))
		}

		for j, s := range svc {
			if x := tc.Msg[j].Key; x != s.Key {
				t.Errorf("Test %d, expected key %s, got %s", i, x, s.Key)
			}
		}
	}
}

func TestExternalServicesNamespaceFilter(t *testing.T) {
	k := New([]string{"cluster.local."})
	k.APIConn = &external{}
	k.Namespaces = map[string]struct{}{"otherns": {}}

	services, headless := k.ExternalServices("example.org.", true)
	if len(services) != 0 {
		t.Errorf("Expected no services, got %d", len(services))
	}
	if len(headless) != 0 {
		t.Errorf("Expected no headless services, got %d", len(headless))
	}
}

type external struct{}

func (external) HasSynced() bool                                  { return true }
func (external) Run()                                             {}
func (external) Stop() error                                      { return nil }
func (external) EpIndexReverse(string) []*object.Endpoints        { return nil }
func (external) SvcIndexReverse(string) []*object.Service         { return nil }
func (external) SvcExtIndexReverse(string) []*object.Service      { return nil }
func (external) SvcImportIndex(string) []*object.ServiceImport    { return nil }
func (external) ServiceImportList() []*object.ServiceImport       { return nil }
func (external) McEpIndex(string) []*object.MultiClusterEndpoints { return nil }
func (external) Modified(ModifiedMode) int64                      { return 0 }
func (external) EpIndex(s string) []*object.Endpoints {
	return epIndexExternal[s]
}

func (external) EndpointsList() []*object.Endpoints {
	eps := make([]*object.Endpoints, 0, len(epIndexExternal))
	for _, ep := range epIndexExternal {
		eps = append(eps, ep...)
	}
	return eps
}
func (external) GetNodeByName(_ctx context.Context, _name string) (*api.Node, error) { return nil, nil }
func (external) SvcIndex(s string) []*object.Service                                 { return svcIndexExternal[s] }
func (external) PodIndex(string) []*object.Pod                                       { return nil }

func (external) GetNamespaceByName(name string) (*object.Namespace, error) {
	return &object.Namespace{
		Name: name,
	}, nil
}

var epIndexExternal = map[string][]*object.Endpoints{
	"svc-headless.testns": {
		{
			Name:      "svc-headless",
			Namespace: "testns",
			Index:     "svc-headless.testns",
			Subsets: []object.EndpointSubset{
				{
					Ports: []object.EndpointPort{
						{
							Port:     80,
							Name:     "http",
							Protocol: "TCP",
						},
					},
					Addresses: []object.EndpointAddress{
						{
							IP:            "1.2.3.4",
							Hostname:      "endpoint-svc-0",
							NodeName:      "test-node",
							TargetRefName: "endpoint-svc-0",
						},
						{
							IP:            "1.2.3.5",
							Hostname:      "endpoint-svc-1",
							NodeName:      "test-node",
							TargetRefName: "endpoint-svc-1",
						},
					},
				},
			},
		},
	},
}

var svcIndexExternal = map[string][]*object.Service{
	"svc1.testns": {
		{
			Name:        "svc1",
			Namespace:   "testns",
			Type:        api.ServiceTypeClusterIP,
			ClusterIPs:  []string{"10.0.0.1"},
			ExternalIPs: []string{"1.2.3.4"},
			Ports:       []api.ServicePort{{Name: "http", Protocol: "tcp", Port: 80}},
		},
	},
	"svc6.testns": {
		{
			Name:        "svc6",
			Namespace:   "testns",
			Type:        api.ServiceTypeClusterIP,
			ClusterIPs:  []string{"10.0.0.3"},
			ExternalIPs: []string{"1:2::5"},
			Ports:       []api.ServicePort{{Name: "http", Protocol: "tcp", Port: 80}},
		},
	},
	"svc-headless.testns": {
		{
			Name:       "svc-headless",
			Namespace:  "testns",
			Type:       api.ServiceTypeClusterIP,
			ClusterIPs: []string{api.ClusterIPNone},
			Ports:      []api.ServicePort{{Name: "http", Protocol: "tcp", Port: 80}},
		},
	},
}

func (external) ServiceList() []*object.Service {
	svcs := make([]*object.Service, 0, len(svcIndexExternal))
	for _, svc := range svcIndexExternal {
		svcs = append(svcs, svc...)
	}
	return svcs
}

func testRequest(name string) request.Request {
	m := new(dns.Msg).SetQuestion(name, dns.TypeA)
	return request.Request{W: &test.ResponseWriter{}, Req: m, Zone: "example.org."}
}

func TestExternalSerialNamespaceMembership(t *testing.T) {
	const staleSerial = int64(100)

	// waitSerialAbove waits until the external serial exceeds min and returns it.
	waitSerialAbove := func(t *testing.T, c *dnsControl, min int64, action string) int64 {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if s := c.Modified(ModifiedExternal); s > min {
				return s
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("external serial not updated after namespace %s", action)
		return 0
	}

	setup := func(t *testing.T) (*dnsControl, kubernetes.Interface) {
		t.Helper()
		client := fake.NewClientset()
		c := newdnsController(context.Background(), client, mcsClientsetFake.NewSimpleClientset().MulticlusterV1alpha1(), dnsControlOpts{
			zones: []string{"cluster.local."},
		})
		go c.Run()
		t.Cleanup(func() { c.Stop() })
		for !c.HasSynced() {
			time.Sleep(time.Millisecond)
		}
		return c, client
	}
	ns := &api.Namespace{ObjectMeta: meta.ObjectMeta{Name: "testns"}}

	t.Run("namespace enters selector", func(t *testing.T) {
		c, client := setup(t)
		c.extModified.Store(staleSerial)
		if _, err := client.CoreV1().Namespaces().Create(context.Background(), ns, meta.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		waitSerialAbove(t, c, staleSerial, "added")
	})

	t.Run("namespace leaves selector", func(t *testing.T) {
		c, client := setup(t)
		if _, err := client.CoreV1().Namespaces().Create(context.Background(), ns, meta.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		// Wait for the add callback to finish so it cannot satisfy the delete wait.
		waitSerialAbove(t, c, 0, "added")
		c.extModified.Store(staleSerial)
		if err := client.CoreV1().Namespaces().Delete(context.Background(), ns.Name, meta.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		waitSerialAbove(t, c, staleSerial, "deleted")
	})

	t.Run("successive changes get distinct serials", func(t *testing.T) {
		c, client := setup(t)
		if _, err := client.CoreV1().Namespaces().Create(context.Background(), ns, meta.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		added := waitSerialAbove(t, c, 0, "added")
		if err := client.CoreV1().Namespaces().Delete(context.Background(), ns.Name, meta.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		waitSerialAbove(t, c, added, "deleted")
	})
	t.Run("burst of changes does not run ahead of the clock", func(t *testing.T) {
		c, client := setup(t)
		for i := range 16 {
			n := &api.Namespace{ObjectMeta: meta.ObjectMeta{Name: fmt.Sprintf("burst-%d", i)}}
			if _, err := client.CoreV1().Namespaces().Create(context.Background(), n, meta.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			if err := client.CoreV1().Namespaces().Delete(context.Background(), n.Name, meta.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		// Let the informer deliver the events, then check the bound.
		time.Sleep(200 * time.Millisecond)
		if got, now := c.Modified(ModifiedExternal), time.Now().Unix(); got > now {
			t.Errorf("external serial %d is ahead of the clock %d", got, now)
		}
		// A coalesced change must be published on a later tick without another event.
		c.extMu.Lock()
		pending, before := c.extPending, c.extModified.Load()
		c.extMu.Unlock()
		if pending {
			waitSerialAbove(t, c, before, "burst (pending bump)")
		}
	})
}
