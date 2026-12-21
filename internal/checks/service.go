package checks

import (
	"fmt"
	"slices"
	"strings"

	"github.com/sakshitposting-irl/kube-lost/internal/health"
	"github.com/sakshitposting-irl/kube-lost/internal/snapshot"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// checkServices checks every Service in front of B that fits --port: does each port lead
// to a port on B, and does the Service send B traffic at all? It also returns the ports
// on B the path uses, which is what NetworkPolicies are evaluated against.
func checkServices(s *snapshot.Snapshot) ([]health.Result, []target) {
	const name = "service"
	if err := s.Errors[snapshot.Services]; err != nil {
		// With --port we can't tell which container port the Service port leads to.
		targets := []target{{Protocol: corev1.ProtocolTCP}}
		if s.Port == 0 {
			targets = directTargets(s)
		}
		return []health.Result{{Name: name, Status: health.Unknown, Summary: "can't list Services: " + err.Error()}}, targets
	}

	selecting := servicesSelecting(s)
	if len(selecting) == 0 {
		r := health.Result{
			Name: name, Status: health.Unknown,
			Summary: fmt.Sprintf("no Service selects B; checking its pod IP directly (B's labels: %s)", labels.Set(s.B.Labels)),
			Details: nearMisses(s),
		}
		return []health.Result{r}, directTargets(s)
	}

	var results []health.Result
	var targets []target
	for _, svc := range selecting {
		ports := matchingPorts(s, svc)
		if len(ports) == 0 && len(svc.Spec.Ports) > 0 {
			continue // none of its ports is --port
		}
		for _, sp := range ports {
			r, t, ok := checkServicePort(s, svc, sp)
			results = append(results, r)
			if ok {
				targets = addTarget(targets, t)
			}
		}
		if len(ports) == 0 {
			// Only a headless Service can have no ports: A dials B's own.
			for _, t := range directTargets(s) {
				targets = addTarget(targets, t)
			}
		}
		results = append(results, checkEndpoint(s, svc))
	}
	if len(results) == 0 {
		var exposed []string
		for _, svc := range selecting {
			exposed = append(exposed, fmt.Sprintf("%s has %s", svc.Name, describeServicePorts(svc)))
		}
		results = append(results, health.Result{
			Name: name, Status: health.Fail,
			Summary: fmt.Sprintf("no Service in front of B exposes port %d; %s", s.Port, strings.Join(exposed, "; ")),
			Fix:     "dial a port the Service exposes, or add the port to the Service",
		})
	}
	if len(targets) == 0 {
		// Nothing resolved: B's own ports are still worth checking on the pod IP.
		return results, declaredTargets(s.B)
	}
	return results, targets
}

// servicesSelecting returns the Services whose selector matches B's labels. A Service
// without a selector selects nothing.
func servicesSelecting(s *snapshot.Snapshot) []*corev1.Service {
	var out []*corev1.Service
	for i := range s.Services {
		svc := &s.Services[i]
		if len(svc.Spec.Selector) > 0 && svc.Spec.Type != corev1.ServiceTypeExternalName &&
			labels.SelectorFromSet(svc.Spec.Selector).Matches(labels.Set(s.B.Labels)) {
			out = append(out, svc)
		}
	}
	return out
}

// nearMisses names the Services whose selector matches B only in part, which is usually
// a typo in one label.
func nearMisses(s *snapshot.Snapshot) []string {
	var out []string
	for _, svc := range s.Services {
		matched := 0
		var wrong []string
		for k, v := range svc.Spec.Selector {
			if got, ok := s.B.Labels[k]; ok && got == v {
				matched++
			} else if ok {
				wrong = append(wrong, fmt.Sprintf("%s=%s (B has %s)", k, v, got))
			} else {
				wrong = append(wrong, fmt.Sprintf("%s=%s (B has no such label)", k, v))
			}
		}
		if matched > 0 && len(wrong) > 0 {
			slices.Sort(wrong)
			out = append(out, fmt.Sprintf("close: Service %s also wants %s", svc.Name, strings.Join(wrong, ", ")))
		}
	}
	return out
}

// headless Services have no IP of their own: DNS returns the pod IPs, so A dials the
// container port and the Service's port mapping never applies.
func headless(svc *corev1.Service) bool { return svc.Spec.ClusterIP == corev1.ClusterIPNone }

// matchingPorts returns the Service's ports that fit --port; all of them without it.
func matchingPorts(s *snapshot.Snapshot, svc *corev1.Service) []corev1.ServicePort {
	if s.Port == 0 {
		return svc.Spec.Ports
	}
	var out []corev1.ServicePort
	for _, sp := range svc.Spec.Ports {
		fits := sp.Port == s.Port
		if headless(svc) {
			// --port is the container port here; the Service port still fits, so that
			// dialling it by mistake is reported as such.
			tp, ok := resolveTargetPort(sp, s.B)
			fits = fits || (ok && tp == s.Port)
		}
		if fits {
			out = append(out, sp)
		}
	}
	return out
}

// checkServicePort follows one Service port to B. ok is false when it leads nowhere.
func checkServicePort(s *snapshot.Snapshot, svc *corev1.Service, sp corev1.ServicePort) (r health.Result, t target, ok bool) {
	ref := svc.Namespace + "/" + svc.Name
	r.Name = "service"
	proto := protocolOf(sp.Protocol)
	port, ok := resolveTargetPort(sp, s.B)
	if !ok {
		r.Status = health.Fail
		r.Summary = fmt.Sprintf("%s: port %d goes to targetPort %q, but B has no %s port with that name", ref, sp.Port, sp.TargetPort.StrVal, proto)
		r.Details = []string{"B's ports: " + describePorts(s.B)}
		r.Fix = fmt.Sprintf("make targetPort in Service %s match a port name (or number) on B", ref)
		return r, target{}, false
	}
	t = target{Port: port, Protocol: proto}

	r.Summary = fmt.Sprintf("%s: %d → %d", ref, sp.Port, port)
	if sp.TargetPort.StrVal != "" {
		r.Summary += " (" + sp.TargetPort.StrVal + ")"
	}
	if proto != corev1.ProtocolTCP {
		r.Summary += " " + string(proto)
	}
	if s.Port == 0 && len(svc.Spec.Ports) == 1 {
		r.Summary += ", its only port"
	}

	if headless(svc) && sp.Port != port {
		switch s.Port {
		case port:
			// The user dials the right one.
		case 0:
			r.Status = health.Unknown
			r.Summary = fmt.Sprintf("%s: headless, so port %d isn't mapped: A has to dial %d", ref, sp.Port, port)
		default:
			r.Status = health.Fail
			r.Summary = fmt.Sprintf("%s: headless, so dialling %d reaches B on %d, not on targetPort %d", ref, sp.Port, sp.Port, port)
			r.Fix = fmt.Sprintf("dial %d instead", port)
			return r, t, true
		}
	}
	// A wrong number can't be proven from the objects, but it's suspicious when B
	// declares ports and this isn't one of them.
	if len(containerPorts(s.B)) > 0 && !declares(s.B, t) {
		r.Status = health.Unknown
		r.Details = []string{fmt.Sprintf("B doesn't declare %s, only %s; check that the app listens there", t, describePorts(s.B))}
	}
	return r, t, true
}

// checkEndpoint checks that the Service sends traffic to B: B must be listed in one of
// its EndpointSlices, and ready.
func checkEndpoint(s *snapshot.Snapshot, svc *corev1.Service) health.Result {
	ref := svc.Namespace + "/" + svc.Name
	r := health.Result{Name: "endpoints"}
	if err := s.Errors[snapshot.Slices]; err != nil {
		r.Status, r.Summary = health.Unknown, "can't list EndpointSlices: "+err.Error()
		return r
	}

	listed, ready := false, false
	for _, slice := range s.Slices {
		if slice.Labels[discoveryv1.LabelServiceName] != svc.Name {
			continue
		}
		for _, ep := range slice.Endpoints {
			if !isPod(ep, s.B) {
				continue
			}
			listed = true
			ready = ready || ep.Conditions.Ready == nil || *ep.Conditions.Ready // nil means ready
		}
	}

	describeB := fmt.Sprintf("kubectl -n %s describe pod %s", s.B.Namespace, s.B.Name)
	switch {
	case !listed:
		r.Status = health.Fail
		r.Summary = fmt.Sprintf("%s: selects B, but B isn't in its EndpointSlices", ref)
		r.Fix = fmt.Sprintf("kubectl -n %s get endpointslices -l %s=%s", svc.Namespace, discoveryv1.LabelServiceName, svc.Name)
	case !ready && s.B.DeletionTimestamp != nil:
		r.Status = health.Fail
		r.Summary = fmt.Sprintf("%s: sends B no traffic, because B is terminating", ref)
	case !ready:
		r.Status = health.Fail
		r.Summary = fmt.Sprintf("%s: sends B no traffic, because B is not Ready", ref)
		r.Details = unreadyContainers(s.B)
		r.Fix = describeB + "  (look for the failing readiness probe)"
	case localOnly(svc) && s.A.Spec.NodeName != s.B.Spec.NodeName:
		r.Status = health.Fail
		r.Summary = fmt.Sprintf("%s: internalTrafficPolicy is Local, and B is on %s while A is on %s",
			ref, s.B.Spec.NodeName, s.A.Spec.NodeName)
		r.Fix = "set internalTrafficPolicy: Cluster, or run a B on every node"
	default:
		r.Summary = fmt.Sprintf("%s: B is listed and ready", ref)
	}
	return r
}

// localOnly Services only send traffic to endpoints on the caller's own node. It has no
// effect on headless ones, which kube-proxy doesn't handle.
func localOnly(svc *corev1.Service) bool {
	p := svc.Spec.InternalTrafficPolicy
	return p != nil && *p == corev1.ServiceInternalTrafficPolicyLocal && !headless(svc)
}

func isPod(ep discoveryv1.Endpoint, p *corev1.Pod) bool {
	if ep.TargetRef != nil {
		return ep.TargetRef.Kind == "Pod" && ep.TargetRef.Namespace == p.Namespace && ep.TargetRef.Name == p.Name
	}
	return slices.Contains(ep.Addresses, p.Status.PodIP)
}

// unreadyContainers says which containers keep a pod from being Ready.
func unreadyContainers(p *corev1.Pod) []string {
	var out []string
	for _, c := range p.Status.ContainerStatuses {
		if c.Ready {
			continue
		}
		line := fmt.Sprintf("container %s is not ready", c.Name)
		if w := c.State.Waiting; w != nil && w.Reason != "" {
			line += ": " + w.Reason
		}
		out = append(out, line)
	}
	return out
}

func describeServicePorts(svc *corev1.Service) string {
	var out []string
	for _, sp := range svc.Spec.Ports {
		out = append(out, fmt.Sprint(sp.Port))
	}
	if len(out) == 0 {
		return "no ports"
	}
	return strings.Join(out, ", ")
}

// directTargets are the ports to check on B's pod IP: --port if given, else B's own.
func directTargets(s *snapshot.Snapshot) []target {
	if s.Port == 0 {
		return declaredTargets(s.B)
	}
	var ts []target
	for _, cp := range containerPorts(s.B) {
		if cp.ContainerPort == s.Port {
			ts = addTarget(ts, target{s.Port, protocolOf(cp.Protocol)})
		}
	}
	if len(ts) == 0 {
		ts = []target{{s.Port, corev1.ProtocolTCP}}
	}
	return ts
}

func declaredTargets(p *corev1.Pod) []target {
	var ts []target
	for _, cp := range containerPorts(p) {
		ts = addTarget(ts, target{cp.ContainerPort, protocolOf(cp.Protocol)})
	}
	if len(ts) == 0 {
		ts = []target{{Protocol: corev1.ProtocolTCP}}
	}
	return ts
}
