package object

import (
	"fmt"
	"maps"
	"slices"

	api "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Pod is a stripped down api.Pod with only the items we need for CoreDNS.
type Pod struct {
	// Don't add new fields to this struct without talking to the CoreDNS maintainers.
	Version   string
	PodIPs    []string
	Name      string
	Namespace string
	Labels    map[string]string
	// Terminating is set once the pod has a deletion timestamp. The pod keeps
	// its IPs until it is deleted, but a newer pod may already hold them.
	Terminating bool
	// HostNetwork is set for pods in the node's network namespace. They all
	// hold the node's IP, so sharing it does not mean the IP was reused.
	HostNetwork bool

	*Empty
}

// ToPod converts an api.Pod to a *Pod.
func ToPod(obj meta.Object) (meta.Object, error) {
	apiPod, ok := obj.(*api.Pod)
	if !ok {
		return nil, fmt.Errorf("unexpected object %v", obj)
	}
	var podIPs []string
	// The pod watch already filters out terminal pods, but a completed pod's
	// IPs may be reused by a newer pod, so never index them if one gets here.
	if apiPod.Status.Phase != api.PodSucceeded && apiPod.Status.Phase != api.PodFailed {
		podIPs = make([]string, len(apiPod.Status.PodIPs))
		for i, pip := range apiPod.Status.PodIPs {
			podIPs[i] = pip.IP
		}
	}
	pod := &Pod{
		Version:     apiPod.GetResourceVersion(),
		PodIPs:      podIPs,
		Namespace:   apiPod.GetNamespace(),
		Name:        apiPod.GetName(),
		Labels:      apiPod.GetLabels(),
		Terminating: !apiPod.DeletionTimestamp.IsZero(),
		HostNetwork: apiPod.Spec.HostNetwork,
	}

	*apiPod = api.Pod{}

	return pod, nil
}

var _ runtime.Object = &Pod{}

// DeepCopyObject implements the ObjectKind interface.
func (p *Pod) DeepCopyObject() runtime.Object {
	p1 := &Pod{
		Version:   p.Version,
		PodIPs:    slices.Clone(p.PodIPs),
		Namespace: p.Namespace,
		Name:      p.Name,
		// maps.Clone returns nil for a nil map, so an unlabelled pod stays unlabelled.
		Labels:      maps.Clone(p.Labels),
		Terminating: p.Terminating,
		HostNetwork: p.HostNetwork,
	}
	return p1
}

// GetNamespace implements the metav1.Object interface.
func (p *Pod) GetNamespace() string { return p.Namespace }

// SetNamespace implements the metav1.Object interface.
func (p *Pod) SetNamespace(_namespace string) {}

// GetName implements the metav1.Object interface.
func (p *Pod) GetName() string { return p.Name }

// SetName implements the metav1.Object interface.
func (p *Pod) SetName(_name string) {}

// GetResourceVersion implements the metav1.Object interface.
func (p *Pod) GetResourceVersion() string { return p.Version }

// SetResourceVersion implements the metav1.Object interface.
func (p *Pod) SetResourceVersion(_version string) {}
