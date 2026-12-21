// Package snapshot makes every API call of an A -> B diagnosis up front (ADR 0003).
// The checks then work on the Snapshot alone and never talk to the cluster.
package snapshot

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
)

// Snapshot is what the cluster looked like at the start of the run.
type Snapshot struct {
	A, B *corev1.Pod
}

// Gather finds both pods. Failing to is an error: there's nothing to diagnose.
func Gather(ctx context.Context, cs kubernetes.Interface, a, b Ref, scope Scope) (*Snapshot, error) {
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
	return &Snapshot{A: podA, B: podB}, nil
}
