# 0001: Go, client-go, ship as a kubectl plugin binary

Status: Accepted (2026-11-30)

## Context
The tool reads Kubernetes objects and is run next to `kubectl`. Users expect it to honour
their kubeconfig, `--context` and `--namespace` like any other kubectl command.

## Decision
- Go with client-go. Kubeconfig flags come from `k8s.io/cli-runtime` (`genericclioptions`),
  so `--context`, `--kubeconfig` and friends behave exactly like kubectl's.
- The binary is `kubectl-lost`, so `kubectl lost ...` works when it's on `PATH`.
- Cobra for the CLI, because cli-runtime already pulls it in.

## Consequences
- Krew packaging later is just a manifest; nothing in the code depends on it.
- The tool always uses the current or `--context` context and never switches contexts.
