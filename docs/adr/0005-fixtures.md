# 0005: One set of YAML fixtures for unit tests now and kind later

Status: Accepted (2026-11-30)

## Context
Every check needs a reproducible failure. A kind cluster per test is slow and isn't needed
to test pure functions (ADR 0003).

## Decision
- `internal/checks/testdata/base.yaml` is a healthy two-namespace setup with policies and
  CoreDNS. Each failure case is a small overlay file that replaces objects by
  kind/namespace/name.
- Unit tests load base plus overlay into a fake clientset, run `Gather` and the checks, then
  assert one check's status and reason, and that no other check failed.
- Fixtures carry pod and EndpointSlice status (IPs, readiness) so the fake cluster looks
  real. The same manifests can later be applied to kind for e2e tests; `apply` ignores
  status.

## Consequences
- Adding a check means adding an overlay and a table row.
- kind e2e is a later milestone (kind isn't installed on the dev box yet).
