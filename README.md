# kubectl lost

Pod A can't reach pod B. `kubectl lost` reads the objects between them and says in plain
words where the path breaks and what to change. It only reads: it never creates, changes or
deletes anything, and sends no traffic between the pods.

```
$ kubectl lost web/web payments/api
...
✓ pod A       web/web: 10.42.0.5 on node n1, Running, Ready
✓ pod B       payments/api: 10.42.1.7 on node n2, Running, Ready
✓ A's DNS     A uses cluster DNS, and no NetworkPolicy blocks it
✓ service     payments/api: 80 → 8080 (http), its only port
✓ endpoints   payments/api: B is listed and ready
✓ egress      A → B on 8080/TCP: allowed by web/web-egress
✗ ingress     A → B on 8080/TCP: blocked; B isolated by payments/api-ingress and no rule allows it
              payments/api-ingress rule 1: wants namespace labels team=web, but namespace web has kubernetes.io/metadata.name=web
              fix: allow it in one of these policies' ingress rules, or fix the labels

The path breaks at: ingress.
```

## Install

Download a binary from the [releases](https://github.com/sakshitposting-irl/kube-lost/releases)
and put it on your `PATH` as `kubectl-lost`, or:

```
go install github.com/sakshitposting-irl/kube-lost/cmd/kubectl-lost@latest
```

## Use

```
kubectl lost                                    check cluster DNS and kube-proxy
kubectl lost web/web-7d9f payments/api-5c2b     diagnose A -> B
kubectl lost web-7d9f api-5c2b --port 80        bare names are searched for in all namespaces
```

- `--port` is the port A dials: the Service's port. It's B's container port when B is behind a
  headless Service or none. Without `--port`, every port of every Service in front of B is
  checked.
- kubectl's own flags work: `--context`, `-n`, `--kubeconfig`, `--as` and so on. With `-n`,
  bare names are looked for only in that namespace.

| Mark | Meaning |
|---|---|
| ✓ | checked, no problem found |
| ✗ | broken, with the reason and a fix |
| ? | couldn't tell: no permission, or it depends on the CNI |
| - | doesn't apply here |

Exit code: 0 when nothing is broken (`?` counts as not broken), 1 when a check is ✗, 2 when
the tool itself couldn't run.

## What it can't see

The API doesn't show everything. "The objects show no blocker" doesn't mean the path works:

- policies of the CNI itself (Calico GlobalNetworkPolicy, CiliumNetworkPolicy), and whether
  the CNI enforces NetworkPolicy at all
- cloud firewalls, MTU, the rules kube-proxy wrote, service meshes
- the app: whether it listens on that port, TLS, HTTP errors

Sending real traffic from A to confirm (`--probe`) is planned for v2.

## Permissions

`get` and `list` on `pods` and `services`, `list` on `endpointslices.discovery.k8s.io`,
`networkpolicies.networking.k8s.io` and `nodes`, and `get` on `namespaces`. Without some of
them it still runs, and marks what it couldn't check with `?`. It must be able to read pods
A and B.

## Unusual clusters

DNS and kube-proxy are found by their usual names and labels. If yours live elsewhere, say
where, per kube context, in `~/.kube/lost.yaml`; see [examples/lost.yaml](examples/lost.yaml).

## Develop

```
go test ./...
hack/cluster.sh up      # local k3s in Docker, with its own kubeconfig
hack/e2e.sh             # break real paths, compare the verdict with real traffic
hack/cluster.sh down
```

The design decisions are in [docs/adr](docs/adr/README.md). To release, push a `v*` tag.

## License

[Apache 2.0](LICENSE)
