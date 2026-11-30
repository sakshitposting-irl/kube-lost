# kubectl lost: brief

## Problem

"Pod A can't reach pod B" is debugged by hand, and it's the same routine every time:
`nslookup`, check the Service selector, check EndpointSlices, read NetworkPolicies on both
sides, exec in and `curl`, read CoreDNS and kube-proxy logs. The routine is mechanical, so a
tool should run it and say in plain words where the path breaks and why.

## Usage

```
kubectl lost <ns>/<pod-a> <ns>/<pod-b> [--port N] [--probe]
kubectl lost web/web-7d9f payments/api-5c2b
kubectl lost web/web-7d9f payments/api-5c2b --probe
```

## Decided

**Static by default, `--probe` to opt in.**

- **Default (static):** read-only. Reads objects from the API server and works out whether
  traffic *should* get through. Safe in prod, and needs only `get`/`list`.
- **`--probe`:** sends real traffic from A's network namespace to confirm what static can't
  see: CNI, cloud firewalls, MTU, kube-proxy state, the app itself.

Static explains, the probe confirms. Static must never print "all good" when it can't know.
When the objects show no blocker, it says so, lists what it can't see, and suggests `--probe`.

## Static pass

1. **Pods:** A's and B's IP, node, labels, readiness, and container ports, including named
   ports.
2. **Service(s) selecting B:** does the selector match B's labels, and does `targetPort`
   resolve on B?
3. **EndpointSlices:** is B's IP listed and ready? Not-ready pods are dropped.
4. **NetworkPolicies:** A's egress (policies selecting A) and B's ingress (policies selecting
   B), evaluated against pod and namespace labels, ports and protocol. Name the exact policy and
   rule that denies.
5. **DNS:** A's `dnsPolicy` and `dnsConfig`, `ndots`, and whether CoreDNS has ready endpoints.

Output: one line per check (✓ / ✗ / ?). For a ✗, say which object is at fault, why, and a
suggested fix.

## Probe pass (`--probe`)

Run from A's network namespace:

```
dig <svc>.<ns>.svc.cluster.local   # DNS
nc -zv -w2 <ClusterIP> <port>      # Service
nc -zv -w2 <B pod IP> <port>       # pod to pod
```

The pattern of results gives the layer:

| Pod IP | ClusterIP | DNS name | Broken layer |
|---|---|---|---|
| ✗ | ✗ | ✗ | NetworkPolicy, CNI, or the node network |
| ✓ | ✗ | ✗ | Service: selector, ports, EndpointSlices, kube-proxy |
| ✓ | ✓ | ✗ | DNS |
| ✓ | ✓ | ✓ | Network is fine: the app (port, TLS, not listening) |

If pod to pod fails, add a control probe to a pod on A's own node. Same-node ✓ with cross-node ✗
points below Kubernetes: overlay port blocked, or MTU.

## Open decisions

1. **How the probe gets into A's network namespace.**
   - **Ephemeral container in A** (what `kubectl debug` uses): real netns and policies. But it
     is permanent until the pod is recreated, and needs `pods/ephemeralcontainers` RBAC.
   - **Temporary probe pod** on A's node with A's namespace and labels: touches nothing, but it
     is an approximation (no sidecars, maybe a different service account). It needs a
     readiness probe that always fails, so it never joins a Service that selects A's labels.
2. **Probe image:** which one, and how air-gapped clusters mirror it.
3. **Service meshes (Istio/Linkerd):** does the probe go through the sidecar? Detect a mesh and
   warn, at the least.
4. **CNI-specific policy** (Calico GlobalNetworkPolicy, CiliumNetworkPolicy): out of scope for
   v1 (report "can't see"), or plugins later?
5. **Targets other than a pod:** `svc/<name>`, a hostname, or an external IP for B.
6. **Language and distribution:** Go with client-go is the usual choice for kubectl plugins;
   ship through Krew as `kubectl-lost`.
7. **Name:** check `lost` for collisions on Krew and GitHub.

## Prior art (from memory, verify before committing)

- `cilium connectivity test`, Hubble, `cilium policy trace`: strong, but Cilium-only.
- netshoot and `kubectl debug`: a toolbox, not a diagnosis.
- Inspektor Gadget, ksniff, Kubeshark: packet and trace level, for experts.
- NetworkPolicy viewers and simulators: static analysis only.

Gap: one command that works on any CNI, combines the static explanation with an optional real
probe, and answers in plain words.

## Non-goals (v1)

Packet capture, continuous monitoring, L7 debugging (HTTP status, TLS), fixing anything
automatically.

## First milestone

Static pass only, with ✓ / ✗ / ? output, covering Service, EndpointSlices, NetworkPolicy and
DNS checks. Each check gets a kind cluster fixture that reproduces its failure: a namespace
label missing from a policy, a wrong named port, a not-ready B, CoreDNS scaled to 0.
