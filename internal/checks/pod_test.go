package checks

import (
	"strings"
	"testing"

	"github.com/sakshitposting-irl/kube-lost/internal/health"
	"github.com/sakshitposting-irl/kube-lost/internal/snapshot"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func testPod(name string, phase corev1.PodPhase, ip string, ready corev1.ConditionStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: name},
		Spec:       corev1.PodSpec{NodeName: "n1"},
		Status: corev1.PodStatus{Phase: phase, PodIP: ip,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}},
	}
}

func TestCheckPod(t *testing.T) {
	cases := []struct {
		name string
		pod  *corev1.Pod
		want health.Status
		text string
	}{
		{"ready", testPod("a", corev1.PodRunning, "10.0.0.1", corev1.ConditionTrue), health.Pass, "web/a: 10.0.0.1 on node n1, Running, Ready"},
		{"not ready is a note", testPod("a", corev1.PodRunning, "10.0.0.1", corev1.ConditionFalse), health.Pass, "not Ready"},
		{"pending", testPod("a", corev1.PodPending, "", corev1.ConditionFalse), health.Fail, "Pending"},
		{"no IP", testPod("a", corev1.PodRunning, "", corev1.ConditionFalse), health.Fail, "no IP yet"},
		{"finished pod keeps its IP", testPod("a", corev1.PodSucceeded, "10.0.0.1", corev1.ConditionFalse), health.Fail, "Succeeded"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if r := checkPod("pod A", c.pod); r.Status != c.want || !strings.Contains(r.Summary, c.text) {
				t.Errorf("got %s %q", r.Status.Symbol(), r.Summary)
			}
		})
	}
}

func TestPathSkippedWhenAPodIsDown(t *testing.T) {
	rs := Run(&snapshot.Snapshot{
		A: testPod("a", corev1.PodRunning, "10.0.0.1", corev1.ConditionTrue),
		B: testPod("b", corev1.PodPending, "", corev1.ConditionFalse),
	})
	if last := rs[len(rs)-1]; last.Status != health.Skipped {
		t.Errorf("last result = %+v, want skipped", last)
	}
}
