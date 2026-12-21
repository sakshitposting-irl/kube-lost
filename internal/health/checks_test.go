package health

import (
	"context"
	"strings"
	"testing"

	"github.com/sakshitposting-irl/kube-lost/internal/config"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

// --- fixtures ---

func dnsSvc() *corev1.Service {
	s := svc("kube-system", "kube-dns", dnsLabel)
	s.Spec.Selector = dnsLabel
	return s
}

type ep struct {
	pod   string
	ready *bool // nil = ready, per the API
}

var yes, no = ptr(true), ptr(false)

func ptr(b bool) *bool { return &b }

func slice(name string, eps ...ep) *discoveryv1.EndpointSlice {
	s := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "kube-system", Name: name,
			Labels: map[string]string{discoveryv1.LabelServiceName: "kube-dns"},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
	}
	for i, e := range eps {
		s.Endpoints = append(s.Endpoints, discoveryv1.Endpoint{
			Addresses:  []string{name + "-" + string(rune('a'+i))},
			Conditions: discoveryv1.EndpointConditions{Ready: e.ready},
			TargetRef:  &corev1.ObjectReference{Kind: "Pod", Namespace: "kube-system", Name: e.pod},
		})
	}
	return s
}

func node(name string, ready bool) *corev1.Node {
	st := corev1.ConditionFalse
	if ready {
		st = corev1.ConditionTrue
	}
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: st}}},
	}
}

func proxyPod(ns, name, nodeName string, labels map[string]string, ready bool) *corev1.Pod {
	st := corev1.ConditionFalse
	if ready {
		st = corev1.ConditionTrue
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels},
		Spec:       corev1.PodSpec{NodeName: nodeName},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: st}}},
	}
}

var (
	dsLabel     = map[string]string{"k8s-app": "kube-proxy"}
	staticLabel = map[string]string{"component": "kube-proxy"}
)

// --- tests ---

type checkCase struct {
	name     string
	objs     []runtime.Object
	want     Status
	contains string
}

func runCases(t *testing.T, cases []checkCase, check func(*fake.Clientset) Result) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := check(fake.NewClientset(c.objs...))
			if r.Status != c.want || !strings.Contains(r.Summary, c.contains) {
				t.Errorf("got %s %q (fix %q), want %s containing %q",
					r.Status.Symbol(), r.Summary, r.Fix, c.want.Symbol(), c.contains)
			}
		})
	}
}

func TestCheckDNS(t *testing.T) {
	runCases(t, []checkCase{
		{"all ready", []runtime.Object{dnsSvc(), slice("s1", ep{"coredns-1", yes}, ep{"coredns-2", nil})}, Pass, "2/2 endpoints ready"},
		{"degraded", []runtime.Object{dnsSvc(), slice("s1", ep{"coredns-1", yes}, ep{"coredns-2", no})}, Pass, "1/2 endpoints ready (degraded)"},
		{"none ready (CoreDNS crashlooping)", []runtime.Object{dnsSvc(), slice("s1", ep{"coredns-1", no}, ep{"coredns-2", no})}, Fail, "0/2 endpoints ready"},
		{"no endpoints (scaled to 0)", []runtime.Object{dnsSvc(), slice("s1")}, Fail, "no endpoints"},
		{"no slices at all", []runtime.Object{dnsSvc()}, Fail, "no endpoints"},
		{"dual-stack: same pods in two slices count once", []runtime.Object{dnsSvc(),
			slice("v4", ep{"coredns-1", yes}, ep{"coredns-2", yes}),
			slice("v6", ep{"coredns-1", yes}, ep{"coredns-2", yes})}, Pass, "2/2 endpoints ready"},
		{"no DNS Service", nil, Unknown, "no cluster DNS Service found"},
	}, func(cs *fake.Clientset) Result { return CheckDNS(context.Background(), cs, nil) })

	runCases(t, []checkCase{
		{"configured Service missing", []runtime.Object{dnsSvc()}, Fail, "net-system/coredns: configured in lost.yaml but not found"},
	}, func(cs *fake.Clientset) Result {
		return CheckDNS(context.Background(), cs, &config.DNS{Service: "net-system/coredns"})
	})
}

func TestCheckKubeProxy(t *testing.T) {
	runCases(t, []checkCase{
		{"DaemonSet on every node", []runtime.Object{
			node("n1", true), node("n2", true),
			proxyPod("kube-system", "kp-1", "n1", dsLabel, true),
			proxyPod("kube-system", "kp-2", "n2", dsLabel, true),
		}, Pass, "running on 2/2 Ready nodes (k8s-app=kube-proxy)"},
		{"static pods (GKE)", []runtime.Object{
			node("n1", true),
			proxyPod("kube-system", "kube-proxy-n1", "n1", staticLabel, true),
		}, Pass, "running on 1/1 Ready nodes (component=kube-proxy)"},
		{"missing on one node", []runtime.Object{
			node("n1", true), node("n2", true),
			proxyPod("kube-system", "kp-1", "n1", dsLabel, true),
		}, Fail, "1/2 Ready nodes; not running on n2"},
		{"crashlooping on one node", []runtime.Object{
			node("n1", true), node("n2", true),
			proxyPod("kube-system", "kp-1", "n1", dsLabel, true),
			proxyPod("kube-system", "kp-2", "n2", dsLabel, false),
		}, Fail, "not running on n2"},
		{"NotReady node is ignored", []runtime.Object{
			node("n1", true), node("n2", false),
			proxyPod("kube-system", "kp-1", "n1", dsLabel, true),
		}, Pass, "running on 1/1 Ready nodes"},
		{"no kube-proxy (Cilium / k3s)", []runtime.Object{node("n1", true)}, Unknown, "no kube-proxy pods found"},
	}, func(cs *fake.Clientset) Result { return CheckKubeProxy(context.Background(), cs, nil) })

	override := &config.KubeProxy{Namespace: "net-system", Selector: "app=proxy"}
	runCases(t, []checkCase{
		{"configured: found", []runtime.Object{
			node("n1", true),
			proxyPod("net-system", "p-1", "n1", map[string]string{"app": "proxy"}, true),
		}, Pass, "running on 1/1 Ready nodes (app=proxy)"},
		{"configured: nothing matches, no fallback to default labels", []runtime.Object{
			node("n1", true),
			proxyPod("kube-system", "kp-1", "n1", dsLabel, true),
		}, Fail, "no pods match app=proxy in namespace net-system (configured in lost.yaml)"},
	}, func(cs *fake.Clientset) Result { return CheckKubeProxy(context.Background(), cs, override) })
}

func TestShortList(t *testing.T) {
	if got := shortList([]string{"a", "b", "c"}, 2); got != "a, b (+1 more)" {
		t.Errorf("got %q", got)
	}
}
