// Package checks diagnoses the path from pod A to pod B. Every check is a pure function
// over a snapshot (ADR 0003): no API calls, so each can be tested without a cluster.
package checks

import (
	"fmt"
	"slices"
	"strings"

	"github.com/sakshitposting-irl/kube-lost/internal/health"
	"github.com/sakshitposting-irl/kube-lost/internal/snapshot"
)

// Run runs every A -> B check, in the order a packet meets them.
func Run(s *snapshot.Snapshot) []health.Result {
	a, b := checkPod("pod A", s.A), checkPod("pod B", s.B)
	results := []health.Result{a, b}
	if a.Status == health.Fail || b.Status == health.Fail {
		return append(results, health.Result{
			Name: "path", Status: health.Skipped,
			Summary: "not checked: both pods need to be running and have an IP first",
		})
	}
	services, targets := checkServices(s)
	policies := append(checkPolicies(s, egress, targets), checkPolicies(s, ingress, targets)...)
	results = append(results, checkPodDNS(s))
	results = append(append(results, services...), policies...)

	// B's pod IP comes last, to narrow down a Service failure (ADR 0008).
	if health.AnyFailed(services) && allPass(policies) {
		results = append(results, health.Result{
			Name:    "pod IP",
			Summary: fmt.Sprintf("nothing blocks A from dialling B directly on %s, so the break is at the Service", s.B.Status.PodIP),
		})
	}
	return results
}

func allPass(rs []health.Result) bool {
	for _, r := range rs {
		if r.Status != health.Pass {
			return false
		}
	}
	return true
}

// Verdict sums up the results in words. It never says the path works: objects can only
// show a blocker, not prove there's none (ADR 0002).
func Verdict(rs []health.Result) string {
	var broken []string
	unknown := 0
	for _, r := range rs {
		switch r.Status {
		case health.Fail:
			if !slices.Contains(broken, r.Name) {
				broken = append(broken, r.Name)
			}
		case health.Unknown:
			unknown++
		}
	}
	var out string
	switch {
	case len(broken) > 0:
		out = "The path breaks at: " + strings.Join(broken, ", ") + "."
	case unknown == 1:
		out = "The objects show no blocker, but 1 check couldn't tell (?)."
	case unknown > 1:
		out = fmt.Sprintf("The objects show no blocker, but %d checks couldn't tell (?).", unknown)
	default:
		out = "The objects show no blocker."
	}
	return out + `
Can't see from the API: the CNI and its own policies (Calico, Cilium), whether it enforces
NetworkPolicy, cloud firewalls, MTU, kube-proxy's rules, service meshes, and the app itself.
`
}
