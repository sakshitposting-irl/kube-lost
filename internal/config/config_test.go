package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "lost.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := c.For("anything"); got.DNS != nil || got.KubeProxy != nil {
		t.Errorf("want no overrides, got %+v", got)
	}
}

func TestLoadValid(t *testing.T) {
	c, err := Load(write(t, `
contexts:
  prod-eu:
    dns:
      service: net-system/coredns
    kubeProxy:
      namespace: net-system
      selector: app=kube-proxy
  kind-dev:
    kubeProxy:
      selector: k8s-app in (kube-proxy, proxy)
`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	prod := c.For("prod-eu")
	if ns, name := prod.DNS.Ref(); ns != "net-system" || name != "coredns" {
		t.Errorf("dns ref = %s/%s", ns, name)
	}
	if prod.KubeProxy.Namespace != "net-system" || prod.KubeProxy.Selector != "app=kube-proxy" {
		t.Errorf("kubeProxy = %+v", prod.KubeProxy)
	}

	kind := c.For("kind-dev")
	if kind.DNS != nil {
		t.Errorf("kind-dev dns should be unset (discover), got %+v", kind.DNS)
	}
	if kind.KubeProxy.Namespace != "" {
		t.Errorf("empty namespace should stay empty (all namespaces)")
	}

	if other := c.For("not-listed"); other.DNS != nil || other.KubeProxy != nil {
		t.Errorf("unlisted context should have no overrides")
	}
}

func TestLoadInvalid(t *testing.T) {
	cases := []struct {
		name, body, wantErr string
	}{
		{"typo in key is rejected", "contexts:\n  c:\n    kube_proxy:\n      selector: a=b\n", "kube_proxy"},
		{"dns service without namespace", "contexts:\n  c:\n    dns:\n      service: coredns\n", "<namespace>/<name>"},
		{"dns service with extra slash", "contexts:\n  c:\n    dns:\n      service: a/b/c\n", "<namespace>/<name>"},
		{"kube-proxy without selector", "contexts:\n  c:\n    kubeProxy:\n      namespace: x\n", "selector: required"},
		{"bad selector", "contexts:\n  c:\n    kubeProxy:\n      selector: 'a in ('\n", "contexts.c.kubeProxy.selector"},
		{"not yaml", "contexts: [", "lost.yaml"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load(write(t, c.body))
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("want error containing %q, got %v", c.wantErr, err)
			}
		})
	}
}
