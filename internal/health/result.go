package health

import (
	"fmt"
	"io"

	corev1 "k8s.io/api/core/v1"
)

// Status is the outcome of one check (ADR 0003).
//
//	Pass    ✓  checked, works
//	Unknown ?  couldn't check (no permission, not found, cluster unreachable)
//	Fail    ✗  checked, broken; makes the tool exit 1
//	Skipped -  not applicable, or pointless because an earlier check failed
type Status int

// iota counts up from 0 within a const block: Pass=0, Unknown=1, Fail=2, Skipped=3.
const (
	Pass Status = iota
	Unknown
	Fail
	Skipped
)

// Symbol is the character printed at the start of a result line.
func (s Status) Symbol() string {
	switch s {
	case Pass:
		return "✓"
	case Fail:
		return "✗"
	case Skipped:
		return "-"
	}
	return "?"
}

// Result is one line of output, plus an optional fix under it. For example:
//
//	✗ dns         kube-system/kube-dns: 0/2 endpoints ready
//	              fix: kubectl -n kube-system get pods -l k8s-app=kube-dns
type Result struct {
	Name    string // which check: "dns", "kube-proxy"
	Status  Status
	Summary string   // what was found
	Details []string // the reasons, one per line; often empty
	Fix     string   // a next step for the user, often a kubectl command; "" for none
}

// Render prints one line per result, with the reasons and the fix indented under it.
func Render(w io.Writer, rs []Result) {
	for _, r := range rs {
		// %-11s pads the name to 11 characters, so the summaries line up in a column.
		fmt.Fprintf(w, "%s %-11s %s\n", r.Status.Symbol(), r.Name, r.Summary)
		for _, d := range r.Details {
			fmt.Fprintf(w, "  %-11s %s\n", "", d)
		}
		if r.Fix != "" {
			fmt.Fprintf(w, "  %-11s fix: %s\n", "", r.Fix)
		}
	}
}

// AnyFailed reports whether any check is ✗, which makes the tool exit 1. "?" doesn't count.
func AnyFailed(rs []Result) bool {
	for _, r := range rs {
		if r.Status == Fail {
			return true
		}
	}
	return false
}

// pass, unknown and fail are shorthands the checks use to build a Result. A passing
// check needs no fix, so pass doesn't take one.
func pass(name, summary string) Result {
	return Result{Name: name, Status: Pass, Summary: summary}
}

func unknown(name, summary, fix string) Result {
	return Result{Name: name, Status: Unknown, Summary: summary, Fix: fix}
}

func fail(name, summary, fix string) Result {
	return Result{Name: name, Status: Fail, Summary: summary, Fix: fix}
}

// PodReady reports whether a pod's Ready condition is True. Kubernetes keeps a list of
// conditions in each object's status (Ready, PodScheduled, ...), each True, False or
// Unknown. A pod is Ready when all its containers pass their readiness probes; only
// Ready pods get traffic from a Service. A pod without the condition yet isn't Ready.
func PodReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// nodeReady is the same for a node: Ready means the kubelet on it is healthy and
// reporting in.
func nodeReady(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}
