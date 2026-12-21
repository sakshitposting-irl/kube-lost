#!/usr/bin/env bash
# Break a real path in several ways and check that kubectl-lost's verdict agrees with what
# real traffic does. Needs the cluster from hack/cluster.sh up.
#
#   hack/e2e.sh
#
# Each case has its own pair of namespaces (e2e-<case>-a, e2e-<case>-b), so they run at the
# same time. Scaling CoreDNS to 0 affects everyone, so it runs last, alone.
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
export KUBECONFIG=$ROOT/.cluster/kubeconfig
export PATH=$ROOT/.cluster/bin:$PATH
[[ -f $KUBECONFIG ]] || { echo "no cluster; run: hack/cluster.sh up" >&2; exit 1; }
CONTEXT=k3d-${CLUSTER:-lost}
kc() { kubectl --context "$CONTEXT" "$@"; }

TMP=$(mktemp -d)
CASES=(healthy wrong-port not-ready netpol dns-egress)
cleanup() {
  kc -n kube-system scale deploy/coredns --replicas=1 >/dev/null || true
  for c in "${CASES[@]}"; do
    kc delete ns "e2e-$c-a" "e2e-$c-b" --ignore-not-found --wait=false >/dev/null || true
  done
  rm -rf "$TMP"
}
trap cleanup EXIT

(cd "$ROOT" && go build -o "$TMP/kubectl-lost" ./cmd/kubectl-lost)

# setup <case> <targetPort> <readiness path>
setup() {
  local a=e2e-$1-a b=e2e-$1-b
  kc apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Namespace
metadata: {name: $a}
---
apiVersion: v1
kind: Namespace
metadata: {name: $b}
---
apiVersion: v1
kind: Pod
metadata: {name: client, namespace: $a, labels: {app: client}}
spec:
  terminationGracePeriodSeconds: 0
  containers: [{name: c, image: "busybox:1.37", command: [sleep, "3600"]}]
---
apiVersion: v1
kind: Pod
metadata: {name: api, namespace: $b, labels: {app: api}}
spec:
  terminationGracePeriodSeconds: 0
  containers:
    - name: c
      image: busybox:1.37
      command: [sh, -c, "mkdir /w && echo ok >/w/index.html && httpd -f -p 8080 -h /w"]
      ports: [{name: http, containerPort: 8080}]
      readinessProbe: {httpGet: {path: $3, port: 8080}, periodSeconds: 1}
---
apiVersion: v1
kind: Service
metadata: {name: api, namespace: $b}
spec: {selector: {app: api}, ports: [{port: 80, targetPort: $2}]}
YAML
  kc -n "$a" wait --for=condition=Ready pod/client --timeout=120s >/dev/null
  kc -n "$b" wait --for=jsonpath='{.status.phase}'=Running pod/api --timeout=120s >/dev/null
}

# traffic <case>: does A really reach B through the Service's name? Prints yes or no.
traffic() {
  if kc -n "e2e-$1-a" exec client -- wget -q -T 3 -O - "http://api.e2e-$1-b.svc.cluster.local" >/dev/null 2>&1; then
    echo yes
  else
    echo no
  fi
}

# expect <case> <traffic: yes|no> <exit code> <text in the output>
# Retries for a while: policies and endpoints take a moment to reach the nodes.
expect() {
  local out code got i
  for i in $(seq 1 15); do
    code=0
    out=$("$TMP/kubectl-lost" --context "$CONTEXT" "e2e-$1-a/client" "e2e-$1-b/api" 2>&1) || code=$?
    got=$(traffic "$1")
    if [[ $got == "$2" && $code == "$3" && $out == *"$4"* ]]; then
      echo "ok    $1 (traffic: $got, exit $code): $4"
      return 0
    fi
    sleep 1
  done
  printf 'FAIL  %s: want traffic %s, exit %s, "%s"; got traffic %s, exit %s:\n%s\n' "$1" "$2" "$3" "$4" "$got" "$code" "$out"
  return 1
}

healthy() {
  setup healthy http /
  expect healthy yes 0 "show no blocker"
}

wrong-port() {
  setup wrong-port web /
  expect wrong-port no 1 'targetPort "web"'
}

not-ready() {
  setup not-ready http /missing
  expect not-ready no 1 "B is not Ready"
}

netpol() {
  setup netpol http /
  kc apply -f - >/dev/null <<YAML
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: api-ingress, namespace: e2e-netpol-b}
spec:
  podSelector: {matchLabels: {app: api}}
  ingress: [{from: [{namespaceSelector: {matchLabels: {team: web}}}]}]
YAML
  expect netpol no 1 "wants namespace labels team=web"
  # Doing what the output says has to fix it.
  kc label ns e2e-netpol-a team=web >/dev/null
  expect netpol yes 0 "allowed by e2e-netpol-b/api-ingress"
}

dns-egress() {
  setup dns-egress http /
  kc apply -f - >/dev/null <<YAML
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: client-egress, namespace: e2e-dns-egress-a}
spec:
  podSelector: {}
  policyTypes: [Egress]
  egress: [{to: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: e2e-dns-egress-b}}}]}]
YAML
  expect dns-egress no 1 "A is blocked from cluster DNS"
}

failed=0
pids=()
for c in "${CASES[@]}"; do
  (trap - EXIT; "$c") >"$TMP/$c.log" 2>&1 &
  pids+=($!)
done
for i in "${!CASES[@]}"; do
  wait "${pids[$i]}" || { failed=1; echo "FAIL  ${CASES[$i]}"; }
  cat "$TMP/${CASES[$i]}.log"
done

kc -n kube-system scale deploy/coredns --replicas=0 >/dev/null
echo "CoreDNS scaled to 0:"
expect healthy no 1 "kube-system/kube-dns: no endpoints" || failed=1
exit $failed
