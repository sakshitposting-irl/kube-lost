# 0002: Static pass first; `--probe` is opt-in and comes later

Status: Accepted (2026-11-30)

## Context
Reading objects is safe in prod and needs only `get`/`list`. Sending real traffic needs
write access and an open decision (ephemeral container vs probe pod).

## Decision
- The default run is read-only and never creates, patches or deletes anything.
- `--probe` is accepted on the command line but returns "not implemented" until the probe
  ADR is written.
- The static pass never prints "all good" when it can't know. If nothing blocks, it says the
  objects show no blocker and lists what it can't see (CNI, cloud firewalls, MTU,
  kube-proxy, the app).

## Consequences
- The first milestone ships without needing a probe image or extra RBAC.
