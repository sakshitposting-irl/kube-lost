// kubectl-lost: find where the path between two pods breaks.
//
// For now only the bare run exists (ADR 0006): check cluster DNS and kube-proxy,
// print one line each, then print the help.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"kubectl-lost/internal/config"
	"kubectl-lost/internal/health"

	"github.com/spf13/cobra"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const budget = 3 * time.Second

const help = `kubectl lost: find where the path between two pods breaks.

Usage:
  kubectl lost                               check cluster DNS and kube-proxy
  kubectl lost <ns>/<pod-a> <ns>/<pod-b>     diagnose A -> B (not implemented yet)

Flags:
  -h, --help            show this help without touching the cluster

kubectl's global flags work as usual (--context, --kubeconfig, -n, --as, ...);
see ` + "`kubectl options`" + `.

Per-context overrides for where DNS and kube-proxy live: ~/.kube/lost.yaml
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run returns the exit code: 0 nothing failed, 1 a check failed, 2 the tool errored (ADR 0003).
func run(args []string, stdout, stderr io.Writer) int {
	// kubectl's global flags (--context, --kubeconfig, -n, --as, ...), per ADR 0001.
	kubeFlags := genericclioptions.NewConfigFlags(true)

	code := 0
	cmd := &cobra.Command{
		Use:           "kubectl lost [<ns>/<pod-a> <ns>/<pod-b>]",
		Args:          cobra.ArbitraryArgs, // counted in RunE, so a wrong count prints our help
		SilenceErrors: true,                // we print errors and pick the exit code ourselves
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			switch len(args) {
			case 0:
				code = bareRun(kubeFlags.ToRawKubeConfigLoader(), *kubeFlags.Context, stdout)
				fmt.Fprint(stdout, "\n"+help)
			case 2:
				fmt.Fprintln(stderr, "kubectl lost <pod-a> <pod-b> is not implemented yet; run `kubectl lost` to check DNS and kube-proxy")
				code = 2
			default:
				fmt.Fprint(stderr, help)
				code = 2
			}
			return nil
		},
	}
	kubeFlags.AddFlags(cmd.Flags())
	cmd.SetArgs(args)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	// -h / --help: help only, no cluster (ADR 0006).
	cmd.SetHelpFunc(func(c *cobra.Command, _ []string) { fmt.Fprint(c.OutOrStdout(), help) })

	if err := cmd.Execute(); err != nil {
		// Flag parse errors, e.g. "unknown flag: --probe".
		fmt.Fprintf(stderr, "error: %v\n\n%s", err, help)
		return 2
	}
	return code
}

// bareRun checks cluster DNS and kube-proxy within the time budget and prints one line
// each. It returns 1 if either check failed, 2 if ~/.kube/lost.yaml can't be read
// (a tool error, ADR 0003), else 0. Unreachable clusters print "?".
// kubeContext is the --context flag, "" for the kubeconfig's current context.
func bareRun(cc clientcmd.ClientConfig, kubeContext string, w io.Writer) int {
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
		return 2
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintf(w, "✗ %-11s %v\n", "config", err)
		return 2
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
