package snapshot

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Ref is a pod as the user typed it: "<ns>/<pod>", or a bare "<pod>" (Namespace "").
type Ref struct {
	Namespace, Name string
}

// ParseRef splits "<ns>/<pod>" or "<pod>".
func ParseRef(s string) (Ref, error) {
	ns, name, hasSlash := strings.Cut(s, "/")
	if !hasSlash {
		ns, name = "", s
	}
	if name == "" || (hasSlash && ns == "") || strings.Contains(name, "/") {
		return Ref{}, fmt.Errorf("want <ns>/<pod> or <pod>, got %q", s)
	}
	return Ref{Namespace: ns, Name: name}, nil
}

// Scope says where a bare pod name is looked for.
type Scope struct {
	Namespace string // the context's namespace, or the value of -n
	Explicit  bool   // the user passed -n: look only there
}

// findPod turns a Ref into a pod (ADR 0008). A bare name is searched for in all
// namespaces unless -n was given; more than one match is an error, never a guess.
func findPod(ctx context.Context, cs kubernetes.Interface, ref Ref, scope Scope) (*corev1.Pod, error) {
	if ref.Namespace != "" {
		return getPod(ctx, cs, ref.Namespace, ref.Name)
	}
	if scope.Explicit {
		return getPod(ctx, cs, scope.Namespace, ref.Name)
	}

	list, err := cs.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{
		FieldSelector: "metadata.name=" + ref.Name,
	})
	if apierrors.IsForbidden(err) {
		// Can't list cluster-wide: the context's namespace is the best we can do.
		pod, err := getPod(ctx, cs, scope.Namespace, ref.Name)
		if err != nil {
			return nil, fmt.Errorf("%w (can't search all namespaces; use ns/pod)", err)
		}
		return pod, nil
	}
	if err != nil {
		return nil, fmt.Errorf("can't search for pod %s: %w", ref.Name, err)
	}

	var found []corev1.Pod
	for _, p := range list.Items {
		if p.Name == ref.Name { // the fake clientset ignores field selectors
			found = append(found, p)
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("pod %s not found in any namespace", ref.Name)
	case 1:
		return &found[0], nil
	}
	var namespaces []string
	for _, p := range found {
		namespaces = append(namespaces, p.Namespace)
	}
	sort.Strings(namespaces)
	return nil, fmt.Errorf("%s is in %s; use ns/pod", ref.Name, strings.Join(namespaces, ", "))
}

func getPod(ctx context.Context, cs kubernetes.Interface, ns, name string) (*corev1.Pod, error) {
	pod, err := cs.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("pod %s/%s not found", ns, name)
	}
	if err != nil {
		return nil, fmt.Errorf("can't read pod %s/%s: %w", ns, name, err)
	}
	return pod, nil
}

var errSamePod = errors.New("A and B are the same pod")
