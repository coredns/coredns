package object

import (
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	mcs "sigs.k8s.io/mcs-api/pkg/apis/v1alpha1"
)

// MultiClusterEndpoints is a stripped down api.Endpoints with only the items we need for CoreDNS.
type MultiClusterEndpoints struct {
	Endpoints
	ClusterId string
	// ServiceIndex is the key of the local Service the slice belongs to (its
	// kubernetes.io/service-name label), used to record the DNS programming
	// latency. Index holds the multicluster service key instead.
	ServiceIndex string
	*Empty
}

// MultiClusterEndpointsKey returns a string using for the index.
func MultiClusterEndpointsKey(name, namespace string) string { return name + "." + namespace }

// EndpointSliceToMultiClusterEndpoints converts a *discovery.EndpointSlice to a *Endpoints.
func EndpointSliceToMultiClusterEndpoints(obj meta.Object) (meta.Object, error) {
	// EndpointSliceToEndpoints clears the input slice. Save the two labels we need first.
	labels := obj.GetLabels()
	clusterID, serviceName := labels[mcs.LabelSourceCluster], labels[mcs.LabelServiceName]
	ends, err := EndpointSliceToEndpoints(obj)
	if err != nil {
		return nil, err
	}
	e := &MultiClusterEndpoints{
		Endpoints: *ends.(*Endpoints),
		ClusterId: clusterID,
	}
	e.ServiceIndex = e.Index
	e.Index = MultiClusterEndpointsKey(serviceName, ends.GetNamespace())

	return e, nil
}

var _ runtime.Object = &Endpoints{}

// DeepCopyObject implements the ObjectKind interface.
func (e *MultiClusterEndpoints) DeepCopyObject() runtime.Object {
	e1 := &MultiClusterEndpoints{
		ClusterId:    e.ClusterId,
		ServiceIndex: e.ServiceIndex,
		Endpoints:    *e.Endpoints.DeepCopyObject().(*Endpoints),
	}
	return e1
}

// GetNamespace implements the metav1.Object interface.
func (e *MultiClusterEndpoints) GetNamespace() string { return e.Endpoints.GetNamespace() }

// SetNamespace implements the metav1.Object interface.
func (e *MultiClusterEndpoints) SetNamespace(_namespace string) {}

// GetName implements the metav1.Object interface.
func (e *MultiClusterEndpoints) GetName() string { return e.Endpoints.GetName() }

// SetName implements the metav1.Object interface.
func (e *MultiClusterEndpoints) SetName(_name string) {}

// GetResourceVersion implements the metav1.Object interface.
func (e *MultiClusterEndpoints) GetResourceVersion() string { return e.Endpoints.GetResourceVersion() }

// SetResourceVersion implements the metav1.Object interface.
func (e *MultiClusterEndpoints) SetResourceVersion(_version string) {}
