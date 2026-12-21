// kubectl-lost: find where the path between two pods breaks.
//
// With no arguments (ADR 0006) it checks cluster DNS and kube-proxy, prints one line
// each, then prints the help. With two pods it also checks the path from A to B.
//
// How it becomes "kubectl lost": kubectl treats any executable on $PATH named
// kubectl-<name> as a plugin, so typing "kubectl lost ..." runs this binary with "..."
// as its arguments.
//
// Flow of a bare run:
//
//	main -> run (parse flags with Cobra) -> bareRun
//	  bareRun: connect (read kubeconfig -> load ~/.kube/lost.yaml -> build a client
//	           -> ping the API server) -> CheckDNS + CheckKubeProxy in parallel
//	           -> print the results -> pick the exit code
//
// Two pods go to diagnose instead: the same start, then snapshot.Gather (all remaining
// API calls) -> checks.Run (no API calls) -> print.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/sakshitposting-irl/kube-lost/internal/checks"
	"github.com/sakshitposting-irl/kube-lost/internal/config"
	"github.com/sakshitposting-irl/kube-lost/internal/health"
	"github.com/sakshitposting-irl/kube-lost/internal/snapshot"

	"github.com/spf13/cobra"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// budget is the total time a bare run may spend talking to the cluster. Every API call
// shares it, so a slow or dead cluster answers "?" in ~3s instead of hanging.
const budget = 3 * time.Second

// diagnoseBudget is the same for an A -> B run, which makes more calls and can't fall
// back to "?" when the pods themselves can't be read.
const diagnoseBudget = 10 * time.Second

// help is printed after a bare run, for -h/--help, and on a wrong number of arguments.
// It's a hand-written string rather than Cobra's generated help, so the output stays
// short and exactly as designed.
const help = `kubectl lost: find where the path between two pods breaks.

Usage:
  kubectl lost                               check cluster DNS and kube-proxy
  kubectl lost <ns>/<pod-a> <ns>/<pod-b>     diagnose A -> B

A bare <pod> is searched for in all namespaces, or only in -n's if given.

Flags:
      --port N          the port A dials: the Service's port, or B's container port
                        when no Service selects B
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
	var port int32
	var probe bool
	cmd := &cobra.Command{
		Use:           "kubectl lost [<ns>/<pod-a> <ns>/<pod-b>]",
		Args:          cobra.ArbitraryArgs, // counted in RunE, so a wrong count prints our help
		SilenceErrors: true,                // we print errors and pick the exit code ourselves
		SilenceUsage:  true,
		// RunE runs after Cobra has parsed the flags; args holds what's left over
		// (the positional arguments, i.e. the pod names).
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case probe: // ADR 0002
				fmt.Fprintln(stderr, "error: --probe is not implemented yet; without it the check is read-only")
				code = 2
			case cmd.Flags().Changed("port") && (port < 1 || port > 65535):
				fmt.Fprintf(stderr, "error: --port must be 1-65535, got %d\n", port)
				code = 2
			case cmd.Flags().Changed("port") && len(args) != 2:
				fmt.Fprint(stderr, "error: --port needs two pods\n\n"+help)
				code = 2
			case len(args) == 0:
				// ToRawKubeConfigLoader reads the kubeconfig with the flag values
				// applied (--kubeconfig, --context, ...), like kubectl does.
				code = bareRun(kubeFlags.ToRawKubeConfigLoader(), *kubeFlags.Context, stdout)
				fmt.Fprint(stdout, "\n"+help)
			case len(args) == 2:
				code = connectAndDiagnose(kubeFlags, args[0], args[1], port, stdout, stderr)
			default:
				fmt.Fprint(stderr, help)
				code = 2
			}
			return nil
		},
	}
	kubeFlags.AddFlags(cmd.Flags()) // register --context, --kubeconfig, -n, ... on our command
	cmd.Flags().Int32Var(&port, "port", 0, "")
	cmd.Flags().BoolVar(&probe, "probe", false, "")
	cmd.SetArgs(args)  // parse these instead of os.Args, so tests can pass their own
	cmd.SetOut(stdout) // send Cobra's own output to our writers too
	cmd.SetErr(stderr)
	// -h / --help: help only, no cluster (ADR 0006).
	cmd.SetHelpFunc(func(c *cobra.Command, _ []string) { fmt.Fprint(c.OutOrStdout(), help) })

	// Execute parses the flags, then calls RunE (or the help func for -h/--help).
	if err := cmd.Execute(); err != nil {
		// Flag parse errors, e.g. "unknown flag: --prot".
		fmt.Fprintf(stderr, "error: %v\n\n%s", err, help)
		return 2
	}
	return code
}

// bareRun checks cluster DNS and kube-proxy within the time budget and prints one line
// each. It returns 1 if either check failed, 2 if ~/.kube/lost.yaml can't be read
// (a tool error, ADR 0003), else 0.
//
// Cluster problems before the checks start (no kubeconfig, bad context, unreachable API
// server) print "?" and return 0: we couldn't check, so nothing is known to have failed.
func bareRun(cc clientcmd.ClientConfig, kubeContext string, w io.Writer) int {
	// ctx carries the deadline: every API call below is given ctx and gives up when the
	// budget runs out. cancel frees the timer when bareRun returns.
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	cs, overrides, cerr := connect(ctx, cc, kubeContext, budget, w)
	if cerr != nil {
		fmt.Fprintln(w, cerr.line)
		return cerr.bareCode
	}
	results := clusterChecks(ctx, cs, overrides)
	health.Render(w, results)
	return exitCode(results)
}

// connectAndDiagnose is the two-pod command. Unlike a bare run, not reaching the cluster
// is an error (exit 2): the user asked about two pods and we can't look at them.
func connectAndDiagnose(kubeFlags *genericclioptions.ConfigFlags, a, b string, port int32, stdout, stderr io.Writer) int {
	refA, err := snapshot.ParseRef(a)
	if err != nil {
		fmt.Fprintf(stderr, "error: pod A: %v\n", err)
		return 2
	}
	refB, err := snapshot.ParseRef(b)
	if err != nil {
		fmt.Fprintf(stderr, "error: pod B: %v\n", err)
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), diagnoseBudget)
	defer cancel()
	cc := kubeFlags.ToRawKubeConfigLoader()
	cs, overrides, cerr := connect(ctx, cc, *kubeFlags.Context, diagnoseBudget, stdout)
	if cerr != nil {
		fmt.Fprintln(stderr, cerr.line)
		return 2
	}
	// Namespace is -n if given, else the context's, else "default". (Its second return
	// value isn't used: it's also true when the namespace came from a pod's own
	// service account.)
	ns, _, err := cc.Namespace()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	req := snapshot.Request{
		A: refA, B: refB, Port: port, DNS: overrides.DNS,
		Scope: snapshot.Scope{Namespace: ns, Explicit: *kubeFlags.Namespace != ""},
	}
	return diagnose(ctx, cs, overrides, req, stdout, stderr)
}

// diagnose is the part of the two-pod command that needs only a client, so tests can
// run it against a fake one.
func diagnose(ctx context.Context, cs kubernetes.Interface, overrides config.Context, req snapshot.Request, stdout, stderr io.Writer) int {
	snap, err := snapshot.Gather(ctx, cs, req)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	fmt.Fprintf(stdout, "%s/%s -> %s/%s\n\n", snap.A.Namespace, snap.A.Name, snap.B.Namespace, snap.B.Name)
	// The cluster-wide checks come first: if DNS is down nothing below matters (ADR 0006).
	results := append(clusterChecks(ctx, cs, overrides), checks.Run(snap)...)
	health.Render(stdout, results)
	fmt.Fprint(stdout, "\n"+checks.Verdict(results))
	return exitCode(results)
}

// connectError is why there's no client: the line to print, and a bare run's exit code.
type connectError struct {
	line     string
	bareCode int
}

// connect builds a client for the chosen context, loads that context's overrides and
// makes sure the API server answers. It prints which cluster it's talking to on w.
// kubeContext is the --context flag, "" for the kubeconfig's current context.
func connect(ctx context.Context, cc clientcmd.ClientConfig, kubeContext string, timeout time.Duration, w io.Writer) (kubernetes.Interface, config.Context, *connectError) {
	none := config.Context{}
	clusterErr := func(format string, args ...any) *connectError {
		return &connectError{line: fmt.Sprintf("? %-11s ", "cluster") + fmt.Sprintf(format, args...)}
	}
	configErr := func(err error) *connectError {
		return &connectError{line: fmt.Sprintf("✗ %-11s %v", "config", err), bareCode: 2}
	}

	// RawConfig is the kubeconfig file as written (all contexts, clusters, users). We
	// only need it to learn the name of the current context.
	raw, err := cc.RawConfig()
	if err != nil {
		return nil, none, clusterErr("can't read kubeconfig: %v", err)
	}
	contextName := kubeContext
	if contextName == "" {
		contextName = raw.CurrentContext
	}

	// ClientConfig resolves the chosen context into what a client needs to connect:
	// the API server URL (restCfg.Host), credentials and TLS settings.
	restCfg, err := cc.ClientConfig()
	if err != nil {
		return nil, none, clusterErr("can't use context %q: %v", contextName, err)
	}
	fmt.Fprintf(w, "cluster: %s (%s)\n\n", contextName, restCfg.Host)

	// Our own config: per-context overrides for clusters where DNS or kube-proxy live
	// somewhere unusual. A missing file is fine; a broken one is a tool error (exit 2).
	path, err := config.DefaultPath()
	if err != nil {
		return nil, none, configErr(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, none, configErr(err)
	}

	restCfg.Timeout = timeout // also cap each single HTTP request, as a second safety net
	// cs (a "clientset") is the typed Kubernetes client: cs.CoreV1().Pods(ns).List(...)
	// and so on. Creating it doesn't contact the cluster yet.
	cs, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, none, clusterErr("%v", err)
	}

	// One cheap call first, so an unreachable cluster is one clear line, not several
	// "can't list" errors.
	if err := cs.Discovery().RESTClient().Get().AbsPath("/version").Do(ctx).Error(); err != nil {
		return nil, none, clusterErr("unreachable: %v", err)
	}
	return cs, cfg.For(contextName), nil // For is empty if this context has no overrides
}

// clusterChecks runs the DNS and kube-proxy checks side by side.
// Each runs in its own goroutine and sends its Result on its own channel. Reading
// <-dns then <-kp waits for both, and keeps the output order fixed (dns first)
// whichever finishes first. Buffer size 1 lets a goroutine send and exit even
// before we read.
func clusterChecks(ctx context.Context, cs kubernetes.Interface, overrides config.Context) []health.Result {
	dns, kp := make(chan health.Result, 1), make(chan health.Result, 1)
	go func() { dns <- health.CheckDNS(ctx, cs, overrides.DNS) }()
	go func() { kp <- health.CheckKubeProxy(ctx, cs, overrides.KubeProxy) }()
	return []health.Result{<-dns, <-kp}
}

// exitCode is 1 if any check failed (✗), else 0.
func exitCode(results []health.Result) int {
	if health.AnyFailed(results) {
		return 1
	}
	return 0
}
