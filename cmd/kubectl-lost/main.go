// kubectl-lost: find where the path between two pods breaks.
//
// For now only the bare run exists (ADR 0006): check cluster DNS and kube-proxy,
// print one line each, then print the help.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"kubectl-lost/internal/config"
	"kubectl-lost/internal/health"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const budget = 3 * time.Second

const help = `kubectl lost: find where the path between two pods breaks.

Usage:
  kubectl lost                               check cluster DNS and kube-proxy
  kubectl lost <ns>/<pod-a> <ns>/<pod-b>     diagnose A -> B (not implemented yet)

Flags:
  --context string      kube context to use (default: current context)
  --kubeconfig string   path to the kubeconfig file
  -h, --help            show this help without touching the cluster

Per-context overrides for where DNS and kube-proxy live: ~/.kube/lost.yaml
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run returns the exit code: 0 nothing failed, 1 a check failed, 2 the tool errored (ADR 0003).
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("kubectl-lost", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, help) }
	kubeContext := fs.String("context", "", "")
	kubeconfig := fs.String("kubeconfig", "", "")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0 // -h / --help: help only, no cluster (ADR 0006)
		}
		return 2
	}

	switch fs.NArg() {
	case 0:
		code := bareRun(*kubeconfig, *kubeContext, stdout)
		fmt.Fprint(stdout, "\n"+help)
		return code
	case 2:
		fmt.Fprintln(stderr, "kubectl lost <pod-a> <pod-b> is not implemented yet; run `kubectl lost` to check DNS and kube-proxy")
		return 2
	default:
		fmt.Fprint(stderr, help)
		return 2
	}
}

// bareRun checks cluster DNS and kube-proxy within the time budget and prints one line
// each. It returns 1 if either check failed, else 0. Unreachable clusters print "?".
func bareRun(kubeconfig, kubeContext string, w io.Writer) int {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = kubeconfig
	cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: kubeContext})

	raw, err := cc.RawConfig()
	if err != nil {
		fmt.Fprintf(w, "? %-11s can't read kubeconfig: %v\n", "cluster", err)
		return 0
	}
	contextName := kubeContext
	if contextName == "" {
		contextName = raw.CurrentContext
	}

	restCfg, err := cc.ClientConfig()
	if err != nil {
		fmt.Fprintf(w, "? %-11s can't use context %q: %v\n", "cluster", contextName, err)
		return 0
	}
	fmt.Fprintf(w, "cluster: %s (%s)\n\n", contextName, restCfg.Host)

	path, err := config.DefaultPath()
	if err != nil {
		fmt.Fprintf(w, "✗ %-11s %v\n", "config", err)
		return 1
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintf(w, "✗ %-11s %v\n", "config", err)
		return 1
	}
	overrides := cfg.For(contextName)

	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	restCfg.Timeout = budget
	cs, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		fmt.Fprintf(w, "? %-11s %v\n", "cluster", err)
		return 0
	}

	// One cheap call first, so an unreachable cluster is one clear line, not two
	// "can't list" errors.
	if err := cs.Discovery().RESTClient().Get().AbsPath("/version").Do(ctx).Error(); err != nil {
		fmt.Fprintf(w, "? %-11s unreachable: %v\n", "cluster", err)
		return 0
	}

	// Both checks share the budget and run side by side.
	dns, kp := make(chan health.Result, 1), make(chan health.Result, 1)
	go func() { dns <- health.CheckDNS(ctx, cs, overrides.DNS) }()
	go func() { kp <- health.CheckKubeProxy(ctx, cs, overrides.KubeProxy) }()
	results := []health.Result{<-dns, <-kp}

	health.Render(w, results)
	for _, r := range results {
		if r.Status == health.Fail {
			return 1
		}
	}
	return 0
}
