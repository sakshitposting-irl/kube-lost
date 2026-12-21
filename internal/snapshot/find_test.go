package snapshot

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestParseRef(t *testing.T) {
	for in, want := range map[string]Ref{"web/a": {"web", "a"}, "a": {"", "a"}} {
		if got, err := ParseRef(in); err != nil || got != want {
			t.Errorf("ParseRef(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "/a", "web/", "web/a/b"} {
		if _, err := ParseRef(in); err == nil {
			t.Errorf("ParseRef(%q) should fail", in)
		}
	}
}

func pod(ns, name string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
}

func TestGatherFindsPods(t *testing.T) {
	objs := []runtime.Object{pod("web", "a"), pod("payments", "b"), pod("staging", "dup"), pod("payments", "dup")}
	cases := []struct {
		name, a, b string
		scope      Scope
		forbidList bool
		wantErr    string // "" = found web/a and payments/b
	}{
		{name: "ns/pod", a: "web/a", b: "payments/b"},
		{name: "bare names are searched everywhere", a: "a", b: "b"},
		{name: "in several namespaces", a: "a", b: "dup", wantErr: "dup is in payments, staging; use ns/pod"},
		{name: "nowhere", a: "a", b: "nope", wantErr: "pod nope not found in any namespace"},
		{name: "ns/pod missing", a: "web/a", b: "web/b", wantErr: "pod web/b not found"},
		{name: "same pod", a: "a", b: "web/a", wantErr: "same pod"},
		{name: "-n looks only there", a: "a", b: "b", scope: Scope{"web", true}, wantErr: "pod web/b not found"},
		{name: "-n doesn't override ns/pod", a: "a", b: "payments/b", scope: Scope{"web", true}},
		{name: "list forbidden: context namespace", a: "a", b: "payments/b", scope: Scope{"web", false}, forbidList: true},
		{name: "list forbidden and not there", a: "a", b: "b", scope: Scope{"web", false}, forbidList: true, wantErr: "can't search all namespaces; use ns/pod"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cs := fake.NewClientset(objs...)
			if c.forbidList {
				cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", nil)
				})
			}
			a, _ := ParseRef(c.a)
			b, _ := ParseRef(c.b)
			s, err := Gather(context.Background(), cs, Request{A: a, B: b, Scope: c.scope})
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if s.A.Namespace != "web" || s.B.Namespace != "payments" {
				t.Errorf("found %s/%s and %s/%s", s.A.Namespace, s.A.Name, s.B.Namespace, s.B.Name)
			}
		})
	}
}
