# 0003: Gather once, run checks as pure functions over a snapshot

Status: Accepted (2026-11-30)

## Context
Checks need to be testable without a cluster, and an RBAC gap in one list call shouldn't kill
the whole run.

## Decision
- `snapshot.Gather` makes every API call up front and returns a `Snapshot`. Failing to get
  pod A or pod B is fatal. Any other failure (for example a forbidden list) is recorded in
  `Snapshot.Errors` and the run continues.
- Each check is a function `Snapshot -> Result`. Checks never call the API.
- A `Result` has a status, a one-line summary, the object at fault, the reasons, and a fix.
  Statuses: `✓` pass, `✗` fail, `?` unknown, `-` skipped (not applicable).
  If a check can't read what it needs, it reports `?`, never `✓`.
- Exit codes: 0 when nothing failed, 1 when any check failed, 2 when the tool itself errored.

## Consequences
- Every check can be unit-tested against fixtures loaded into a fake clientset.
- The probe pass, when it comes, adds results to the same list and uses the same renderer.
