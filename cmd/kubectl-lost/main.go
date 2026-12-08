// kubectl-lost: find where the path between two pods breaks.
//
// For now only the bare run exists (ADR 0006): check cluster DNS and kube-proxy,
// print one line each, then print the help.
//
// How it becomes "kubectl lost": kubectl treats any executable on $PATH named
// kubectl-<name> as a plugin, so typing "kubectl lost ..." runs this binary with "..."
// as its arguments.
//
// Flow of a bare run:
//
//	main -> run (parse flags with Cobra) -> bareRun
//	  bareRun: read kubeconfig -> load ~/.kube/lost.yaml -> build a client
//	           -> ping the API server -> CheckDNS + CheckKubeProxy in parallel
//	           -> print the results -> pick the exit code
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

// budget is the total time a bare run may spend talking to the cluster. Every API call
// shares it, so a slow or dead cluster answers "?" in ~3s instead of hanging.
const budget = 3 * time.Second

// help is printed after a bare run, for -h/--help, and on a wrong number of arguments.
// It's a hand-written string rather than Cobra's generated help, so the output stays
// short and exactly as designed.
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

// main is kept tiny on purpose: all the logic is in run, which takes its arguments and
// output streams as parameters, so tests can call it and inspect what it printed
// without starting a process (see main_test.go). os.Args[0] is the program name, so
// [1:] is just the user's arguments.
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run returns the exit code: 0 nothing failed, 1 a check failed, 2 the tool errored (ADR 0003).
func run(args []string, stdout, stderr io.Writer) int {
	// kubectl's global flags (--context, --kubeconfig, -n, --as, ...), per ADR 0001.
	// ConfigFlags is the same struct kubectl itself uses: it defines those flags and
	// later turns their values into a client config. true = also add the flags that
	// pick a kubeconfig file and context (not only the per-request ones like --as).
	kubeFlags := genericclioptions.NewConfigFlags(true)

	// code is the exit code. RunE below sets it; Cobra only lets RunE return an error,
	// so the closure writes the number here and run returns it at the end.
	code := 0
	cmd := &cobra.Command{
		Use:           "kubectl lost [<ns>/<pod-a> <ns>/<pod-b>]",
		Args:          cobra.ArbitraryArgs, // counted in RunE, so a wrong count prints our help
		SilenceErrors: true,                // we print errors and pick the exit code ourselves
		SilenceUsage:  true,
		// RunE runs after Cobra has parsed the flags; args holds what's left over
		// (the positional arguments, i.e. the pod names).
		RunE: func(cmd *cobra.Command, args []string) error {
			switch len(args) {
			case 0:
				// ToRawKubeConfigLoader reads the kubeconfig with the flag values
				// applied (--kubeconfig, --context, ...), like kubectl does.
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
	kubeFlags.AddFlags(cmd.Flags()) // register --context, --kubeconfig, -n, ... on our command
	cmd.SetArgs(args)               // parse these instead of os.Args, so tests can pass their own
	cmd.SetOut(stdout)              // send Cobra's own output to our writers too
	cmd.SetErr(stderr)
	// -h / --help: help only, no cluster (ADR 0006).
	cmd.SetHelpFunc(func(c *cobra.Command, _ []string) { fmt.Fprint(c.OutOrStdout(), help) })

	// Execute parses the flags, then calls RunE (or the help func for -h/--help).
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
//
// Cluster problems before the checks start (no kubeconfig, bad context, unreachable API
// server) print "?" and return 0: we couldn't check, so nothing is known to have failed.
func bareRun(cc clientcmd.ClientConfig, kubeContext string, w io.Writer) int {
	// RawConfig is the kubeconfig file as written (all contexts, clusters, users). We
	// only need it to learn the name of the current context.
	raw, err := cc.RawConfig()
	if err != nil {
		fmt.Fprintf(w, "? %-11s can't read kubeconfig: %v\n", "cluster", err)
		return 0
	}
	contextName := kubeContext
	if contextName == "" {
		contextName = raw.CurrentContext
	}

	// ClientConfig resolves the chosen context into what a client needs to connect:
	// the API server URL (restCfg.Host), credentials and TLS settings.
	restCfg, err := cc.ClientConfig()
	if err != nil {
		fmt.Fprintf(w, "? %-11s can't use context %q: %v\n", "cluster", contextName, err)
		return 0
	}
	fmt.Fprintf(w, "cluster: %s (%s)\n\n", contextName, restCfg.Host)

	// Our own config: per-context overrides for clusters where DNS or kube-proxy live
	// somewhere unusual. A missing file is fine; a broken one is a tool error (exit 2).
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
	overrides := cfg.For(contextName) // empty if this context has none: discover everything

	// ctx carries the deadline: every API call below is given ctx and gives up when the
	// budget runs out. cancel frees the timer when bareRun returns.
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	restCfg.Timeout = budget // also cap each single HTTP request, as a second safety net
	// cs (a "clientset") is the typed Kubernetes client: cs.CoreV1().Pods(ns).List(...)
	// and so on. Creating it doesn't contact the cluster yet.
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
	// Each runs in its own goroutine and sends its Result on its own channel. Reading
	// <-dns then <-kp waits for both, and keeps the output order fixed (dns first)
	// whichever finishes first. Buffer size 1 lets a goroutine send and exit even
	// before we read.
	dns, kp := make(chan health.Result, 1), make(chan health.Result, 1)
	go func() { dns <- health.CheckDNS(ctx, cs, overrides.DNS) }()
	go func() { kp <- health.CheckKubeProxy(ctx, cs, overrides.KubeProxy) }()
	results := []health.Result{<-dns, <-kp}

	health.Render(w, results)
	// Exit 1 if any check failed (✗). "?" (Unknown) doesn't count as a failure.
	for _, r := range results {
		if r.Status == health.Fail {
			return 1
		}
	}
	return 0
}
