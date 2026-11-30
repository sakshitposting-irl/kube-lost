package health

import (
	"fmt"
	"io"

	corev1 "k8s.io/api/core/v1"
)

// Status is the outcome of one check (ADR 0003).
type Status int

const (
	Pass Status = iota
	Unknown
	Fail
)

func (s Status) Symbol() string {
	switch s {
	case Pass:
		return "✓"
	case Fail:
		return "✗"
	}
	return "?"
}

// Result is one line of output, plus an optional fix under it.
type Result struct {
	Name    string
	Status  Status
	Summary string
	Fix     string
}

// Render prints one line per result, with the fix indented under it.
func Render(w io.Writer, rs []Result) {
	for _, r := range rs {
		fmt.Fprintf(w, "%s %-11s %s\n", r.Status.Symbol(), r.Name, r.Summary)
		if r.Fix != "" {
			fmt.Fprintf(w, "  %-11s fix: %s\n", "", r.Fix)
		}
	}
}

func pass(name, summary string) Result {
	return Result{Name: name, Status: Pass, Summary: summary}
}

func unknown(name, summary, fix string) Result {
	return Result{Name: name, Status: Unknown, Summary: summary, Fix: fix}
}

func fail(name, summary, fix string) Result {
	return Result{Name: name, Status: Fail, Summary: summary, Fix: fix}
}

func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

func nodeReady(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}
