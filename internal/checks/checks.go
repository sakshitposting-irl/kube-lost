// Package checks diagnoses the path from pod A to pod B. Every check is a pure function
// over a snapshot (ADR 0003): no API calls, so each can be tested without a cluster.
package checks

import (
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
	services, _ := checkServices(s)
	return append(results, services...)
}
