package checks

import (
	"fmt"

	"github.com/sakshitposting-irl/kube-lost/internal/health"

	corev1 "k8s.io/api/core/v1"
)

// checkPod is ✗ only when nothing can reach the pod: not Running, or no IP. Running but
// not Ready stays ✓ with a note, because the pod IP still answers; the Service check
// reports that failure (ADR 0008).
func checkPod(name string, p *corev1.Pod) health.Result {
	ref := p.Namespace + "/" + p.Name
	r := health.Result{Name: name}
	if p.Status.Phase != corev1.PodRunning || p.Status.PodIP == "" {
		r.Status = health.Fail
		r.Summary = fmt.Sprintf("%s: %s", ref, p.Status.Phase)
		if p.Status.Phase == corev1.PodRunning {
			r.Summary += ", but has no IP yet"
		}
		r.Fix = fmt.Sprintf("kubectl -n %s describe pod %s", p.Namespace, p.Name)
		return r
	}
	ready := "Ready"
	if !health.PodReady(p) {
		ready = "not Ready"
	}
	r.Summary = fmt.Sprintf("%s: %s on node %s, Running, %s", ref, p.Status.PodIP, p.Spec.NodeName, ready)
	if p.DeletionTimestamp != nil {
		r.Summary += ", terminating"
	}
	return r
}
