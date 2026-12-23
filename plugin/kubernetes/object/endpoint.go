package object

import (
	"fmt"
	"maps"
	"net/netip"
	"strings"
	"time"

	"github.com/coredns/coredns/plugin/pkg/log"

	api "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Endpoints is a stripped down api.Endpoints with only the items we need for CoreDNS.
type Endpoints struct {
	// Don't add new fields to this struct without talking to the CoreDNS maintainers.
	Version   string
	Name      string
	Namespace string
	Index     string
	IndexIP   []string
	Subsets   []EndpointSubset
	// Zones maps address IPs to their topology.kubernetes.io/zone,
	// lowercased. Nil unless the kubernetes plugin's `zonal` option
	// selected the zone-retaining transform, so default configurations
	// carry one nil pointer per slice and their addresses stay exactly
	// as slim as before.
	Zones map[string]string
	// LastChangeTriggerTime is the slice's endpoints.kubernetes.io/last-change-trigger-time
	// annotation in Unix nanoseconds, used to record the DNS programming latency.
	// Zero if unset or invalid.
	LastChangeTriggerTime int64

	*Empty
}

// EndpointSubset is a group of addresses with a common set of ports. The
// expanded set of endpoints is the Cartesian product of Addresses x Ports.
type EndpointSubset struct {
	Addresses []EndpointAddress
	Ports     []EndpointPort
}

// EndpointAddress is a tuple that describes single IP address.
type EndpointAddress struct {
	IP            string
	Hostname      string
	NodeName      string
	TargetRefName string
}

// EndpointPort is a tuple that describes a single port.
type EndpointPort struct {
	Port     int32
	Name     string
	Protocol string
}

// EndpointsKey returns a string using for the index.
func EndpointsKey(name, namespace string) string { return name + "." + namespace }

// EndpointSliceToEndpoints converts a *discovery.EndpointSlice to a *Endpoints.
func EndpointSliceToEndpoints(obj meta.Object) (meta.Object, error) {
	return endpointSliceToEndpoints(obj, false /* withZones */)
}

// EndpointSliceToEndpointsWithZones is EndpointSliceToEndpoints, but also
// retains each endpoint's topology zone. Used only when the kubernetes
// plugin's zonal option is enabled, so the default configuration's cache
// stays exactly as slim as before.
func EndpointSliceToEndpointsWithZones(obj meta.Object) (meta.Object, error) {
	return endpointSliceToEndpoints(obj, true /* withZones */)
}

func endpointSliceToEndpoints(obj meta.Object, withZones bool) (meta.Object, error) {
	ends, ok := obj.(*discovery.EndpointSlice)
	if !ok {
		return nil, fmt.Errorf("unexpected object %v", obj)
	}
	e := &Endpoints{
		Version:   ends.GetResourceVersion(),
		Name:      ends.GetName(),
		Namespace: ends.GetNamespace(),
		Index:     EndpointsKey(ends.Labels[discovery.LabelServiceName], ends.GetNamespace()),
		Subsets:   make([]EndpointSubset, 1),

		LastChangeTriggerTime: lastChangeTriggerTime(ends),
	}

	if len(ends.Ports) == 0 {
		// Add sentinel if there are no ports.
		e.Subsets[0].Ports = []EndpointPort{{Port: -1}}
	} else {
		e.Subsets[0].Ports = make([]EndpointPort, len(ends.Ports))
		for k, p := range ends.Ports {
			port := int32(-1)
			name := ""
			protocol := ""
			if p.Port != nil {
				port = *p.Port
			}
			if p.Name != nil {
				name = *p.Name
			}
			if p.Protocol != nil {
				protocol = string(*p.Protocol)
			}
			ep := EndpointPort{Port: port, Name: name, Protocol: protocol}
			e.Subsets[0].Ports[k] = ep
		}
	}

	// The Kubernetes DNS specification defines endpoint records for IP
	// addresses only. Other address types carry data that must not be treated
	// as an address record. In particular, treating an FQDN address as record
	// data turns it into a CNAME that CoreDNS chases through its plugin chain.
	// Keep the object so the Service still exists, but publish no addresses.
	switch ends.AddressType {
	case discovery.AddressTypeIPv4, discovery.AddressTypeIPv6:
	default:
		*ends = discovery.EndpointSlice{}
		return e, nil
	}

	// Size Addresses and IndexIP for every ready address up front. Grown by
	// append, their spare capacity would stay in the cache for the slice's
	// lifetime.
	n := 0
	for _, end := range ends.Endpoints {
		if endpointsliceReady(end.Conditions.Ready) {
			n += len(end.Addresses)
		}
	}
	if n > 0 {
		e.Subsets[0].Addresses = make([]EndpointAddress, 0, n)
		e.IndexIP = make([]string, 0, n)
	}

	for _, end := range ends.Endpoints {
		if !endpointsliceReady(end.Conditions.Ready) {
			continue
		}
		for _, a := range end.Addresses {
			// The API server validates each address against the slice's address
			// type. Retain the check here for non-conforming API implementations.
			ip, err := netip.ParseAddr(a)
			if err != nil {
				continue
			}
			if ends.AddressType == discovery.AddressTypeIPv4 && !ip.Is4() {
				continue
			}
			if ends.AddressType == discovery.AddressTypeIPv6 && !ip.Is6() {
				continue
			}
			ea := EndpointAddress{IP: a}
			if end.Hostname != nil {
				ea.Hostname = *end.Hostname
			}
			if withZones && end.Zone != nil {
				if e.Zones == nil {
					e.Zones = make(map[string]string)
				}
				// Lowercased once here: qnames arrive case-folded, so
				// lookups compare without folding per query.
				e.Zones[a] = strings.ToLower(*end.Zone)
			}
			// ignore pod names that are too long to be a valid label
			if end.TargetRef != nil && len(end.TargetRef.Name) < 64 {
				ea.TargetRefName = end.TargetRef.Name
			}
			if end.NodeName != nil {
				ea.NodeName = *end.NodeName
			}
			e.Subsets[0].Addresses = append(e.Subsets[0].Addresses, ea)
			e.IndexIP = append(e.IndexIP, a)
		}
	}

	*ends = discovery.EndpointSlice{}

	return e, nil
}

// lastChangeTriggerTime returns the time in o's endpoints.kubernetes.io/last-change-trigger-time
// annotation in Unix nanoseconds, or zero if it is unset or invalid.
func lastChangeTriggerTime(o meta.Object) int64 {
	stringVal, ok := o.GetAnnotations()[api.EndpointsLastChangeTriggerTime]
	if !ok {
		return 0
	}
	tt, err := time.Parse(time.RFC3339Nano, stringVal)
	if err != nil {
		log.Warningf("DnsProgrammingLatency cannot be calculated for Endpoints '%s/%s'; invalid %q annotation RFC3339 value of %q",
			o.GetNamespace(), o.GetName(), api.EndpointsLastChangeTriggerTime, stringVal)
		return 0
	}
	// UnixNano is undefined outside 1678-2262, which includes the zero time.
	n := tt.UnixNano()
	if !time.Unix(0, n).Equal(tt) {
		return 0
	}
	return n
}

func endpointsliceReady(ready *bool) bool {
	// Per API docs: a nil value indicates an unknown state. In most cases consumers
	// should interpret this unknown state as ready.
	if ready == nil {
		return true
	}
	return *ready
}

// CopyWithoutSubsets copies e, without the subsets.
func (e *Endpoints) CopyWithoutSubsets() *Endpoints {
	e1 := &Endpoints{
		Version:   e.Version,
		Name:      e.Name,
		Namespace: e.Namespace,
		Index:     e.Index,
		IndexIP:   make([]string, len(e.IndexIP)),
	}
	copy(e1.IndexIP, e.IndexIP)
	return e1
}

var _ runtime.Object = &Endpoints{}

// DeepCopyObject implements the ObjectKind interface.
func (e *Endpoints) DeepCopyObject() runtime.Object {
	e1 := &Endpoints{
		Version:   e.Version,
		Name:      e.Name,
		Namespace: e.Namespace,
		Index:     e.Index,
		IndexIP:   make([]string, len(e.IndexIP)),
		Subsets:   make([]EndpointSubset, len(e.Subsets)),

		LastChangeTriggerTime: e.LastChangeTriggerTime,
	}
	copy(e1.IndexIP, e.IndexIP)
	if e.Zones != nil {
		e1.Zones = maps.Clone(e.Zones)
	}

	for i, eps := range e.Subsets {
		sub := EndpointSubset{
			Addresses: make([]EndpointAddress, len(eps.Addresses)),
			Ports:     make([]EndpointPort, len(eps.Ports)),
		}
		for j, a := range eps.Addresses {
			ea := EndpointAddress{IP: a.IP, Hostname: a.Hostname, NodeName: a.NodeName, TargetRefName: a.TargetRefName}
			sub.Addresses[j] = ea
		}
		for k, p := range eps.Ports {
			ep := EndpointPort{Port: p.Port, Name: p.Name, Protocol: p.Protocol}
			sub.Ports[k] = ep
		}
		e1.Subsets[i] = sub
	}
	return e1
}

// GetNamespace implements the metav1.Object interface.
func (e *Endpoints) GetNamespace() string { return e.Namespace }

// SetNamespace implements the metav1.Object interface.
func (e *Endpoints) SetNamespace(_namespace string) {}

// GetName implements the metav1.Object interface.
func (e *Endpoints) GetName() string { return e.Name }

// SetName implements the metav1.Object interface.
func (e *Endpoints) SetName(_name string) {}

// GetResourceVersion implements the metav1.Object interface.
func (e *Endpoints) GetResourceVersion() string { return e.Version }

// SetResourceVersion implements the metav1.Object interface.
func (e *Endpoints) SetResourceVersion(_version string) {}
