package health

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/sakshitposting-irl/kube-lost/internal/config"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// kube-proxy runs on every node and turns Service IPs into real pod IPs (by writing
// iptables/IPVS rules on that node). If it isn't running on a node, pods on that node
// can't reach any Service, even though pod-to-pod IPs still work.
//
// kubeProxySelectors cover the DaemonSet install (kubeadm, kind, EKS) and the static-pod
// install (GKE, RKE2). They're tried in order; the first that finds pods wins.
var kubeProxySelectors = []string{"k8s-app=kube-proxy", "component=kube-proxy"}

// CheckKubeProxy compares Ready nodes against Ready kube-proxy pods:
// ✗ when a Ready node has no Ready kube-proxy pod, and names the nodes.
// No kube-proxy pods at all is "?" (replaced by the CNI or built into the node),
// unless lost.yaml configured where they are, then it's ✗.
func CheckKubeProxy(ctx context.Context, cs kubernetes.Interface, override *config.KubeProxy) Result {
	const name = "kube-proxy"

	// Step 1: which nodes are Ready? Those are the ones that should have kube-proxy.
	// Nodes aren't in a namespace, so there's no namespace argument here.
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return unknown(name, "can't list nodes: "+err.Error(), "")
	}
	var readyNodes []string
	// Indexing (&nodes.Items[i]) instead of "for _, n := range" avoids copying each
	// Node struct, which is large.
	for i := range nodes.Items {
		if nodeReady(&nodes.Items[i]) {
			readyNodes = append(readyNodes, nodes.Items[i].Name)
		}
	}

	// Step 2: find the kube-proxy pods, with the built-in selectors in all namespaces,
	// or only where lost.yaml says.
	ns, selectors := metav1.NamespaceAll, kubeProxySelectors
	if override != nil {
		ns, selectors = override.Namespace, []string{override.Selector}
	}
	pods, selector, err := listFirstMatch(ctx, cs, ns, selectors)
	if err != nil {
		return unknown(name, "can't list kube-proxy pods: "+err.Error(), "")
	}

	if len(pods) == 0 {
		if override != nil {
			return fail(name,
				fmt.Sprintf("no pods match %s in %s (configured in lost.yaml)", override.Selector, describeNS(ns)),
				"fix or remove kubeProxy for this context in ~/.kube/lost.yaml")
		}
		return unknown(name,
			"no kube-proxy pods found: replaced by the CNI (Cilium, OVN) or built into the node (k3s)",
			"if it runs under other labels, set kubeProxy for this context in ~/.kube/lost.yaml")
	}
	if len(readyNodes) == 0 {
		return unknown(name, "no Ready nodes to check kube-proxy against", "")
	}

	// Step 3: mark each node that has a Ready kube-proxy pod (Spec.NodeName is the node
	// the pod was scheduled to), then list the Ready nodes left unmarked.
	//
	// kubeadm's kube-proxy has no readiness probe, so Ready here means "process is up",
	// and it also catches CrashLoopBackOff (phase Running, Ready false).
	healthy := map[string]bool{}
	for i := range pods {
		if PodReady(&pods[i]) && pods[i].Spec.NodeName != "" {
			healthy[pods[i].Spec.NodeName] = true
		}
	}
	var missing []string
	for _, n := range readyNodes {
		if !healthy[n] {
			missing = append(missing, n)
		}
	}
	sort.Strings(missing) // stable output, so the same cluster always prints the same line

	ok := len(readyNodes) - len(missing)
	if len(missing) > 0 {
		return fail(name,
			fmt.Sprintf("%d/%d Ready nodes; not running on %s", ok, len(readyNodes), shortList(missing, 5)),
			fmt.Sprintf("kubectl get pods %s -o wide -l %s", nsFlag(ns), selector))
	}
	return pass(name, fmt.Sprintf("running on %d/%d Ready nodes (%s)", ok, len(readyNodes), selector))
}

// listFirstMatch returns the pods of the first selector that finds any, and that selector.
func listFirstMatch(ctx context.Context, cs kubernetes.Interface, ns string, selectors []string) ([]corev1.Pod, string, error) {
	for _, sel := range selectors {
		list, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: sel})
		if err != nil {
			return nil, "", err
		}
		if len(list.Items) > 0 {
			return list.Items, sel, nil
		}
	}
	return nil, "", nil
}

// shortList joins at most max items, then says how many more there are, so a big
// cluster doesn't print a hundred node names on one line.
func shortList(items []string, max int) string {
	if len(items) <= max {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(items[:max], ", "), len(items)-max)
}

// describeNS turns a namespace into words for a message ("" means all namespaces).
func describeNS(ns string) string {
	if ns == "" {
		return "any namespace"
	}
	return "namespace " + ns
}

// nsFlag turns a namespace into the kubectl flag for the "fix:" command.
func nsFlag(ns string) string {
	if ns == "" {
		return "-A"
	}
	return "-n " + ns
}
