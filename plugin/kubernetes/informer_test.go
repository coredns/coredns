package kubernetes

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coredns/coredns/plugin/kubernetes/object"

	api "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

// startInformer runs object.NewIndexerInformer against client until the test
// ends. It returns once the informer has synced and its watch is open: the fake
// clientset does not replay events from before the watch. lw must set
// ListWithContextFunc and WatchFuncWithContext.
func startInformer(t *testing.T, client kubernetes.Interface, lw *cache.ListWatch, objType k8sruntime.Object, h cache.ResourceEventHandler, indexers cache.Indexers, convert object.ToFunc) cache.Indexer {
	t.Helper()
	watching := make(chan struct{})
	var once sync.Once
	watched := *lw
	watched.WatchFuncWithContext = func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		w, err := lw.WatchFuncWithContext(ctx, opts)
		if err == nil {
			once.Do(func() { close(watching) })
		}
		return w, err
	}
	idx, ctrl := object.NewIndexerInformer(cache.ToListWatcherWithWatchListSemantics(&watched, client), objType, h, indexers, convert)

	done := make(chan struct{})
	go func() {
		ctrl.RunWithContext(t.Context())
		close(done)
	}()
	t.Cleanup(func() { <-done }) // t.Context is canceled before cleanups run.

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if !cache.WaitFor(ctx, "", ctrl.HasSyncedChecker()) {
		t.Fatal("informer did not sync")
	}
	select {
	case <-watching:
	case <-ctx.Done():
		t.Fatal("informer did not start watching")
	}
	return idx
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// cached returns the object with key from idx, or nil.
func cached[T any](idx cache.Indexer, key string) *T {
	obj, exists, err := idx.GetByKey(key)
	if err != nil || !exists {
		return nil
	}
	return obj.(*T)
}

func TestIndexerInformerService(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientset(
		&api.Service{ObjectMeta: metav1.ObjectMeta{Name: "service1", Namespace: "test1"}, Spec: api.ServiceSpec{ClusterIPs: []string{"1.2.3.4"}}},
		&api.Service{ObjectMeta: metav1.ObjectMeta{Name: "service2", Namespace: "test1"}, Spec: api.ServiceSpec{ClusterIPs: []string{"5.6.7.8"}}},
	)
	var adds, updates, deletes atomic.Int32
	h := cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { adds.Add(1) },
		UpdateFunc: func(any, any) { updates.Add(1) },
		DeleteFunc: func(any) { deletes.Add(1) },
	}
	lw := &cache.ListWatch{
		ListWithContextFunc:  serviceListFunc(client, api.NamespaceAll, nil),
		WatchFuncWithContext: serviceWatchFunc(client, api.NamespaceAll, nil),
	}
	idx := startInformer(t, client, lw, &api.Service{}, h, cache.Indexers{}, object.ToService)

	// The initial list is converted.
	for key, ips := range map[string][]string{"test1/service1": {"1.2.3.4"}, "test1/service2": {"5.6.7.8"}} {
		svc := cached[object.Service](idx, key)
		if svc == nil {
			t.Fatalf("%s not in cache", key)
		}
		if !slices.Equal(svc.ClusterIPs, ips) {
			t.Errorf("%s: got ClusterIPs %v, want %v", key, svc.ClusterIPs, ips)
		}
	}
	if adds.Load() != 2 {
		t.Errorf("got %d adds, want 2", adds.Load())
	}

	// An update is converted.
	_, err := client.CoreV1().Services("test1").Update(ctx, &api.Service{ObjectMeta: metav1.ObjectMeta{Name: "service1", Namespace: "test1"}, Spec: api.ServiceSpec{ClusterIPs: []string{"1.2.3.5"}}}, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "update", func() bool { // the handler runs after the cache is updated
		svc := cached[object.Service](idx, "test1/service1")
		return svc != nil && slices.Equal(svc.ClusterIPs, []string{"1.2.3.5"}) && updates.Load() == 1
	})

	// A delete removes the object.
	if err := client.CoreV1().Services("test1").Delete(ctx, "service2", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	// The handler runs after the cache is updated: wait for both.
	waitFor(t, "delete", func() bool { return cached[object.Service](idx, "test1/service2") == nil && deletes.Load() == 1 })
}

// TestIndexerInformerTerminatingPod checks that a pod with a deletion timestamp
// stays cached and indexed by IP, marked as terminating, until it is deleted
// (#7119): whether it was terminating when listed or became terminating later.
func TestIndexerInformerTerminatingPod(t *testing.T) {
	ctx := context.Background()
	newPod := func(name, ip string) *api.Pod {
		return &api.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test1"},
			Status:     api.PodStatus{Phase: api.PodRunning, PodIPs: []api.PodIP{{IP: ip}}},
		}
	}
	pod := newPod("pod1", "10.0.0.1")
	listedTerminating := newPod("pod2", "10.0.0.2")
	listedTerminating.DeletionTimestamp = &metav1.Time{Time: time.Now()}
	client := fake.NewClientset(pod.DeepCopy(), listedTerminating)
	lw := &cache.ListWatch{
		ListWithContextFunc:  podListFunc(client, api.NamespaceAll, nil),
		WatchFuncWithContext: podWatchFunc(client, api.NamespaceAll, nil),
	}
	idx := startInformer(t, client, lw, &api.Pod{}, cache.ResourceEventHandlerFuncs{}, cache.Indexers{podIPIndex: podIPIndexFunc}, object.ToPod)
	// indexed returns the one pod indexed under ip, or nil if there is none or several.
	indexed := func(ip string) *object.Pod {
		objs, err := idx.ByIndex(podIPIndex, ip)
		if err != nil || len(objs) != 1 {
			return nil
		}
		return objs[0].(*object.Pod)
	}

	if p := indexed("10.0.0.1"); p == nil || p.Terminating {
		t.Fatalf("running pod: got %+v, want it indexed and not terminating", p)
	}
	if p := indexed("10.0.0.2"); p == nil || !p.Terminating {
		t.Errorf("pod listed while terminating: got %+v, want it indexed and terminating", p)
	}

	pod.DeletionTimestamp = &metav1.Time{Time: time.Now()}
	if _, err := client.CoreV1().Pods("test1").Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pod to be marked terminating", func() bool {
		p := indexed("10.0.0.1")
		return p != nil && p.Terminating
	})

	if err := client.CoreV1().Pods("test1").Delete(ctx, "pod1", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "delete", func() bool { return cached[object.Pod](idx, "test1/pod1") == nil && indexed("10.0.0.1") == nil })
}

// selectPodFields makes client apply pod field selectors as the API server
// does, which the fake clientset does not: lists hold only matching pods, and
// a watched pod that starts or stops matching is sent as added or deleted.
func selectPodFields(client *fake.Clientset) {
	gvr := api.SchemeGroupVersion.WithResource("pods")
	gvk := api.SchemeGroupVersion.WithKind("Pod")
	podFields := func(p *api.Pod) fields.Set {
		return fields.Set{"metadata.name": p.Name, "metadata.namespace": p.Namespace, "status.phase": string(p.Status.Phase)}
	}
	matching := func(ns string, sel fields.Selector) (*api.PodList, error) {
		obj, err := client.Tracker().List(gvr, gvk, ns)
		if err != nil {
			return nil, err
		}
		list := obj.(*api.PodList)
		list.Items = slices.DeleteFunc(list.Items, func(p api.Pod) bool { return !sel.Matches(podFields(&p)) })
		return list, nil
	}

	client.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		a := action.(k8stesting.ListAction)
		list, err := matching(a.GetNamespace(), a.GetListRestrictions().Fields)
		return true, list, err
	})
	client.PrependWatchReactor("pods", func(action k8stesting.Action) (bool, watch.Interface, error) {
		a := action.(k8stesting.WatchAction)
		sel := a.GetWatchRestrictions().Fields
		list, err := matching(a.GetNamespace(), sel)
		if err != nil {
			return true, nil, err
		}
		w, err := client.Tracker().Watch(gvr, a.GetNamespace())
		if err != nil {
			return true, nil, err
		}
		// sent holds the pods the watcher has seen matching.
		sent := map[string]bool{}
		for _, p := range list.Items {
			sent[p.Namespace+"/"+p.Name] = true
		}
		return true, watch.Filter(w, func(e watch.Event) (watch.Event, bool) {
			p, ok := e.Object.(*api.Pod)
			if !ok {
				return e, true
			}
			key := p.Namespace + "/" + p.Name
			was, match := sent[key], sel.Matches(podFields(p))
			switch {
			case e.Type == watch.Deleted:
				delete(sent, key)
				return e, was
			case match && !was:
				sent[key] = true
				e.Type = watch.Added
			case !match && was:
				delete(sent, key)
				e.Type = watch.Deleted
			case !match:
				return e, false
			}
			return e, true
		}), nil
	})
}

// TestIndexerInformerPodPhase checks that a pod leaves the cache once its phase
// is terminal, through the pod watch's field selector: before its API object
// is deleted, for example while a finalizer holds it.
func TestIndexerInformerPodPhase(t *testing.T) {
	for _, phase := range []api.PodPhase{api.PodSucceeded, api.PodFailed, api.PodUnknown} {
		t.Run(string(phase), func(t *testing.T) {
			ctx := context.Background()
			running := &api.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "pod1", Namespace: "test1", Finalizers: []string{"example.com/hold"}},
				Status:     api.PodStatus{Phase: api.PodRunning, PodIPs: []api.PodIP{{IP: "10.0.0.1"}}},
			}
			done := &api.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "pod2", Namespace: "test1"},
				Status:     api.PodStatus{Phase: phase, PodIPs: []api.PodIP{{IP: "10.0.0.2"}}},
			}
			client := fake.NewClientset(running.DeepCopy(), done)
			selectPodFields(client)
			lw := &cache.ListWatch{
				ListWithContextFunc:  podListFunc(client, api.NamespaceAll, nil),
				WatchFuncWithContext: podWatchFunc(client, api.NamespaceAll, nil),
			}
			idx := startInformer(t, client, lw, &api.Pod{}, cache.ResourceEventHandlerFuncs{}, cache.Indexers{podIPIndex: podIPIndexFunc}, object.ToPod)
			indexed := func(ip string) bool {
				objs, err := idx.ByIndex(podIPIndex, ip)
				return err == nil && len(objs) > 0
			}

			if cached[object.Pod](idx, "test1/pod1") == nil || !indexed("10.0.0.1") {
				t.Fatal("running pod not in cache or IP index")
			}
			if cached[object.Pod](idx, "test1/pod2") != nil || indexed("10.0.0.2") {
				t.Errorf("pod listed in phase %s: want it neither cached nor indexed", phase)
			}

			// Graceful shutdown: the pod is deleted, then finishes, but the finalizer keeps its API object.
			running.DeletionTimestamp = &metav1.Time{Time: time.Now()}
			if _, err := client.CoreV1().Pods("test1").Update(ctx, running, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "pod to be marked terminating", func() bool {
				p := cached[object.Pod](idx, "test1/pod1")
				return p != nil && p.Terminating
			})
			running.Status.Phase = phase
			if _, err := client.CoreV1().Pods("test1").UpdateStatus(ctx, running, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "pod in phase "+string(phase)+" to leave the cache", func() bool {
				return cached[object.Pod](idx, "test1/pod1") == nil && !indexed("10.0.0.1")
			})
			if _, err := client.CoreV1().Pods("test1").Get(ctx, "pod1", metav1.GetOptions{}); err != nil {
				t.Errorf("the pod's API object should still exist: %v", err)
			}
		})
	}
}
