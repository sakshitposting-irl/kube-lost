# 0008: Finding pods A and B, and which port to check

Status: Accepted (2026-12-03)

## Context
`kubectl lost <pod-a> <pod-b>` first has to find both pods and decide which port the path
uses. Pods rarely talk to each other's IPs directly: almost all traffic goes through a
Service, which forwards its own port (what A dials) to a `targetPort` on B (what B listens on).

Tested on k3s (k3d): a Running but not-Ready pod still answers on its pod IP, while its
Service drops it (EndpointSlice `ready: false`) and requests through the Service time out.

## Decision

### Naming the pods
- A pod is `<ns>/<pod>` or a bare `<pod>`.
- A bare `<pod>` with `-n` is looked for only in that namespace, as with kubectl.
- A bare `<pod>` without `-n` is searched for in all namespaces.
  - Found in more than one: exit 2 and list them ("api-5c2b is in payments, staging; use
    ns/pod"). No guessing.
  - Listing all namespaces is forbidden: look in the context's namespace instead. Not there:
    exit 2, "can't search all namespaces; use ns/pod".
- A pod that doesn't exist or can't be read is a tool error, exit 2 (ADR 0003).
- A and B are the same pod: usage error, exit 2 ("A and B are the same pod").

### Pod checks
- One line per pod: IP, node, phase, readiness.
- Not Running, or no IP yet: ✗, and the per-path checks that follow are skipped, since
  nothing can reach a pod without an IP.
- B Running but not Ready: the pod line stays ✓ with a "not Ready" note. The ✗ belongs to the
  Service check, which says B was dropped from the EndpointSlice for not being Ready. One ✗,
  at the layer that breaks.

### Which path, which port
- The Service path is checked first. Checking B's pod IP directly comes last, to narrow down a
  Service failure (pod IP ✓ but Service ✗ points at the Service layer).
- `--port` is the **Service port**, what A dials and what the user sees in their app's config
  or error. We follow it to B's container port and show both: `80 → 8080 (http)`.
- No `--port`: a Service with one port uses that port, and the output says so.
- No `--port`: a Service with several ports has every port checked, one line each.
- `--port` given but no Service selecting B exposes it: ✗, listing the ports they do expose
  ("no Service in front of B exposes port 80; api has 8080"). That mismatch is most likely
  the bug, so it's a failure, not a `?`.
- Several Services select B: check every one that fits (all of them without `--port`, those
  exposing the port with it), one set of lines per Service.
- No Service selects B: `?` "no Service selects B" with B's labels as a hint, then check B's
  pod IP directly on B's own ports. Here `--port` means B's container port.

## Consequences
- Searching all namespaces needs `list` on Pods cluster-wide; users without it fall back to
  the context's namespace or type `ns/pod`.
- Output grows with the number of Services selecting B. That's the price of never asking the
  user to re-run with a different flag.
- Headless Services (`clusterIP: None`, StatefulSets) are reached via pod IPs from DNS. DNS
  also leaves out not-Ready pods unless `publishNotReadyAddresses` is set, so readiness still
  matters there. The Service's port mapping doesn't apply: A dials the container port. So
  for a headless Service `--port` is the container port, and dialling a Service port whose
  `targetPort` differs is reported.
- The CLI moves to Cobra and `cli-runtime` as ADR 0001 already says, so kubectl's usual flags
  (`-n`, `--context`, `--as`, ...) work. `main.go` currently uses Go's `flag` package.
