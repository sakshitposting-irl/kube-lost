// Package config loads per-context overrides from ~/.kube/lost.yaml (ADR 0007).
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
type Config struct {
	Contexts map[string]Context `json:"contexts"`
}

// Context holds the overrides for one cluster. A nil field means "discover it".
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
	if errors.Is(err, fs.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.UnmarshalStrict(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

// For returns the overrides for one kube context; empty when it has none.
func (c *Config) For(context string) Context {
	return c.Contexts[context]
}

// Ref splits the configured service into namespace and name. Only valid after Load.
func (d *DNS) Ref() (namespace, name string) {
	namespace, name, _ = strings.Cut(d.Service, "/")
	return namespace, name
}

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
			if _, err := labels.Parse(kp.Selector); err != nil {
				return fmt.Errorf("contexts.%s.kubeProxy.selector: %w", name, err)
			}
		}
	}
	return nil
}
