# Architecture decision records

Short records of the decisions that shape the code. Add one when a choice would be
expensive to reverse; don't write one for anything that's easy to change.

| # | Decision | Status |
|---|---|---|
| [0001](0001-go-kubectl-plugin.md) | Go, client-go, ship as a kubectl plugin binary | Accepted |
| [0002](0002-static-first-probe-later.md) | Static pass first; `--probe` is opt-in and comes later | Accepted |
| [0003](0003-checks-over-a-snapshot.md) | Gather once, run checks as pure functions over a snapshot | Accepted |
| [0004](0004-networkpolicy-evaluation.md) | NetworkPolicy is evaluated as an allow-list | Accepted |
| [0005](0005-fixtures.md) | One set of YAML fixtures for unit tests now and kind later | Accepted |
| [0006](0006-bare-run-checks-dns-and-kube-proxy.md) | A bare `kubectl lost` checks DNS and kube-proxy, then prints help | Accepted |
| [0007](0007-per-context-config.md) | Per-context overrides in `~/.kube/lost.yaml` | Accepted |
| [0008](0008-finding-pods-and-the-port.md) | Finding pods A and B, and which port to check | Accepted |

## Deferred (decide when the work needs it, not before)

- How the probe gets into A's netns: ephemeral container vs temporary probe pod
- Probe image and air-gapped mirroring
- Service mesh detection (Istio/Linkerd)
- CNI-specific policy (Calico, Cilium): v1 reports "can't see"
- Targets other than a pod (`svc/<name>`, hostname, external IP)
- Krew packaging, and whether the name `lost` is free
