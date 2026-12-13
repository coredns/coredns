package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coredns/coredns/plugin/kubernetes/object"

	api "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/cache"
)

// BenchmarkInformerInitialSync measures the heap held by an informer from
// object.NewIndexerInformer while it runs its initial WatchList sync, and
// after the sync completes.
//
// The fake ListerWatcher streams N protobuf-decoded objects, as an API server
// would for a WatchList request, and then the "initial-events-end" bookmark.
// Just before that bookmark, every object is in the reflector's temporary
// store; the benchmark forces a GC there and records the live heap as peak-B.
// If the conversion ran after the store, rather than as the informer's
// transform, peak-B would hold every full API object. ns/op includes three
// forced GCs.
//
// Run with:
//
//	go test -run '^$' -bench BenchmarkInformerInitialSync -benchtime 5x ./plugin/kubernetes/
func BenchmarkInformerInitialSync(b *testing.B) {
	kinds := []struct {
		name     string
		n        int
		objType  k8sruntime.Object
		template k8sruntime.Object
		rename   func(obj k8sruntime.Object, i int)
		convert  object.ToFunc
		indexers cache.Indexers
	}{
		{
			name: "Pod", n: 10000, objType: &api.Pod{}, template: benchPod(),
			rename: func(obj k8sruntime.Object, i int) {
				p := obj.(*api.Pod)
				p.Name = fmt.Sprintf("web-7d9f8b6c5d-%05d", i)
				ip := benchIP(i)
				p.Status.PodIP, p.Status.PodIPs = ip, []api.PodIP{{IP: ip}}
			},
			convert:  object.ToPod,
			indexers: cache.Indexers{podIPIndex: podIPIndexFunc},
		},
		{
			name: "Service", n: 5000, objType: &api.Service{}, template: benchService(),
			rename: func(obj k8sruntime.Object, i int) {
				s := obj.(*api.Service)
				s.Name = fmt.Sprintf("svc-%05d", i)
				ip := benchIP(i)
				s.Spec.ClusterIP, s.Spec.ClusterIPs = ip, []string{ip}
			},
			convert:  object.ToService,
			indexers: cache.Indexers{svcNameNamespaceIndex: svcNameNamespaceIndexFunc, svcIPIndex: svcIPIndexFunc, svcExtIPIndex: svcExtIPIndexFunc},
		},
		{
			name: "EndpointSlice", n: 5000, objType: &discovery.EndpointSlice{}, template: benchEndpointSlice(),
			rename: func(obj k8sruntime.Object, i int) {
				e := obj.(*discovery.EndpointSlice)
				e.Name = fmt.Sprintf("svc-%05d-x7k2p", i)
				e.Labels[discovery.LabelServiceName] = fmt.Sprintf("svc-%05d", i)
				for j := range e.Endpoints {
					e.Endpoints[j].Addresses = []string{benchIP(i*len(e.Endpoints) + j)}
				}
			},
			convert:  object.EndpointSliceToEndpoints,
			indexers: cache.Indexers{epNameNamespaceIndex: epNameNamespaceIndexFunc, epIPIndex: epIPIndexFunc},
		},
	}

	for _, k := range kinds {
		data := benchEncode(b, k.template)
		b.Run(k.name, func(b *testing.B) {
			var peak, steady int64
			for b.Loop() {
				base := liveHeap()
				var peakAt int64
				lw, listCalled := benchListWatch(b, k.n, data, k.objType, k.rename, func() { peakAt = liveHeap() })
				idx, ctrl := object.NewIndexerInformer(lw, k.objType, cache.ResourceEventHandlerFuncs{}, k.indexers, object.DefaultProcessor(k.convert))

				stop, done := make(chan struct{}), make(chan struct{})
				go func() { ctrl.Run(stop); close(done) }()
				select {
				case <-ctrl.HasSyncedChecker().Done():
				case <-time.After(time.Minute):
					close(stop)
					b.Fatalf("informer did not sync; List called: %v", listCalled.Load())
				}
				steadyAt := liveHeap()
				close(stop)
				<-done

				if listCalled.Load() {
					b.Fatal("informer fell back to List; WatchList path not exercised")
				}
				if got := len(idx.ListKeys()); got != k.n {
					b.Fatalf("cache holds %d objects, want %d", got, k.n)
				}
				runtime.KeepAlive(idx)
				peak += peakAt - base
				steady += steadyAt - base
			}
			b.ReportMetric(float64(peak)/float64(b.N), "peak-B")
			b.ReportMetric(float64(peak)/float64(b.N)/float64(k.n), "peak-B/obj")
			b.ReportMetric(float64(steady)/float64(b.N)/float64(k.n), "steady-B/obj")
		})
	}
}

func liveHeap() int64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return int64(ms.HeapAlloc)
}

// benchListWatch returns a ListerWatcher that serves the first watch as a
// WatchList stream of n objects decoded from data. loaded runs once all n
// objects are in the reflector's store, before the initial-events-end bookmark.
func benchListWatch(b *testing.B, n int, data []byte, objType k8sruntime.Object, rename func(k8sruntime.Object, int), loaded func()) (cache.ListerWatcher, *atomic.Bool) {
	b.Helper()
	listCalled := &atomic.Bool{}
	watched := &atomic.Bool{}
	decoder := scheme.Codecs.UniversalDeserializer()
	bookmark := func(end bool) k8sruntime.Object {
		obj := objType.DeepCopyObject()
		m := obj.(meta.Object)
		m.SetResourceVersion("1")
		if end {
			m.SetAnnotations(map[string]string{meta.InitialEventsAnnotationKey: "true"})
		}
		return obj
	}
	return &cache.ListWatch{
		ListWithContextFunc: func(context.Context, meta.ListOptions) (k8sruntime.Object, error) {
			listCalled.Store(true)
			return nil, errors.New("list not expected")
		},
		WatchFuncWithContext: func(_ context.Context, opts meta.ListOptions) (watch.Interface, error) {
			w := watch.NewFake()
			if watched.Swap(true) || opts.SendInitialEvents == nil || !*opts.SendInitialEvents {
				return w, nil // later watches stay idle
			}
			go func() {
				for i := range n {
					obj, _, err := decoder.Decode(data, nil, nil)
					if err != nil {
						b.Error(err)
						return
					}
					rename(obj, i)
					w.Add(obj)
				}
				// The channel is unbuffered: once this bookmark is received,
				// every Added event before it has been stored.
				w.Action(watch.Bookmark, bookmark(false))
				loaded()
				w.Action(watch.Bookmark, bookmark(true))
			}()
			return w, nil
		},
	}, listCalled
}

func benchEncode(b *testing.B, obj k8sruntime.Object) []byte {
	b.Helper()
	info, ok := k8sruntime.SerializerInfoForMediaType(scheme.Codecs.SupportedMediaTypes(), k8sruntime.ContentTypeProtobuf)
	if !ok {
		b.Fatal("no protobuf serializer")
	}
	gvks, _, err := scheme.Scheme.ObjectKinds(obj)
	if err != nil {
		b.Fatal(err)
	}
	data, err := k8sruntime.Encode(scheme.Codecs.EncoderForVersion(info.Serializer, gvks[0].GroupVersion()), obj)
	if err != nil {
		b.Fatal(err)
	}
	return data
}

func benchIP(i int) string { return fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff) }

var benchTime = meta.NewTime(time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC))

func benchManagedField(manager, subresource string, op meta.ManagedFieldsOperationType, fields string) meta.ManagedFieldsEntry {
	return meta.ManagedFieldsEntry{
		Manager: manager, Operation: op, APIVersion: "v1", Time: &benchTime,
		FieldsType: "FieldsV1", FieldsV1: meta.NewFieldsV1(fields), Subresource: subresource,
	}
}

// benchPod is a ReplicaSet-owned pod as the API server returns it: two
// containers with probes, env and resources, a projected token volume and
// managedFields from kube-controller-manager and the kubelet.
func benchPod() *api.Pod {
	probe := func(path string) *api.Probe {
		return &api.Probe{
			ProbeHandler:     api.ProbeHandler{HTTPGet: &api.HTTPGetAction{Path: path, Port: intstr.FromInt32(8080), Scheme: api.URISchemeHTTP}},
			PeriodSeconds:    10,
			TimeoutSeconds:   1,
			SuccessThreshold: 1,
			FailureThreshold: 3,
		}
	}
	container := func(name, image string) api.Container {
		return api.Container{
			Name: name, Image: image, ImagePullPolicy: api.PullIfNotPresent,
			Ports: []api.ContainerPort{{Name: "http", ContainerPort: 8080, Protocol: api.ProtocolTCP}},
			Env: []api.EnvVar{
				{Name: "LOG_LEVEL", Value: "info"},
				{Name: "POD_NAME", ValueFrom: &api.EnvVarSource{FieldRef: &api.ObjectFieldSelector{APIVersion: "v1", FieldPath: "metadata.name"}}},
				{Name: "POD_NAMESPACE", ValueFrom: &api.EnvVarSource{FieldRef: &api.ObjectFieldSelector{APIVersion: "v1", FieldPath: "metadata.namespace"}}},
				{Name: "DATABASE_URL", Value: "postgres://db.default.svc.cluster.local:5432/app"},
			},
			Resources: api.ResourceRequirements{
				Requests: api.ResourceList{api.ResourceCPU: resource.MustParse("100m"), api.ResourceMemory: resource.MustParse("128Mi")},
				Limits:   api.ResourceList{api.ResourceMemory: resource.MustParse("256Mi")},
			},
			LivenessProbe:            probe("/healthz"),
			ReadinessProbe:           probe("/ready"),
			VolumeMounts:             []api.VolumeMount{{Name: "kube-api-access-x7k2p", MountPath: "/var/run/secrets/kubernetes.io/serviceaccount", ReadOnly: true}},
			TerminationMessagePath:   "/dev/termination-log",
			TerminationMessagePolicy: api.TerminationMessageReadFile,
		}
	}
	status := func(name, image string) api.ContainerStatus {
		return api.ContainerStatus{
			Name: name, Ready: true, Image: image, ImageID: image + "@sha256:4f1c9a8a0b3e2d6f7c8b9a0e1d2c3b4a5f6e7d8c9b0a1f2e3d4c5b6a7f8e9d0c",
			ContainerID: "containerd://8b1f3c2d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3f4a5b6c7d8e9f0a1b",
			State:       api.ContainerState{Running: &api.ContainerStateRunning{StartedAt: benchTime}},
		}
	}
	controller := true
	expiry := int64(3607)
	grace := int64(30)
	return &api.Pod{
		ObjectMeta: meta.ObjectMeta{
			Name: "web-7d9f8b6c5d-00000", GenerateName: "web-7d9f8b6c5d-", Namespace: "default",
			UID: "3c1b2a4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d", ResourceVersion: "1", CreationTimestamp: benchTime,
			Labels: map[string]string{"app.kubernetes.io/name": "web", "app.kubernetes.io/part-of": "shop", "pod-template-hash": "7d9f8b6c5d"},
			Annotations: map[string]string{
				"kubectl.kubernetes.io/restartedAt": "2026-11-01T12:00:00Z",
				"prometheus.io/scrape":              "true",
				"prometheus.io/port":                "9090",
			},
			OwnerReferences: []meta.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "web-7d9f8b6c5d", UID: "9a8b7c6d-5e4f-4a3b-2c1d-0e9f8a7b6c5d", Controller: &controller, BlockOwnerDeletion: &controller}},
			ManagedFields: []meta.ManagedFieldsEntry{
				benchManagedField("kube-controller-manager", "", meta.ManagedFieldsOperationUpdate,
					`{"f:metadata":{"f:annotations":{".":{},"f:kubectl.kubernetes.io/restartedAt":{},"f:prometheus.io/port":{},"f:prometheus.io/scrape":{}},"f:generateName":{},"f:labels":{".":{},"f:app.kubernetes.io/name":{},"f:app.kubernetes.io/part-of":{},"f:pod-template-hash":{}},"f:ownerReferences":{".":{},"k:{\"uid\":\"9a8b7c6d-5e4f-4a3b-2c1d-0e9f8a7b6c5d\"}":{}}},"f:spec":{"f:containers":{"k:{\"name\":\"app\"}":{".":{},"f:env":{".":{},"k:{\"name\":\"DATABASE_URL\"}":{".":{},"f:name":{},"f:value":{}},"k:{\"name\":\"LOG_LEVEL\"}":{".":{},"f:name":{},"f:value":{}},"k:{\"name\":\"POD_NAME\"}":{".":{},"f:name":{},"f:valueFrom":{".":{},"f:fieldRef":{}}},"k:{\"name\":\"POD_NAMESPACE\"}":{".":{},"f:name":{},"f:valueFrom":{".":{},"f:fieldRef":{}}}},"f:image":{},"f:imagePullPolicy":{},"f:livenessProbe":{".":{},"f:failureThreshold":{},"f:httpGet":{".":{},"f:path":{},"f:port":{},"f:scheme":{}},"f:periodSeconds":{},"f:successThreshold":{},"f:timeoutSeconds":{}},"f:name":{},"f:ports":{".":{},"k:{\"containerPort\":8080,\"protocol\":\"TCP\"}":{".":{},"f:containerPort":{},"f:name":{},"f:protocol":{}}},"f:readinessProbe":{".":{},"f:failureThreshold":{},"f:httpGet":{".":{},"f:path":{},"f:port":{},"f:scheme":{}},"f:periodSeconds":{},"f:successThreshold":{},"f:timeoutSeconds":{}},"f:resources":{".":{},"f:limits":{".":{},"f:memory":{}},"f:requests":{".":{},"f:cpu":{},"f:memory":{}}},"f:terminationMessagePath":{},"f:terminationMessagePolicy":{}},"k:{\"name\":\"sidecar\"}":{".":{},"f:image":{},"f:name":{}}},"f:dnsPolicy":{},"f:enableServiceLinks":{},"f:restartPolicy":{},"f:schedulerName":{},"f:securityContext":{},"f:terminationGracePeriodSeconds":{}}}`),
				benchManagedField("kubelet", "status", meta.ManagedFieldsOperationUpdate,
					`{"f:status":{"f:conditions":{"k:{\"type\":\"ContainersReady\"}":{".":{},"f:lastProbeTime":{},"f:lastTransitionTime":{},"f:status":{},"f:type":{}},"k:{\"type\":\"Initialized\"}":{".":{},"f:lastProbeTime":{},"f:lastTransitionTime":{},"f:status":{},"f:type":{}},"k:{\"type\":\"PodReadyToStartContainers\"}":{".":{},"f:lastProbeTime":{},"f:lastTransitionTime":{},"f:status":{},"f:type":{}},"k:{\"type\":\"Ready\"}":{".":{},"f:lastProbeTime":{},"f:lastTransitionTime":{},"f:status":{},"f:type":{}}},"f:containerStatuses":{},"f:hostIP":{},"f:hostIPs":{},"f:phase":{},"f:podIP":{},"f:podIPs":{".":{},"k:{\"ip\":\"10.0.0.1\"}":{".":{},"f:ip":{}}},"f:startTime":{}}}`),
			},
		},
		Spec: api.PodSpec{
			Containers: []api.Container{container("app", "registry.example.com/shop/web:1.42.0"), container("sidecar", "registry.example.com/infra/proxy:2.3.1")},
			Volumes: []api.Volume{{Name: "kube-api-access-x7k2p", VolumeSource: api.VolumeSource{Projected: &api.ProjectedVolumeSource{Sources: []api.VolumeProjection{
				{ServiceAccountToken: &api.ServiceAccountTokenProjection{ExpirationSeconds: &expiry, Path: "token"}},
				{ConfigMap: &api.ConfigMapProjection{LocalObjectReference: api.LocalObjectReference{Name: "kube-root-ca.crt"}, Items: []api.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}}}},
				{DownwardAPI: &api.DownwardAPIProjection{Items: []api.DownwardAPIVolumeFile{{Path: "namespace", FieldRef: &api.ObjectFieldSelector{APIVersion: "v1", FieldPath: "metadata.namespace"}}}}},
			}}}}},
			RestartPolicy: api.RestartPolicyAlways, TerminationGracePeriodSeconds: &grace, DNSPolicy: api.DNSClusterFirst,
			ServiceAccountName: "web", NodeName: "node-17.example.internal", SchedulerName: "default-scheduler",
			Tolerations: []api.Toleration{
				{Key: "node.kubernetes.io/not-ready", Operator: api.TolerationOpExists, Effect: api.TaintEffectNoExecute},
				{Key: "node.kubernetes.io/unreachable", Operator: api.TolerationOpExists, Effect: api.TaintEffectNoExecute},
			},
		},
		Status: api.PodStatus{
			Phase: api.PodRunning,
			Conditions: []api.PodCondition{
				{Type: "PodReadyToStartContainers", Status: api.ConditionTrue, LastTransitionTime: benchTime},
				{Type: api.PodInitialized, Status: api.ConditionTrue, LastTransitionTime: benchTime},
				{Type: api.PodReady, Status: api.ConditionTrue, LastTransitionTime: benchTime},
				{Type: api.ContainersReady, Status: api.ConditionTrue, LastTransitionTime: benchTime},
				{Type: api.PodScheduled, Status: api.ConditionTrue, LastTransitionTime: benchTime},
			},
			HostIP: "192.168.1.17", HostIPs: []api.HostIP{{IP: "192.168.1.17"}},
			PodIP: "10.0.0.1", PodIPs: []api.PodIP{{IP: "10.0.0.1"}}, StartTime: &benchTime, QOSClass: api.PodQOSBurstable,
			ContainerStatuses: []api.ContainerStatus{status("app", "registry.example.com/shop/web:1.42.0"), status("sidecar", "registry.example.com/infra/proxy:2.3.1")},
		},
	}
}

// benchService is a ClusterIP service applied with kubectl.
func benchService() *api.Service {
	return &api.Service{
		ObjectMeta: meta.ObjectMeta{
			Name: "svc-00000", Namespace: "default", UID: "7e6d5c4b-3a29-4180-9f8e-7d6c5b4a3928", ResourceVersion: "1", CreationTimestamp: benchTime,
			Labels: map[string]string{"app.kubernetes.io/name": "web", "app.kubernetes.io/part-of": "shop"},
			Annotations: map[string]string{
				"kubectl.kubernetes.io/last-applied-configuration": `{"apiVersion":"v1","kind":"Service","metadata":{"annotations":{},"labels":{"app.kubernetes.io/name":"web","app.kubernetes.io/part-of":"shop"},"name":"web","namespace":"default"},"spec":{"ports":[{"name":"http","port":80,"protocol":"TCP","targetPort":8080},{"name":"metrics","port":9090,"protocol":"TCP","targetPort":9090}],"selector":{"app.kubernetes.io/name":"web"},"type":"ClusterIP"}}` + "\n",
			},
			ManagedFields: []meta.ManagedFieldsEntry{
				benchManagedField("kubectl-client-side-apply", "", meta.ManagedFieldsOperationUpdate,
					`{"f:metadata":{"f:annotations":{".":{},"f:kubectl.kubernetes.io/last-applied-configuration":{}},"f:labels":{".":{},"f:app.kubernetes.io/name":{},"f:app.kubernetes.io/part-of":{}}},"f:spec":{"f:internalTrafficPolicy":{},"f:ports":{".":{},"k:{\"port\":80,\"protocol\":\"TCP\"}":{".":{},"f:name":{},"f:port":{},"f:protocol":{},"f:targetPort":{}},"k:{\"port\":9090,\"protocol\":\"TCP\"}":{".":{},"f:name":{},"f:port":{},"f:protocol":{},"f:targetPort":{}}},"f:selector":{},"f:sessionAffinity":{},"f:type":{}}}`),
			},
		},
		Spec: api.ServiceSpec{
			Type: api.ServiceTypeClusterIP, ClusterIP: "10.96.0.10", ClusterIPs: []string{"10.96.0.10"},
			Selector: map[string]string{"app.kubernetes.io/name": "web"},
			Ports: []api.ServicePort{
				{Name: "http", Port: 80, Protocol: api.ProtocolTCP, TargetPort: intstr.FromInt32(8080)},
				{Name: "metrics", Port: 9090, Protocol: api.ProtocolTCP, TargetPort: intstr.FromInt32(9090)},
			},
			SessionAffinity: api.ServiceAffinityNone, IPFamilies: []api.IPFamily{api.IPv4Protocol},
		},
	}
}

// benchEndpointSlice is a controller-managed slice with 10 ready endpoints.
func benchEndpointSlice() *discovery.EndpointSlice {
	controller := true
	ready := true
	name := "http"
	port := int32(8080)
	proto := api.ProtocolTCP
	zone := "zone-a"
	eps := make([]discovery.Endpoint, 10)
	for i := range eps {
		node := fmt.Sprintf("node-%02d.example.internal", i)
		eps[i] = discovery.Endpoint{
			Addresses:  []string{benchIP(i)},
			Conditions: discovery.EndpointConditions{Ready: &ready, Serving: &ready, Terminating: new(bool)},
			NodeName:   &node, Zone: &zone,
			TargetRef: &api.ObjectReference{Kind: "Pod", Namespace: "default", Name: fmt.Sprintf("web-7d9f8b6c5d-%05d", i), UID: "3c1b2a4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"},
		}
	}
	return &discovery.EndpointSlice{
		ObjectMeta: meta.ObjectMeta{
			Name: "svc-00000-x7k2p", GenerateName: "svc-00000-", Namespace: "default", UID: "1f2e3d4c-5b6a-4798-8a7b-6c5d4e3f2a1b", ResourceVersion: "1", CreationTimestamp: benchTime,
			Labels:          map[string]string{discovery.LabelServiceName: "svc-00000", discovery.LabelManagedBy: "endpointslice-controller.k8s.io", "app.kubernetes.io/name": "web"},
			Annotations:     map[string]string{api.EndpointsLastChangeTriggerTime: "2026-11-01T12:00:00Z"},
			OwnerReferences: []meta.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: "svc-00000", UID: "7e6d5c4b-3a29-4180-9f8e-7d6c5b4a3928", Controller: &controller, BlockOwnerDeletion: &controller}},
			ManagedFields: []meta.ManagedFieldsEntry{
				benchManagedField("kube-controller-manager", "", meta.ManagedFieldsOperationUpdate,
					`{"f:addressType":{},"f:endpoints":{},"f:metadata":{"f:annotations":{".":{},"f:endpoints.kubernetes.io/last-change-trigger-time":{}},"f:generateName":{},"f:labels":{".":{},"f:app.kubernetes.io/name":{},"f:endpointslice.kubernetes.io/managed-by":{},"f:kubernetes.io/service-name":{}},"f:ownerReferences":{".":{},"k:{\"uid\":\"7e6d5c4b-3a29-4180-9f8e-7d6c5b4a3928\"}":{}}},"f:ports":{}}`),
			},
		},
		AddressType: discovery.AddressTypeIPv4,
		Endpoints:   eps,
		Ports:       []discovery.EndpointPort{{Name: &name, Port: &port, Protocol: &proto}},
	}
}
