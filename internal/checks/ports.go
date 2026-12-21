package checks

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// target is a port on the destination pod: where traffic really arrives, and what
// NetworkPolicies are evaluated against. Port 0 means we don't know it.
type target struct {
	Port     int32
	Protocol corev1.Protocol
}

func (t target) String() string {
	if t.Port == 0 {
		return "unknown port"
	}
	return fmt.Sprintf("%d/%s", t.Port, t.Protocol)
}

// protocolOf applies the API's default: an empty protocol means TCP.
func protocolOf(p corev1.Protocol) corev1.Protocol {
	if p == "" {
		return corev1.ProtocolTCP
	}
	return p
}

// containerPorts lists the ports a pod declares, sidecars (init containers that keep
// running) included. Declaring a port is informational: a container can listen on an
// undeclared one. Only named ports have to be declared.
func containerPorts(p *corev1.Pod) []corev1.ContainerPort {
	var ports []corev1.ContainerPort
	for _, c := range p.Spec.InitContainers {
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			ports = append(ports, c.Ports...)
		}
	}
	for _, c := range p.Spec.Containers {
		ports = append(ports, c.Ports...)
	}
	return ports
}

// namedPort finds a pod's port by name and protocol.
func namedPort(p *corev1.Pod, name string, proto corev1.Protocol) (int32, bool) {
	for _, cp := range containerPorts(p) {
		if cp.Name == name && protocolOf(cp.Protocol) == proto {
			return cp.ContainerPort, true
		}
	}
	return 0, false
}

// resolveTargetPort follows a Service port to the port on the pod.
func resolveTargetPort(sp corev1.ServicePort, p *corev1.Pod) (int32, bool) {
	switch {
	case sp.TargetPort.Type == intstr.String && sp.TargetPort.StrVal != "":
		return namedPort(p, sp.TargetPort.StrVal, protocolOf(sp.Protocol))
	case sp.TargetPort.IntVal != 0:
		return sp.TargetPort.IntVal, true
	}
	return sp.Port, true // not set: same as the Service port
}

func declares(p *corev1.Pod, t target) bool {
	for _, cp := range containerPorts(p) {
		if cp.ContainerPort == t.Port && protocolOf(cp.Protocol) == t.Protocol {
			return true
		}
	}
	return false
}

// describePorts is "8080 (http), 9090", or "none".
func describePorts(p *corev1.Pod) string {
	var out []string
	for _, cp := range containerPorts(p) {
		s := fmt.Sprint(cp.ContainerPort)
		if proto := protocolOf(cp.Protocol); proto != corev1.ProtocolTCP {
			s += "/" + string(proto)
		}
		if cp.Name != "" {
			s += " (" + cp.Name + ")"
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return "none"
	}
	return strings.Join(out, ", ")
}

func addTarget(ts []target, t target) []target {
	for _, have := range ts {
		if have == t {
			return ts
		}
	}
	return append(ts, t)
}
