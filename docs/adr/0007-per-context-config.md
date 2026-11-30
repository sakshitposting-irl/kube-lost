# 0007: Per-context overrides in `~/.kube/lost.yaml`

Status: Accepted (2026-11-30)

## Context
Discovery (ADR 0006) finds cluster DNS and kube-proxy by well-known names and labels. Some
clusters run them elsewhere, and one user's clusters differ from each other.

## Decision
- Optional file `~/.kube/lost.yaml`; missing file = no overrides. Overrides are keyed by kube
  context name, so each cluster gets its own:
  ```yaml
  contexts:
    prod-eu:
      dns:
        service: net-system/coredns          # <namespace>/<name>
      kubeProxy:
        namespace: net-system                # empty = all namespaces
        selector: app=kube-proxy             # label selector
  ```
- Parsing is strict: unknown keys (typos like `kubeproxy`) are an error, not ignored.
- When an override is set, discovery is skipped. If the configured object doesn't exist the
  check is ✗ ("configured dns service net-system/coredns not found"), never a silent fallback,
  so a stale config gets noticed.
- When discovery finds nothing, the `?` line points at this file.

## Consequences
- Flags like `--dns-service` can come later and win over the file.
