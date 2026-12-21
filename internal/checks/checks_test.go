package checks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sakshitposting-irl/kube-lost/internal/health"
	"github.com/sakshitposting-irl/kube-lost/internal/snapshot"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
	k8stesting "k8s.io/client-go/testing"
)

// load reads fixture files into objects. Later files replace objects of earlier ones
// with the same kind/namespace/name, or add new ones (ADR 0005).
func load(t *testing.T, files ...string) []runtime.Object {
	t.Helper()
	var order []string
	byKey := map[string]runtime.Object{}
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join("testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		for _, doc := range strings.Split(string(data), "\n---\n") {
			obj, gvk, err := scheme.Codecs.UniversalDeserializer().Decode([]byte(doc), nil, nil)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			m, _ := meta.Accessor(obj)
			key := gvk.Kind + "/" + m.GetNamespace() + "/" + m.GetName()
			if _, seen := byKey[key]; !seen {
				order = append(order, key)
			}
			byKey[key] = obj
		}
	}
	var objs []runtime.Object
	for _, k := range order {
		objs = append(objs, byKey[k])
	}
	return objs
}

func request(port int32) snapshot.Request {
	return snapshot.Request{
		A: snapshot.Ref{Namespace: "web", Name: "web"}, B: snapshot.Ref{Namespace: "payments", Name: "api"}, Port: port,
	}
}

type want struct {
	check  string // Result.Name
	status health.Status
	text   string // substring of the summary, details or fix
}

type pathCase struct {
	name   string
	files  []string // on top of base.yaml
	port   int32
	forbid string // a resource that can't be listed
	want   []want
}

// runPath gathers a snapshot of the fixtures and runs all checks. Every ✗ and ? must be
// one the case expects, so a fixture that breaks something else is caught too.
func runPath(t *testing.T, cases []pathCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cs := fake.NewClientset(load(t, append([]string{"base.yaml"}, c.files...)...)...)
			if c.forbid != "" {
				cs.PrependReactor("list", c.forbid, func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: c.forbid}, "", nil)
				})
			}
			s, err := snapshot.Gather(context.Background(), cs, request(c.port))
			if err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			results := Run(s)
			health.Render(&out, results)

			matches := func(r health.Result, w want) bool {
				text := strings.Join(append([]string{r.Summary, r.Fix}, r.Details...), "\n")
				return r.Name == w.check && r.Status == w.status && strings.Contains(text, w.text)
			}
			for _, w := range c.want {
				found := false
				for _, r := range results {
					found = found || matches(r, w)
				}
				if !found {
					t.Errorf("no %s %s containing %q in:\n%s", w.status.Symbol(), w.check, w.text, out.String())
				}
			}
			for _, r := range results {
				if r.Status != health.Fail && r.Status != health.Unknown {
					continue
				}
				expected := false
				for _, w := range c.want {
					expected = expected || matches(r, w)
				}
				if !expected {
					t.Errorf("unexpected %s %s: %s", r.Status.Symbol(), r.Name, r.Summary)
				}
			}
		})
	}
}

func TestServices(t *testing.T) {
	const pass, fail, unknown = health.Pass, health.Fail, health.Unknown
	runPath(t, []pathCase{
		{name: "healthy", want: []want{
			{"service", pass, "payments/api: 80 → 8080 (http), its only port"},
			{"endpoints", pass, "B is listed and ready"}}},
		{name: "wrong named port", files: []string{"svc-wrong-named-port.yaml"}, want: []want{
			{"service", fail, `targetPort "web"`}, {"service", fail, "8080 (http)"}}},
		{name: "undeclared port", files: []string{"svc-undeclared-port.yaml", "netpol-none.yaml"}, want: []want{
			{"service", unknown, "B doesn't declare 9999/TCP"}}},
		{name: "selector typo", files: []string{"svc-selector-typo.yaml"}, want: []want{
			{"service", unknown, "Service api also wants tier=frontend (B has backend)"}}},
		{name: "not ready", files: []string{"b-not-ready.yaml"}, want: []want{
			{"pod B", pass, "not Ready"}, {"endpoints", fail, "B is not Ready"}, {"endpoints", fail, "container api is not ready"}}},
		{name: "not listed", files: []string{"b-not-listed.yaml"}, want: []want{
			{"endpoints", fail, "isn't in its EndpointSlices"}}},
		{name: "local only, other node", files: []string{"svc-local-only.yaml"}, want: []want{
			{"endpoints", fail, "internalTrafficPolicy is Local"}}},
		{name: "--port exposed", port: 80, want: []want{{"service", pass, "80 → 8080 (http)"}}},
		{name: "--port not exposed", port: 8080, want: []want{
			{"service", fail, "no Service in front of B exposes port 8080; api has 80"}}},
		{name: "several ports, no --port", files: []string{"svc-two-ports.yaml"}, want: []want{
			{"service", pass, "80 → 8080"}, {"service", pass, "81 → 8080"}}},
		{name: "headless, no --port", files: []string{"svc-headless.yaml"}, want: []want{
			{"service", unknown, "A has to dial 8080"}}},
		{name: "headless, --port is the container port", port: 8080, files: []string{"svc-headless.yaml"}, want: []want{
			{"service", pass, "80 → 8080"}}},
		{name: "headless, --port is the Service port", port: 80, files: []string{"svc-headless.yaml"}, want: []want{
			{"service", fail, "headless, so dialling 80"}}},
		{name: "Services forbidden", forbid: "services", want: []want{{"service", unknown, "can't list Services"}}},
		{name: "EndpointSlices forbidden", forbid: "endpointslices", want: []want{{"endpoints", unknown, "can't list EndpointSlices"}}},
	})
}

func TestNetworkPolicies(t *testing.T) {
	const pass, fail, unknown = health.Pass, health.Fail, health.Unknown
	runPath(t, []pathCase{
		{name: "allowed on both sides", want: []want{
			{"egress", pass, "A → B on 8080/TCP: allowed by web/web-egress"},
			{"ingress", pass, "A → B on 8080/TCP: allowed by payments/api-ingress"}}},
		{name: "no policies", files: []string{"netpol-none.yaml"}, want: []want{
			{"egress", pass, "no NetworkPolicy restricts A's egress"},
			{"ingress", pass, "no NetworkPolicy restricts B's ingress"}}},
		{name: "policies add up", files: []string{"netpol-second-allows.yaml"}, want: []want{
			{"ingress", pass, "allowed by payments/api-ingress"}}},
		{name: "default deny", files: []string{"netpol-deny-ingress.yaml"}, want: []want{
			{"ingress", fail, "has no ingress rules"}}},
		{name: "egress blocked", files: []string{"netpol-egress-dns-only.yaml"}, want: []want{
			{"egress", fail, "wants namespace labels kubernetes.io/metadata.name=kube-system"}}},
		{name: "namespace label missing", files: []string{"ns-label-missing.yaml"}, want: []want{
			{"ingress", fail, "wants namespace labels team=web, but namespace web has kubernetes.io/metadata.name=web"}}},
		{name: "forgotten namespaceSelector", files: []string{"netpol-no-namespace-selector.yaml"}, want: []want{
			{"ingress", fail, "only allows pods in namespace payments, but A is in web"}}},
		{name: "wrong pod label", files: []string{"netpol-wrong-pod-label.yaml"}, want: []want{
			{"ingress", fail, "wants pod labels app=website, but A has app=web"}}},
		{name: "wrong port and protocol", files: []string{"netpol-wrong-port.yaml"}, want: []want{
			{"ingress", fail, "allows port 80, not 8080; allows UDP, not TCP"}}},
		{name: "port range", files: []string{"netpol-port-range.yaml"}, want: []want{{"ingress", pass, "allowed by"}}},
		{name: "ipBlock around a pod IP", files: []string{"netpol-ipblock-inside.yaml"}, want: []want{
			{"ingress", unknown, "depends on the CNI"}}},
		{name: "ipBlock except", files: []string{"netpol-ipblock-except.yaml"}, want: []want{
			{"ingress", fail, "doesn't cover A's IP 10.42.0.5"}}},
		{name: "A on hostNetwork", files: []string{"a-hostnetwork.yaml"}, want: []want{
			{"egress", unknown, "uses hostNetwork"}, {"ingress", unknown, "A uses hostNetwork"}, {"A's DNS", unknown, "uses hostNetwork"}}},
		{name: "unknown port", files: []string{"b-no-ports.yaml"}, want: []want{
			{"service", unknown, "no Service selects B"}, {"ingress", unknown, "the port is unknown"}}},
		{name: "unknown port, given with --port", port: 8080, files: []string{"b-no-ports.yaml"}, want: []want{
			{"service", unknown, "no Service selects B"}, {"ingress", pass, "allowed by"}}},
		{name: "policies forbidden", forbid: "networkpolicies", want: []want{
			{"egress", unknown, "can't list NetworkPolicies"}, {"ingress", unknown, "can't list NetworkPolicies"}, {"A's DNS", unknown, "can't list NetworkPolicies"}}},
		{name: "pod IP narrows down a Service failure", files: []string{"b-not-ready.yaml"}, want: []want{
			{"endpoints", fail, ""}, {"pod IP", pass, "the break is at the Service"}}},
	})
}

// Every way a namespace's labels can be unreadable ends in "?", not a verdict.
func TestUnreadableNamespaceLabels(t *testing.T) {
	cs := fake.NewClientset(load(t, "base.yaml")...)
	cs.PrependReactor("get", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "namespaces"}, "", nil)
	})
	s, err := snapshot.Gather(context.Background(), cs, request(0))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []direction{egress, ingress} {
		r := checkPolicies(s, dir, []target{{8080, "TCP"}})[0]
		if r.Status != health.Unknown || !strings.Contains(strings.Join(r.Details, "\n"), "can't read the labels") {
			t.Errorf("%s: got %s %q %q", dir, r.Status.Symbol(), r.Summary, r.Details)
		}
	}
}

func TestDNS(t *testing.T) {
	const pass, fail, unknown = health.Pass, health.Fail, health.Unknown
	runPath(t, []pathCase{
		{name: "healthy", want: []want{{"A's DNS", pass, "uses cluster DNS"}}},
		{name: "egress policy forgets DNS", files: []string{"netpol-egress-no-dns.yaml"}, want: []want{
			{"A's DNS", fail, "blocked from cluster DNS"}, {"A's DNS", fail, "wants namespace labels"}}},
		{name: "dnsPolicy Default", files: []string{"a-dns-default.yaml"}, want: []want{
			{"A's DNS", fail, "dnsPolicy is Default"}}},
		{name: "hostNetwork with ClusterFirst", files: []string{"a-dns-hostnetwork.yaml", "netpol-none.yaml"}, want: []want{
			{"A's DNS", fail, "ClusterFirstWithHostNet"}}},
		{name: "own nameservers", files: []string{"a-dns-none.yaml"}, want: []want{
			{"A's DNS", unknown, "1.1.1.1"}}},
		{name: "low ndots", files: []string{"a-dns-ndots.yaml"}, want: []want{
			{"A's DNS", pass, "ndots is 1"}}},
		{name: "bad DNS doesn't matter without a Service", files: []string{"a-dns-default.yaml", "b-no-ports.yaml"}, port: 8080, want: []want{
			{"service", unknown, ""}, {"A's DNS", health.Skipped, ""}}},
	})
}

func TestVerdict(t *testing.T) {
	r := func(name string, s health.Status) health.Result { return health.Result{Name: name, Status: s} }
	for want, rs := range map[string][]health.Result{
		"show no blocker":              {r("dns", health.Pass), r("path", health.Skipped)},
		"1 check couldn't tell":        {r("dns", health.Pass), r("egress", health.Unknown)},
		"breaks at: service, ingress.": {r("service", health.Fail), r("service", health.Fail), r("ingress", health.Fail), r("dns", health.Unknown)},
	} {
		got := Verdict(rs)
		if !strings.Contains(got, want) || !strings.Contains(got, "Can't see") {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}
