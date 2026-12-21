// Package snapshot makes every API call of an A -> B diagnosis up front (ADR 0003).
// The checks then work on the Snapshot alone and never talk to the cluster.
package snapshot

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Snapshot is what the cluster looked like at the start of the run.
type Snapshot struct {
	A, B *corev1.Pod
	Port int32 // --port, 0 when not given

	Services []corev1.Service            // all in B's namespace
	Slices   []discoveryv1.EndpointSlice // all in B's namespace

	// Errors holds the reads that failed, by what was being read. A check that needs
	// one of these reports "?", never ✓.
	Errors map[Kind]error
}

// Kind names one read of the cluster, as a key of Snapshot.Errors.
type Kind string

const (
	Services Kind = "Services"
	Slices   Kind = "EndpointSlices"
)

// Gather makes every API call. Failing to find either pod is an error: there's nothing
// to diagnose. Any other failure is recorded in Errors and the run continues.
func Gather(ctx context.Context, cs kubernetes.Interface, a, b Ref, scope Scope, port int32) (*Snapshot, error) {
	podA, err := findPod(ctx, cs, a, scope)
	if err != nil {
		return nil, err
	}
	podB, err := findPod(ctx, cs, b, scope)
	if err != nil {
		return nil, err
	}
	if podA.Namespace == podB.Namespace && podA.Name == podB.Name {
		return nil, errSamePod
	}
	s := &Snapshot{A: podA, B: podB, Port: port, Errors: map[Kind]error{}}

	if list, err := cs.CoreV1().Services(podB.Namespace).List(ctx, metav1.ListOptions{}); err != nil {
		s.Errors[Services] = err
	} else {
		s.Services = list.Items
	}
	if list, err := cs.DiscoveryV1().EndpointSlices(podB.Namespace).List(ctx, metav1.ListOptions{}); err != nil {
		s.Errors[Slices] = err
	} else {
		s.Slices = list.Items
	}
	return s, nil
}
