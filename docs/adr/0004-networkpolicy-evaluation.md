# 0004: NetworkPolicy is evaluated as an allow-list

Status: Accepted (2026-11-30)

## Context
NetworkPolicy has no deny rules. A pod is isolated in a direction once any policy selects it
for that direction; traffic is then allowed only if some rule of some selecting policy
allows it. "Which rule denies" therefore has no answer.

## Decision
- Evaluate A's egress (policies in A's namespace) and B's ingress (policies in B's namespace)
  separately.
- On a block, report: which policies isolate the pod, that none allows the peer and port,
  and for each rule the first reason it didn't match (namespace labels, pod labels, port,
  protocol). That per-rule reason is what tells the user what to change.
- Egress is evaluated against B's pod IP and resolved target port, not the ClusterIP,
  because most CNIs enforce after the Service address is translated to the pod address.
- Named ports resolve against the destination pod (B, or the CoreDNS pod for DNS).
- These cases report `?` instead of a verdict: an `ipBlock` that contains a pod IP
  (behaviour depends on the CNI), a pod using `hostNetwork`, namespace labels we can't read,
  and port-restricted rules when the port is unknown.
- The DNS check also evaluates A's egress to the CoreDNS pods on UDP 53.

## Consequences
- CNI-specific policy (Calico GlobalNetworkPolicy, CiliumNetworkPolicy) is invisible to v1.
  The footer always says so.
