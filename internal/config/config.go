// Package config loads per-context overrides from ~/.kube/lost.yaml (ADR 0007).
//
// Most clusters need no config: the checks find DNS and kube-proxy on their own. The
// file is for clusters where they live somewhere unusual. Example:
//
//	contexts:
//	  my-cluster:             # a kube context name, as in ~/.kube/config
//	    dns:
//	      service: kube-system/coredns
//	    kubeProxy:
//	      namespace: kube-system
//	      selector: app=kube-proxy
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/yaml"
)

// Config is the whole file. Overrides are keyed by kube context name.
//
// The types mirror the file, one per level (values from the package example):
//
//	Config            → the whole file
//	└─ Contexts       → map: "my-cluster" → Context
//	   └─ Context
//	      ├─ DNS        → Service "kube-system/coredns"
//	      └─ KubeProxy  → Namespace "kube-system", Selector "app=kube-proxy"
//
// The `json:"..."` tags give each field's key in the file. sigs.k8s.io/yaml turns YAML
// into JSON and then decodes it, so YAML files still use json tags (like Kubernetes
// objects do).
type Config struct {
	Contexts map[string]Context `json:"contexts"`
}

// Context holds the overrides for one cluster. A nil field means "discover it".
// The fields are pointers so "not set in the file" (nil) is different from "set but
// empty".
type Context struct {
	DNS       *DNS       `json:"dns,omitempty"`
	KubeProxy *KubeProxy `json:"kubeProxy,omitempty"`
}

// DNS points at the Service cluster DNS sits behind, as "<namespace>/<name>".
type DNS struct {
	Service string `json:"service"`
}

// KubeProxy says where kube-proxy pods are. An empty Namespace means all namespaces.
type KubeProxy struct {
	Namespace string `json:"namespace,omitempty"`
	Selector  string `json:"selector"`
}

// DefaultPath is ~/.kube/lost.yaml.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".kube", "lost.yaml"), nil
}

// Load reads and validates the file at path. A missing file is not an error: it
// returns an empty Config, which means "discover everything".
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	// errors.Is looks through wrapped errors, so this catches "file not found" whatever
	// extra detail os.ReadFile added around it.
	if errors.Is(err, fs.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	// Strict: an unknown key (e.g. a typo like "kubeProxi") is an error instead of being
	// silently ignored, so a misspelled override can't quietly do nothing. Keys are
	// matched ignoring case, though: "kubeproxy" is read as kubeProxy.
	if err := yaml.UnmarshalStrict(data, &c); err != nil {
		// %w wraps err (errors.Is still sees it) and prefixes the file path.
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

// For returns the overrides for one kube context; empty when it has none.
func (c *Config) For(context string) Context {
	// Reading a missing key from a Go map (even a nil map) gives the zero value: a
	// Context with both fields nil, i.e. "discover everything".
	return c.Contexts[context]
}

// Ref splits the configured service into namespace and name. Only valid after Load.
func (d *DNS) Ref() (namespace, name string) {
	// strings.Cut splits at the first "/": "kube-system/kube-dns" -> "kube-system",
	// "kube-dns". validate already made sure the "/" is there, so ok is ignored.
	namespace, name, _ = strings.Cut(d.Service, "/")
	return namespace, name
}

// validate checks the values the YAML decoder can't: the shape of dns.service and that
// kubeProxy.selector is a valid label selector. Catching these at load time gives one
// clear error naming the bad key, instead of a confusing failure inside a check.
func (c *Config) validate() error {
	for name, ctx := range c.Contexts {
		if d := ctx.DNS; d != nil {
			ns, n, ok := strings.Cut(d.Service, "/")
			if !ok || ns == "" || n == "" || strings.Contains(n, "/") {
				return fmt.Errorf("contexts.%s.dns.service: want <namespace>/<name>, got %q", name, d.Service)
			}
		}
		if kp := ctx.KubeProxy; kp != nil {
			if kp.Selector == "" {
				return fmt.Errorf("contexts.%s.kubeProxy.selector: required", name)
			}
			// labels.Parse is the same parser kubectl uses for -l, so anything that
			// works with "kubectl get pods -l ..." works here.
			if _, err := labels.Parse(kp.Selector); err != nil {
				return fmt.Errorf("contexts.%s.kubeProxy.selector: %w", name, err)
			}
		}
	}
	return nil
}
