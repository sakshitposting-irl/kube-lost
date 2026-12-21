# 0005: YAML fixtures for unit tests, k3d for real traffic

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
  real.

## Consequences
- Adding a check means adding an overlay and a table row.
- Tests on a real cluster are `hack/e2e.sh` on k3d (`hack/cluster.sh`), not kind. They use
  their own small manifests rather than these fixtures: real pods have to run and answer, so
  that each verdict can be compared with real traffic.
