// Package health checks the cluster-wide pieces every pod-to-pod path depends on:
// cluster DNS and kube-proxy (ADR 0006).
package health

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"kubectl-lost/internal/config"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
)

// ErrConfiguredNotFound means an override in lost.yaml names an object that doesn't
// exist. The check reports it as ✗, never falling back to discovery (ADR 0007).
var ErrConfiguredNotFound = errors.New("configured in lost.yaml but not found")

// findDNSService returns the Service that cluster DNS sits behind.
//
// With an override it looks only there; a missing Service is ErrConfiguredNotFound.
// Without one it tries, in order:
//
//  1. kube-system/kube-dns (kubeadm, kind, EKS, GKE, k3s)
//  2. any Service labelled k8s-app=kube-dns (e.g. RKE2's rke2-coredns-rke2-coredns)
//  3. openshift-dns/dns-default (OpenShift)
//
// and returns (nil, nil) when none exists. Any error other than NotFound is returned
// as-is, so the caller can report "?" instead of guessing.
func findDNSService(ctx context.Context, cs kubernetes.Interface, override *config.DNS) (*corev1.Service, error) {
	if override != nil {
		ns, name := override.Ref()
		svc, err := cs.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("dns service %s: %w", override.Service, ErrConfiguredNotFound)
		}
		return svc, err
	}

	svc, err := cs.CoreV1().Services("kube-system").Get(ctx, "kube-dns", metav1.GetOptions{})
	if err == nil {
		return svc, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, err
	}

	list, err := cs.CoreV1().Services(metav1.NamespaceAll).List(ctx, metav1.ListOptions{
		LabelSelector: "k8s-app=kube-dns",
	})
	if err != nil {
		return nil, err
	}
	if len(list.Items) > 0 {
		// More than one match is unusual; pick deterministically by namespace/name.
		sort.Slice(list.Items, func(i, j int) bool {
			a, b := list.Items[i], list.Items[j]
			if a.Namespace != b.Namespace {
				return a.Namespace < b.Namespace
			}
			return a.Name < b.Name
		})
		return &list.Items[0], nil
	}

	svc, err = cs.CoreV1().Services("openshift-dns").Get(ctx, "dns-default", metav1.GetOptions{})
	if err == nil {
		return svc, nil
	}
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	return nil, err
}

// CheckDNS finds the cluster DNS Service and judges it by its ready endpoints:
// ✗ when none are ready, ✓ otherwise (noting "degraded" when only some are).
func CheckDNS(ctx context.Context, cs kubernetes.Interface, override *config.DNS) Result {
	const name = "dns"
	svc, err := findDNSService(ctx, cs, override)
	switch {
	case errors.Is(err, ErrConfiguredNotFound):
		return fail(name, err.Error(), "fix or remove dns.service for this context in ~/.kube/lost.yaml")
	case err != nil:
		return unknown(name, "can't look up the cluster DNS Service: "+err.Error(), "")
	case svc == nil:
		return unknown(name,
			"no cluster DNS Service found (tried kube-system/kube-dns, label k8s-app=kube-dns, openshift-dns/dns-default)",
			"if it runs elsewhere, set dns.service for this context in ~/.kube/lost.yaml")
	}

	ref := svc.Namespace + "/" + svc.Name
	slices, err := cs.DiscoveryV1().EndpointSlices(svc.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: discoveryv1.LabelServiceName + "=" + svc.Name,
	})
	if err != nil {
		return unknown(name, fmt.Sprintf("can't list EndpointSlices of %s: %v", ref, err), "")
	}

	ready, total := countEndpoints(slices.Items)
	switch {
	case total == 0:
		return fail(name, ref+": no endpoints", dnsPodsHint(svc))
	case ready == 0:
		return fail(name, fmt.Sprintf("%s: 0/%d endpoints ready", ref, total), dnsPodsHint(svc))
	case ready < total:
		return pass(name, fmt.Sprintf("%s: %d/%d endpoints ready (degraded)", ref, ready, total))
	}
	return pass(name, fmt.Sprintf("%s: %d/%d endpoints ready", ref, ready, total))
}

// countEndpoints counts distinct endpoints across slices. A dual-stack Service has one
// slice per IP family listing the same pods, so endpoints are keyed by their pod, not
// their address. A nil Ready condition means ready (EndpointSlice API).
func countEndpoints(slices []discoveryv1.EndpointSlice) (ready, total int) {
	seen := map[string]bool{} // endpoint key -> ready
	for _, s := range slices {
		for _, ep := range s.Endpoints {
			key := ""
			switch {
			case ep.TargetRef != nil:
				key = ep.TargetRef.Namespace + "/" + ep.TargetRef.Name
			case len(ep.Addresses) > 0:
				key = ep.Addresses[0]
			default:
				continue
			}
			isReady := ep.Conditions.Ready == nil || *ep.Conditions.Ready
			seen[key] = seen[key] || isReady
		}
	}
	for _, ok := range seen {
		total++
		if ok {
			ready++
		}
	}
	return ready, total
}

func dnsPodsHint(svc *corev1.Service) string {
	if len(svc.Spec.Selector) > 0 {
		return fmt.Sprintf("kubectl -n %s get pods -l %s", svc.Namespace, labels.Set(svc.Spec.Selector))
	}
	return fmt.Sprintf("kubectl -n %s get endpointslices -l %s=%s", svc.Namespace, discoveryv1.LabelServiceName, svc.Name)
}
