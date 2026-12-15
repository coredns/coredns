package kubernetes

import (
	"slices"

	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/kubernetes/object"
	"github.com/coredns/coredns/request"
)

// AutoPath implements the AutoPathFunc call from the autopath plugin.
// It returns a per-query search path or nil indicating no searchpathing should happen.
func (k *Kubernetes) AutoPath(state request.Request) []string {
	// Check if the query falls in a zone we are actually authoritative for and thus if we want autopath.
	zone := plugin.Zones(k.Zones).Matches(state.Name())
	if zone == "" {
		return nil
	}

	// cluster.local {
	//    autopath @kubernetes
	//    kubernetes {
	//        pods verified #
	//    }
	// }
	// if pods != verified will cause panic and return SERVFAIL, expect worked as normal without autopath function
	if !k.opts.initPodCache {
		return nil
	}

	ip := state.IP()

	pod := k.podWithIP(ip)
	if pod == nil {
		return nil
	}

	totalSize := 4 + len(k.autoPathSearch)
	search := make([]string, totalSize)
	if zone == "." {
		search[0] = pod.Namespace + ".svc."
		search[1] = "svc."
		search[2] = "."
	} else {
		svcZone := "svc." + zone
		search[0] = pod.Namespace + "." + svcZone
		search[1] = svcZone
		search[2] = zone
	}

	copy(search[3:], k.autoPathSearch)
	search[totalSize-1] = "" // sentinel
	return search
}

// podWithIP returns the pod that sent a query from ip, preferring a running pod
// to terminating ones. It returns nil if no pod or more than one pod can be the
// sender. That is the case for a node's IP while several hostNetwork pods run
// on the node: the query may come from any of them, or from the node itself.
func (k *Kubernetes) podWithIP(ip string) *object.Pod {
	if k.podMode != podModeVerified {
		return nil
	}
	ps := ipOwners(k.APIConn.PodIndex(ip))
	skipTerminating := slices.ContainsFunc(ps, running)
	var pod *object.Pod
	for _, p := range ps {
		if skipTerminating && p.Terminating {
			continue
		}
		if pod != nil {
			return nil
		}
		pod = p
	}
	return pod
}

// ipOwners returns the pods in ps, which all hold one IP, that own it. A
// terminating pod keeps its IP until it is deleted, but a newer pod may already
// hold it, so terminating pods are dropped while a running pod holds the IP.
// The exception is a node's IP: if every running pod holding it is a
// hostNetwork pod, terminating hostNetwork pods are kept as well.
func ipOwners(ps []*object.Pod) []*object.Pod {
	if !slices.ContainsFunc(ps, terminating) || !slices.ContainsFunc(ps, running) {
		return ps
	}
	nodeIP := !slices.ContainsFunc(ps, func(p *object.Pod) bool { return running(p) && !p.HostNetwork })
	return slices.DeleteFunc(slices.Clone(ps), func(p *object.Pod) bool {
		return p.Terminating && (!nodeIP || !p.HostNetwork)
	})
}

func terminating(p *object.Pod) bool { return p.Terminating }
func running(p *object.Pod) bool     { return !p.Terminating }
