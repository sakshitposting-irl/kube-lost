package checks

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/sakshitposting-irl/kube-lost/internal/health"
	"github.com/sakshitposting-irl/kube-lost/internal/snapshot"

	corev1 "k8s.io/api/core/v1"
)

// checkPodDNS checks that A can resolve Service names: it asks cluster DNS at all, and
// its egress policies let the question through. Whether cluster DNS itself is up is
// health.CheckDNS's job.
func checkPodDNS(s *snapshot.Snapshot) health.Result {
	const name = "A's DNS"
	if s.Errors[snapshot.Services] == nil && len(servicesSelecting(s)) == 0 {
		return health.Result{Name: name, Status: health.Skipped, Summary: "not checked: no Service selects B, so there's no name to resolve"}
	}

	spec := s.A.Spec
	const noNames = "so Service names don't resolve in A"
	switch {
	case spec.DNSPolicy == corev1.DNSDefault:
		return health.Result{Name: name, Status: health.Fail,
			Summary: "dnsPolicy is Default: A asks the node's DNS servers, " + noNames,
			Fix:     "set dnsPolicy: ClusterFirst on A"}
	case spec.HostNetwork && (spec.DNSPolicy == corev1.DNSClusterFirst || spec.DNSPolicy == ""):
		return health.Result{Name: name, Status: health.Fail,
			Summary: "A uses hostNetwork, where dnsPolicy ClusterFirst means the node's DNS servers, " + noNames,
			Fix:     "set dnsPolicy: ClusterFirstWithHostNet on A"}
	}

	if err := s.Errors[snapshot.DNS]; err != nil {
		return health.Result{Name: name, Status: health.Unknown, Summary: "can't look up cluster DNS: " + err.Error()}
	}
	if s.DNSService == nil {
		return health.Result{Name: name, Status: health.Unknown, Summary: "no cluster DNS Service found to check A against"}
	}

	if spec.DNSPolicy == corev1.DNSNone {
		var servers []string
		if spec.DNSConfig != nil {
			servers = spec.DNSConfig.Nameservers
		}
		if !slices.Contains(servers, s.DNSService.Spec.ClusterIP) {
			return health.Result{Name: name, Status: health.Unknown,
				Summary: fmt.Sprintf("dnsPolicy is None with nameservers %v, not cluster DNS (%s); Service names may not resolve in A",
					servers, s.DNSService.Spec.ClusterIP)}
		}
	}

	r := checkDNSEgress(s, name)
	if n, ok := ndots(spec.DNSConfig); ok && n < 2 {
		r.Details = append(r.Details, fmt.Sprintf(
			"ndots is %d: short names like <service>.%s may not resolve in A; use the full <service>.<namespace>.svc.cluster.local", n, s.B.Namespace))
	}
	return r
}

// checkDNSEgress evaluates A's egress to the DNS pods on the port their Service forwards
// UDP 53 to (53 for CoreDNS, 5353 on OpenShift).
func checkDNSEgress(s *snapshot.Snapshot, name string) health.Result {
	r := health.Result{Name: name}
	if err := s.Errors[snapshot.PoliciesIn(s.A.Namespace)]; err != nil {
		r.Status, r.Summary = health.Unknown, "can't list NetworkPolicies to see whether A may reach cluster DNS: "+err.Error()
		return r
	}

	// Without a DNS pod to look at, a stand-in still tells whether A is restricted at all.
	pod := &corev1.Pod{}
	if len(s.DNSPods) > 0 {
		pod = &s.DNSPods[0] // they're replicas: same labels, same ports
	}
	to := target{Port: 53, Protocol: corev1.ProtocolUDP}
	for _, sp := range s.DNSService.Spec.Ports {
		if sp.Port == 53 && protocolOf(sp.Protocol) == corev1.ProtocolUDP {
			if port, ok := resolveTargetPort(sp, pod); ok {
				to.Port = port
			}
		}
	}
	v := evaluate(s, flow{dir: egress, self: s.A, peer: pod, dst: pod, peerName: "the DNS pod", to: to})
	switch {
	case v.allowed == yes:
		r.Summary = "A uses cluster DNS, and no NetworkPolicy blocks it"
	case len(s.DNSPods) == 0:
		r.Status, r.Summary = health.Unknown, "A's egress is restricted, and there are no DNS pods to check it against"
	case v.allowed == maybe:
		r.Status, r.Summary, r.Details = health.Unknown, "can't tell whether NetworkPolicy lets A reach cluster DNS", v.reasons
	default:
		r.Status, r.Details = health.Fail, v.reasons
		r.Summary = fmt.Sprintf("A is blocked from cluster DNS on %s by its egress policies, so names don't resolve", to)
		r.Fix = fmt.Sprintf("add an egress rule for A to namespace %s on UDP and TCP %d", s.DNSService.Namespace, to.Port)
	}
	return r
}

// ndots returns the pod's own ndots option, if it sets one (the default is 5).
func ndots(c *corev1.PodDNSConfig) (int, bool) {
	if c == nil {
		return 0, false
	}
	for _, o := range c.Options {
		if o.Name == "ndots" && o.Value != nil {
			n, err := strconv.Atoi(*o.Value)
			return n, err == nil
		}
	}
	return 0, false
}
