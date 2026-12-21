package health

import (
	"context"
	"errors"
	"testing"

	"github.com/sakshitposting-irl/kube-lost/internal/config"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func svc(ns, name string, labels map[string]string) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels}}
}

var dnsLabel = map[string]string{"k8s-app": "kube-dns"}

func TestFindDNSService(t *testing.T) {
	cases := []struct {
		name    string
		objs    []runtime.Object
		want    string // "ns/name", or "" for not found
		wantErr bool
	}{
		{
			name: "kubeadm: kube-system/kube-dns",
			objs: []runtime.Object{svc("kube-system", "kube-dns", dnsLabel)},
			want: "kube-system/kube-dns",
		},
		{
			name: "kube-dns wins over another labelled Service",
			objs: []runtime.Object{
				svc("aaa", "other-dns", dnsLabel),
				svc("kube-system", "kube-dns", dnsLabel),
			},
			want: "kube-system/kube-dns",
		},
		{
			name: "RKE2: found by label",
			objs: []runtime.Object{svc("kube-system", "rke2-coredns-rke2-coredns", dnsLabel)},
			want: "kube-system/rke2-coredns-rke2-coredns",
		},
		{
			name: "several labelled: lowest namespace/name",
			objs: []runtime.Object{
				svc("zzz", "dns", dnsLabel),
				svc("dns", "b", dnsLabel),
				svc("dns", "a", dnsLabel),
			},
			want: "dns/a",
		},
		{
			name: "OpenShift: openshift-dns/dns-default",
			objs: []runtime.Object{svc("openshift-dns", "dns-default", nil)},
			want: "openshift-dns/dns-default",
		},
		{
			name: "unlabelled Service elsewhere is ignored",
			objs: []runtime.Object{svc("kube-system", "coredns", nil)},
			want: "",
		},
		{
			name: "nothing found",
			want: "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := FindDNSService(context.Background(), fake.NewClientset(c.objs...), nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			gotName := ""
			if got != nil {
				gotName = got.Namespace + "/" + got.Name
			}
			if gotName != c.want {
				t.Errorf("got %q, want %q", gotName, c.want)
			}
		})
	}
}

func TestFindDNSServiceForbidden(t *testing.T) {
	cs := fake.NewClientset()
	cs.PrependReactor("get", "services", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "kube-dns", nil)
	})

	got, err := FindDNSService(context.Background(), cs, nil)
	if !apierrors.IsForbidden(err) {
		t.Fatalf("want a Forbidden error, got svc=%v err=%v", got, err)
	}
}

func TestFindDNSServiceOverride(t *testing.T) {
	override := &config.DNS{Service: "net-system/coredns"}

	t.Run("configured Service exists: used even though kube-dns exists too", func(t *testing.T) {
		cs := fake.NewClientset(svc("kube-system", "kube-dns", dnsLabel), svc("net-system", "coredns", nil))
		got, err := FindDNSService(context.Background(), cs, override)
		if err != nil || got.Namespace+"/"+got.Name != "net-system/coredns" {
			t.Fatalf("got %v, err %v", got, err)
		}
	})

	t.Run("configured Service missing: error, no fallback to kube-dns", func(t *testing.T) {
		cs := fake.NewClientset(svc("kube-system", "kube-dns", dnsLabel))
		got, err := FindDNSService(context.Background(), cs, override)
		if !errors.Is(err, ErrConfiguredNotFound) || got != nil {
			t.Fatalf("want ErrConfiguredNotFound and no Service, got %v, err %v", got, err)
		}
		if want := "dns service net-system/coredns: configured in lost.yaml but not found"; err.Error() != want {
			t.Errorf("message = %q, want %q", err.Error(), want)
		}
	})
}
