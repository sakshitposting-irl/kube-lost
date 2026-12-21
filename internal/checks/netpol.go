package checks

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/sakshitposting-irl/kube-lost/internal/health"
	"github.com/sakshitposting-irl/kube-lost/internal/snapshot"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// NetworkPolicy has no deny rules (ADR 0004). Once any policy selects a pod for a
// direction, the pod is isolated in it, and only traffic that some rule allows gets
// through. So "allowed" needs one matching rule; "blocked" means every rule failed to
// match, and each has its own reason.

type direction string

const (
	egress  direction = "egress"  // leaving A: policies in A's namespace
	ingress direction = "ingress" // entering B: policies in B's namespace
)

// match is a yes/no answer that can also be "can't tell".
type match int

const (
	no match = iota
	maybe
	yes
)

// flow is one connection to evaluate, from the point of view of the pod whose policies
// apply (self). dst is whichever end receives it: named ports resolve there.
type flow struct {
	dir        direction
	self, peer *corev1.Pod
	dst        *corev1.Pod
	peerName   string // how to call the peer in messages: "B", "CoreDNS"
	to         target
}

// verdict is the answer for one flow.
type verdict struct {
	allowed   match
	isolating []string // policies selecting self for this direction; none = not isolated
	by        string   // the policy that allows it, when allowed is yes
	reasons   []string // why each rule didn't match, or why we can't tell
}

// checkPolicies evaluates one side of A -> B for every target port.
func checkPolicies(s *snapshot.Snapshot, dir direction, targets []target) []health.Result {
	f := flow{dir: dir, self: s.A, peer: s.B, dst: s.B, peerName: "B"}
	selfName := "A"
	if dir == ingress {
		f.self, f.peer, f.peerName, selfName = s.B, s.A, "A", "B"
	}
	name := string(dir)
	if err := s.Errors[snapshot.PoliciesIn(f.self.Namespace)]; err != nil {
		return []health.Result{{Name: name, Status: health.Unknown, Summary: "can't list NetworkPolicies: " + err.Error()}}
	}

	var results []health.Result
	for _, t := range targets {
		f.to = t
		v := evaluate(s, f)
		if len(v.isolating) == 0 {
			// The same for every port, so one line is enough.
			return []health.Result{{Name: name, Summary: fmt.Sprintf("no NetworkPolicy restricts %s's %s", selfName, dir)}}
		}
		path := fmt.Sprintf("A → B on %s", t)
		r := health.Result{Name: name}
		switch v.allowed {
		case yes:
			r.Summary = fmt.Sprintf("%s: allowed by %s", path, v.by)
		case maybe:
			r.Status = health.Unknown
			r.Summary = fmt.Sprintf("%s: can't tell whether NetworkPolicy allows it", path)
			r.Details = v.reasons
		default:
			r.Status = health.Fail
			r.Summary = fmt.Sprintf("%s: blocked; %s isolated by %s and no rule allows it", path, selfName, strings.Join(v.isolating, ", "))
			r.Details = v.reasons
			r.Fix = fmt.Sprintf("allow it in one of these policies' %s rules, or fix the labels", dir)
		}
		results = append(results, r)
	}
	return results
}

// evaluate decides one flow against self's policies.
func evaluate(s *snapshot.Snapshot, f flow) verdict {
	var v verdict
	var unsure []string
	for i := range s.Policies[f.self.Namespace] {
		p := &s.Policies[f.self.Namespace][i]
		if !selects(p, f) {
			continue
		}
		ref := p.Namespace + "/" + p.Name
		v.isolating = append(v.isolating, ref)
		rules := rulesOf(p, f.dir)
		if len(rules) == 0 {
			v.reasons = append(v.reasons, fmt.Sprintf("%s: has no %s rules, so it allows nothing", ref, f.dir))
		}
		for n, r := range rules {
			m, why := matchRule(s, p, r, f)
			switch m {
			case yes:
				if v.allowed != yes {
					v.allowed, v.by = yes, ref
				}
			case maybe:
				unsure = append(unsure, fmt.Sprintf("%s rule %d: %s", ref, n+1, why))
			default:
				v.reasons = append(v.reasons, fmt.Sprintf("%s rule %d: %s", ref, n+1, why))
			}
		}
	}
	if len(v.isolating) == 0 {
		v.allowed = yes
		return v
	}
	// NetworkPolicy on a pod in the node's network is undefined: most CNIs ignore it.
	if f.self.Spec.HostNetwork {
		v.allowed = maybe
		v.reasons = []string{fmt.Sprintf("%s/%s uses hostNetwork; most CNIs don't apply NetworkPolicy to it", f.self.Namespace, f.self.Name)}
		return v
	}
	if v.allowed == no && len(unsure) > 0 {
		v.allowed, v.reasons = maybe, unsure
	}
	return v
}

// selects reports whether the policy isolates self in this direction.
func selects(p *networkingv1.NetworkPolicy, f flow) bool {
	sel, err := metav1.LabelSelectorAsSelector(&p.Spec.PodSelector)
	if err != nil || !sel.Matches(labels.Set(f.self.Labels)) {
		return false
	}
	if len(p.Spec.PolicyTypes) == 0 {
		// The API server fills this in; the same default for objects that lack it.
		return f.dir == ingress || len(p.Spec.Egress) > 0
	}
	for _, t := range p.Spec.PolicyTypes {
		if strings.EqualFold(string(t), string(f.dir)) {
			return true
		}
	}
	return false
}

// rule is an ingress or egress rule; they only differ in what the peer list is called.
type rule struct {
	peers []networkingv1.NetworkPolicyPeer
	ports []networkingv1.NetworkPolicyPort
}

func rulesOf(p *networkingv1.NetworkPolicy, dir direction) []rule {
	var out []rule
	if dir == egress {
		for _, r := range p.Spec.Egress {
			out = append(out, rule{r.To, r.Ports})
		}
		return out
	}
	for _, r := range p.Spec.Ingress {
		out = append(out, rule{r.From, r.Ports})
	}
	return out
}

// matchRule needs both a peer and a port to match. An empty list matches everything.
// The reason is for whichever didn't match, the peer first.
func matchRule(s *snapshot.Snapshot, p *networkingv1.NetworkPolicy, r rule, f flow) (match, string) {
	peer, peerWhy := yes, ""
	if len(r.peers) > 0 {
		peer, peerWhy = matchAny(r.peers, func(np networkingv1.NetworkPolicyPeer) (match, string) {
			return matchPeer(s, p.Namespace, np, f)
		})
	}
	if peer == no {
		return no, peerWhy
	}
	port, portWhy := yes, ""
	if len(r.ports) > 0 {
		port, portWhy = matchAny(r.ports, func(np networkingv1.NetworkPolicyPort) (match, string) {
			return matchPort(np, f)
		})
	}
	switch {
	case port == no:
		return no, portWhy
	case peer == maybe:
		return maybe, peerWhy
	case port == maybe:
		return maybe, portWhy
	}
	return yes, ""
}

// matchAny is the best answer among the items. When none is yes, the reasons of the
// items with that best answer are joined.
func matchAny[T any](items []T, f func(T) (match, string)) (match, string) {
	best := no
	var why []string
	for _, item := range items {
		m, w := f(item)
		if m == yes {
			return yes, ""
		}
		if m > best {
			best, why = m, nil
		}
		if m == best {
			why = append(why, w)
		}
	}
	return best, strings.Join(why, "; ")
}

func matchPeer(s *snapshot.Snapshot, policyNS string, np networkingv1.NetworkPolicyPeer, f flow) (match, string) {
	if np.IPBlock != nil {
		return matchIPBlock(np.IPBlock, f)
	}

	// A podSelector alone means pods in the policy's own namespace.
	nsMatch := yes
	var nsWhy string
	if np.NamespaceSelector == nil {
		if f.peer.Namespace != policyNS {
			return no, fmt.Sprintf("only allows pods in namespace %s, but %s is in %s (no namespaceSelector)", policyNS, f.peerName, f.peer.Namespace)
		}
	} else {
		sel, err := metav1.LabelSelectorAsSelector(np.NamespaceSelector)
		if err != nil {
			return maybe, "invalid namespaceSelector: " + err.Error()
		}
		nsLabels, known := s.NamespaceLabels[f.peer.Namespace]
		switch {
		case sel.Empty(): // {} selects every namespace, whatever its labels
		case !known:
			nsMatch, nsWhy = maybe, fmt.Sprintf("can't read the labels of namespace %s to compare with %s", f.peer.Namespace, sel)
		case !sel.Matches(labels.Set(nsLabels)):
			return no, fmt.Sprintf("wants namespace labels %s, but namespace %s has %s", sel, f.peer.Namespace, describeLabels(nsLabels))
		}
	}

	if np.PodSelector != nil {
		sel, err := metav1.LabelSelectorAsSelector(np.PodSelector)
		if err != nil {
			return maybe, "invalid podSelector: " + err.Error()
		}
		if !sel.Matches(labels.Set(f.peer.Labels)) {
			return no, fmt.Sprintf("wants pod labels %s, but %s has %s", sel, f.peerName, describeLabels(f.peer.Labels))
		}
	}
	if f.peer.Spec.HostNetwork {
		return maybe, fmt.Sprintf("%s uses hostNetwork, so its traffic has the node's IP and may not count as the pod's", f.peerName)
	}
	return nsMatch, nsWhy
}

// matchIPBlock: a pod IP outside the block certainly doesn't match. Inside it, whether
// ipBlock applies to pod IPs at all depends on the CNI.
func matchIPBlock(b *networkingv1.IPBlock, f flow) (match, string) {
	var ips []string
	for _, ip := range f.peer.Status.PodIPs {
		ips = append(ips, ip.IP)
	}
	if len(ips) == 0 {
		ips = []string{f.peer.Status.PodIP}
	}
	block, err := netip.ParsePrefix(b.CIDR)
	if err != nil {
		return maybe, "can't parse ipBlock " + b.CIDR
	}
	for _, s := range ips {
		ip, err := netip.ParseAddr(s)
		if err != nil || !block.Contains(ip) {
			continue
		}
		excepted := false
		for _, e := range b.Except {
			if ex, err := netip.ParsePrefix(e); err == nil && ex.Contains(ip) {
				excepted = true
			}
		}
		if !excepted {
			return maybe, fmt.Sprintf("ipBlock %s contains %s's IP %s, but whether ipBlock applies to pods depends on the CNI", b.CIDR, f.peerName, s)
		}
	}
	return no, fmt.Sprintf("ipBlock %s doesn't cover %s's IP %s", b.CIDR, f.peerName, strings.Join(ips, ", "))
}

func matchPort(np networkingv1.NetworkPolicyPort, f flow) (match, string) {
	proto := corev1.ProtocolTCP
	if np.Protocol != nil {
		proto = *np.Protocol
	}
	if f.to.Port == 0 {
		return maybe, "only allows certain ports, and the port is unknown (use --port)"
	}
	if proto != f.to.Protocol {
		return no, fmt.Sprintf("allows %s, not %s", proto, f.to.Protocol)
	}
	if np.Port == nil {
		return yes, ""
	}
	if np.Port.Type == intstr.String {
		port, ok := namedPort(f.dst, np.Port.StrVal, proto)
		switch {
		case !ok:
			return no, fmt.Sprintf("allows port %q, but the destination has no %s port with that name", np.Port.StrVal, proto)
		case port != f.to.Port:
			return no, fmt.Sprintf("allows port %q (%d), not %d", np.Port.StrVal, port, f.to.Port)
		}
		return yes, ""
	}
	first, last := np.Port.IntVal, np.Port.IntVal
	allowed := fmt.Sprint(first)
	if np.EndPort != nil {
		last = *np.EndPort
		allowed = fmt.Sprintf("%d-%d", first, last)
	}
	if f.to.Port < first || f.to.Port > last {
		return no, fmt.Sprintf("allows port %s, not %d", allowed, f.to.Port)
	}
	return yes, ""
}

func describeLabels(l map[string]string) string {
	if len(l) == 0 {
		return "no labels"
	}
	return labels.Set(l).String()
}
