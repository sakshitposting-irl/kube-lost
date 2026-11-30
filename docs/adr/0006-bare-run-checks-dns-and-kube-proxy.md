# 0006: A bare `kubectl lost` checks cluster DNS and kube-proxy, then prints help

Status: Accepted (2026-11-30)

## Context
Cluster DNS and kube-proxy are the simplest shared things that break every pod-to-pod path.
Plugins can't run code at install time (Krew only shows a static `caveats` text), so the first
run has to do the discovery.

## Decision
- `kubectl lost` with no arguments: check cluster DNS and kube-proxy, print one line each
  (✓ / ✗ / ?), then print the help.
- `kubectl lost --help` / `-h` never touch the cluster and print help instantly.
- The check has a 3s budget. If it runs out or the cluster is unreachable, print
  `? cluster unreachable: <err>` and still print the help.
- Exit 1 when either check is ✗, otherwise 0, so a bare run works as a health check in scripts.
- The Krew `caveats` text tells users to run `kubectl lost` once after installing.
- The same two checks run first in every A→B diagnosis; if DNS is down nothing below matters.

### Discovery (by label, not by name)
- **DNS:** find the Service: `kube-system/kube-dns`, else any Service labelled
  `k8s-app=kube-dns`, else `openshift-dns/dns-default`. Judge it by the count of ready
  endpoints in its EndpointSlices, whatever runs behind it (CoreDNS, kube-dns, OpenShift DNS).
  - ✗ when 0 endpoints are ready; degraded (some not ready) is noted but stays ✓.
  - `?` when no DNS Service is found.
- **kube-proxy:** pods labelled `k8s-app=kube-proxy` or `component=kube-proxy` in any
  namespace (covers the DaemonSet and static-pod installs). Compare against Ready nodes.
  - ✗ when a Ready node has no running kube-proxy pod; name the nodes.
  - `?` when there are no kube-proxy pods at all: replaced (Cilium, OVN) or built into the
    node (k3s). Never ✗.

## Consequences
- Needs `get`/`list` on Services, EndpointSlices, Pods (all namespaces) and Nodes.
- A Ready pod or endpoint doesn't prove resolution works or that kube-proxy's rules are synced
  (kubeadm's kube-proxy has no readiness probe). Confirming that is `--probe`'s job.
