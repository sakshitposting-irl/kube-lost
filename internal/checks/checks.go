// Package checks diagnoses the path from pod A to pod B. Every check is a pure function
// over a snapshot (ADR 0003): no API calls, so each can be tested without a cluster.
package checks

import (
	"fmt"

	"kubectl-lost/internal/health"
	"kubectl-lost/internal/snapshot"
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
