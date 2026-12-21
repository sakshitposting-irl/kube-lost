// Package snapshot makes every API call of an A -> B diagnosis up front (ADR 0003).
// The checks then work on the Snapshot alone and never talk to the cluster.
package snapshot

import (
	"context"

	"github.com/sakshitposting-irl/kube-lost/internal/config"
	"github.com/sakshitposting-irl/kube-lost/internal/health"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
)

// Request is what the user asked for.
type Request struct {
	A, B  Ref
	Scope Scope
	Port  int32       // --port, 0 when not given
	DNS   *config.DNS // the override from lost.yaml, nil to discover it
}

// Snapshot is what the cluster looked like at the start of the run.
type Snapshot struct {
	A, B *corev1.Pod
	Port int32 // --port, 0 when not given

	Services []corev1.Service            // all in B's namespace
	Slices   []discoveryv1.EndpointSlice // all in B's namespace

	Policies map[string][]networkingv1.NetworkPolicy // by namespace: A's and B's

	DNSService *corev1.Service // cluster DNS; nil when not found
	DNSPods    []corev1.Pod    // the pods behind it

	// NamespaceLabels has the labels of the namespaces that matter, by name.
	NamespaceLabels map[string]map[string]string

	// Errors holds the reads that failed, by what was being read. A check that needs
	// one of these reports "?", never ✓.
	Errors map[Kind]error
}

// Kind names one read of the cluster, as a key of Snapshot.Errors.
type Kind string

const (
	Services Kind = "Services"
	Slices   Kind = "EndpointSlices"
	DNS      Kind = "cluster DNS"
)

// Policies and namespaces are read one namespace at a time, so each has its own key.
func PoliciesIn(ns string) Kind { return Kind("NetworkPolicies in " + ns) }
func LabelsOf(ns string) Kind   { return Kind("namespace " + ns) }

// Gather makes every API call. Failing to find either pod is an error: there's nothing
// to diagnose. Any other failure is recorded in Errors and the run continues.
func Gather(ctx context.Context, cs kubernetes.Interface, req Request) (*Snapshot, error) {
	podA, err := findPod(ctx, cs, req.A, req.Scope)
	if err != nil {
		return nil, err
	}
	podB, err := findPod(ctx, cs, req.B, req.Scope)
	if err != nil {
		return nil, err
	}
	if podA.Namespace == podB.Namespace && podA.Name == podB.Name {
		return nil, errSamePod
	}
	s := &Snapshot{
		A: podA, B: podB, Port: req.Port,
		Policies:        map[string][]networkingv1.NetworkPolicy{},
		NamespaceLabels: map[string]map[string]string{},
		Errors:          map[Kind]error{},
	}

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
	for _, ns := range []string{podA.Namespace, podB.Namespace} {
		if _, done := s.Policies[ns]; done {
			continue // A and B share a namespace
		}
		list, err := cs.NetworkingV1().NetworkPolicies(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			s.Errors[PoliciesIn(ns)] = err
			continue
		}
		s.Policies[ns] = list.Items
	}
	s.gatherNamespace(ctx, cs, podA.Namespace)
	s.gatherNamespace(ctx, cs, podB.Namespace)
	if err := s.gatherDNS(ctx, cs, req.DNS); err != nil {
		s.Errors[DNS] = err
	}
	return s, nil
}

// gatherDNS reads the cluster DNS Service, its pods and their namespace's labels: what
// it takes to tell whether A's egress policies let it resolve names.
func (s *Snapshot) gatherDNS(ctx context.Context, cs kubernetes.Interface, override *config.DNS) error {
	svc, err := health.FindDNSService(ctx, cs, override)
	if err != nil || svc == nil {
		return err
	}
	s.DNSService = svc
	s.gatherNamespace(ctx, cs, svc.Namespace)
	if len(svc.Spec.Selector) == 0 {
		return nil
	}
	pods, err := cs.CoreV1().Pods(svc.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labels.Set(svc.Spec.Selector).String(),
	})
	if err != nil {
		return err
	}
	s.DNSPods = pods.Items
	return nil
}

func (s *Snapshot) gatherNamespace(ctx context.Context, cs kubernetes.Interface, name string) {
	if _, done := s.NamespaceLabels[name]; done {
		return
	}
	ns, err := cs.CoreV1().Namespaces().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		s.Errors[LabelsOf(name)] = err
		return
	}
	s.NamespaceLabels[name] = ns.Labels
	if ns.Labels == nil {
		s.NamespaceLabels[name] = map[string]string{}
	}
}
