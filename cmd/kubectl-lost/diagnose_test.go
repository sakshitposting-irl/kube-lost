package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/sakshitposting-irl/kube-lost/internal/config"
	"github.com/sakshitposting-irl/kube-lost/internal/snapshot"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestDiagnose(t *testing.T) {
	pod := func(ns, name, ip string, phase corev1.PodPhase) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
			Status:     corev1.PodStatus{Phase: phase, PodIP: ip},
		}
	}
	cs := fake.NewClientset(
		pod("web", "a", "10.0.0.1", corev1.PodRunning),
		pod("payments", "b", "10.0.0.2", corev1.PodRunning),
		pod("payments", "pending", "", corev1.PodPending),
	)
	cases := []struct {
		name, b          string
		wantCode         int
		wantOut, wantErr string
	}{
		{"unknowns don't fail the run", "payments/b", 0, "web/a -> payments/b", ""},
		{"never claims the path works", "payments/b", 0, "Can't see from the API", ""},
		{"a broken pod exits 1", "payments/pending", 1, "The path breaks at: pod B.", ""},
		{"a missing pod exits 2", "payments/nope", 2, "", "error: pod payments/nope not found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := snapshot.ParseRef(c.b)
			if err != nil {
				t.Fatal(err)
			}
			var out, errb bytes.Buffer
			req := snapshot.Request{A: snapshot.Ref{Namespace: "web", Name: "a"}, B: b}
			if code := diagnose(context.Background(), cs, config.Context{}, req, &out, &errb); code != c.wantCode {
				t.Errorf("exit code = %d, want %d", code, c.wantCode)
			}
			check(t, "stdout", out.String(), c.wantOut)
			check(t, "stderr", errb.String(), c.wantErr)
		})
	}
}
