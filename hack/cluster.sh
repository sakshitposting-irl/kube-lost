#!/usr/bin/env bash
# Local k3s test cluster for kubectl-lost: k3s nodes run as Docker containers (k3d),
# with Headlamp installed. Needs Docker and curl; no root.
#
#   hack/cluster.sh up       create the cluster (or start it if stopped), install Headlamp
#   hack/cluster.sh down     delete the cluster and remove its context from ~/.kube/config
#   hack/cluster.sh status   show nodes and Headlamp
#   hack/cluster.sh token    print a Headlamp login token (valid 24h)
#
# up installs kubectl into ~/.local/bin and merges context k3d-lost into ~/.kube/config
# (and switches to it). k3d itself is kept in .cluster/bin (gitignored).
# Overridable: CLUSTER (lost), AGENTS (2), API_PORT (6550), HEADLAMP_PORT (4466),
# KUBECTL_DIR (~/.local/bin).
set -euo pipefail

CLUSTER=${CLUSTER:-lost}
AGENTS=${AGENTS:-2}
API_PORT=${API_PORT:-6550}
HEADLAMP_PORT=${HEADLAMP_PORT:-4466}
HEADLAMP_NODEPORT=30466
KUBECTL_DIR=${KUBECTL_DIR:-$HOME/.local/bin}

K3D_VERSION=v5.9.0
KUBECTL_VERSION=v1.37.3
K3S_IMAGE=rancher/k3s:v1.37.2-k3s1
HEADLAMP_CHART_VERSION=0.46.0

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
BIN=$ROOT/.cluster/bin
CONTEXT=k3d-$CLUSTER
export PATH=$BIN:$KUBECTL_DIR:$PATH

log() { printf '\033[1m==> %s\033[0m\n' "$*" >&2; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

# Every kubectl call names the context, so it never acts on another cluster.
kc() { kubectl --context "$CONTEXT" "$@"; }

arch() {
  [[ $(uname -s) == Linux ]] || die "this script supports Linux only"
  case $(uname -m) in
    x86_64) echo amd64 ;;
    aarch64 | arm64) echo arm64 ;;
    *) die "unsupported CPU: $(uname -m)" ;;
  esac
}

# Download pinned k3d (to .cluster/bin) and kubectl (to KUBECTL_DIR), verifying checksums.
fetch_tools() {
  local a tmp
  a=$(arch)
  if ! "$BIN/k3d" version 2>/dev/null | grep -qF "k3d version $K3D_VERSION"; then
    log "downloading k3d $K3D_VERSION to $BIN"
    mkdir -p "$BIN"
    tmp=$(mktemp -d)
    curl -fsSL -o "$tmp/k3d-linux-$a" "https://github.com/k3d-io/k3d/releases/download/$K3D_VERSION/k3d-linux-$a"
    curl -fsSL -o "$tmp/checksums.txt" "https://github.com/k3d-io/k3d/releases/download/$K3D_VERSION/checksums.txt"
    # checksums.txt lists "<sha256>  _dist/k3d-linux-<arch>"
    local sum
    sum=$(awk -v f="k3d-linux-$a" '$2 ~ ("(^|/)" f "$") {print $1}' "$tmp/checksums.txt")
    [[ -n $sum ]] || die "k3d-linux-$a not listed in checksums.txt"
    (cd "$tmp" && echo "$sum  k3d-linux-$a" | sha256sum -c --quiet -) || die "k3d checksum mismatch"
    install -m 0755 "$tmp/k3d-linux-$a" "$BIN/k3d"
    rm -rf "$tmp"
  fi
  if ! "$KUBECTL_DIR/kubectl" version --client 2>/dev/null | grep -qF "$KUBECTL_VERSION"; then
    log "installing kubectl $KUBECTL_VERSION to $KUBECTL_DIR"
    mkdir -p "$KUBECTL_DIR"
    tmp=$(mktemp -d)
    curl -fsSL -o "$tmp/kubectl" "https://dl.k8s.io/release/$KUBECTL_VERSION/bin/linux/$a/kubectl"
    curl -fsSL -o "$tmp/kubectl.sha256" "https://dl.k8s.io/release/$KUBECTL_VERSION/bin/linux/$a/kubectl.sha256"
    (cd "$tmp" && echo "$(cat kubectl.sha256)  kubectl" | sha256sum -c --quiet -) || die "kubectl checksum mismatch"
    install -m 0755 "$tmp/kubectl" "$KUBECTL_DIR/kubectl"
    rm -rf "$tmp"
  fi
}

cluster_exists() { [[ -x $BIN/k3d ]] && k3d cluster get "$CLUSTER" >/dev/null 2>&1; }

# k3s ships a Helm controller: a HelmChart object is enough, no helm binary needed.
install_headlamp() {
  log "installing Headlamp (chart $HEADLAMP_CHART_VERSION)"
  kc apply -f - <<EOF
apiVersion: helm.cattle.io/v1
kind: HelmChart
metadata:
  name: headlamp
  namespace: kube-system
spec:
  repo: https://kubernetes-sigs.github.io/headlamp/
  chart: headlamp
  version: "$HEADLAMP_CHART_VERSION"
  targetNamespace: headlamp
  createNamespace: true
  valuesContent: |-
    service:
      type: NodePort
      nodePort: $HEADLAMP_NODEPORT
EOF
  log "waiting for Headlamp to roll out"
  local i
  for i in $(seq 1 90); do
    kc -n headlamp get deploy/headlamp >/dev/null 2>&1 && break
    sleep 2
  done
  kc -n headlamp rollout status deploy/headlamp --timeout=180s
  # The NodePort can lag the rollout by a moment; wait until the page actually answers.
  for i in $(seq 1 30); do
    curl -fs -o /dev/null "http://127.0.0.1:$HEADLAMP_PORT/" && return 0
    sleep 2
  done
  die "Headlamp rolled out but http://127.0.0.1:$HEADLAMP_PORT doesn't answer"
}

up() {
  command -v docker >/dev/null || die "docker not found"
  docker info >/dev/null 2>&1 || die "can't reach the Docker daemon (is it running, are you in the docker group?)"
  command -v curl >/dev/null || die "curl not found"
  fetch_tools

  if cluster_exists; then
    log "cluster $CLUSTER already exists; making sure it's started"
    k3d cluster start "$CLUSTER" --wait
    k3d kubeconfig merge "$CLUSTER" --kubeconfig-merge-default --kubeconfig-switch-context >/dev/null
  else
    log "creating k3s cluster $CLUSTER: 1 server + $AGENTS agents ($K3S_IMAGE)"
    # Traefik is off to keep the cluster small; Headlamp is reached through a NodePort.
    # k3d merges the context into ~/.kube/config and switches to it.
    k3d cluster create "$CLUSTER" \
      --image "$K3S_IMAGE" \
      --agents "$AGENTS" \
      --api-port "127.0.0.1:$API_PORT" \
      --port "127.0.0.1:$HEADLAMP_PORT:$HEADLAMP_NODEPORT@server:0" \
      --k3s-arg "--disable=traefik@server:0" \
      --kubeconfig-update-default \
      --kubeconfig-switch-context \
      --wait --timeout 180s
  fi

  kc wait --for=condition=Ready nodes --all --timeout=120s
  kc -n kube-system rollout status deploy/coredns --timeout=120s
  install_headlamp

  cat >&2 <<EOF

Cluster is up. kubectl's current context is now $CONTEXT (~/.kube/config).
  Headlamp:  http://127.0.0.1:$HEADLAMP_PORT   (log in with: hack/cluster.sh token)
  Try:       kubectl get nodes
EOF
}

down() {
  if cluster_exists; then
    log "deleting cluster $CLUSTER (k3d also removes $CONTEXT from ~/.kube/config)"
    k3d cluster delete "$CLUSTER"
  else
    log "no cluster named $CLUSTER"
  fi
  log "done. kubectl stays in $KUBECTL_DIR; k3d stays in $BIN"
}

status() {
  cluster_exists || die "no cluster named $CLUSTER; run: hack/cluster.sh up"
  k3d cluster list "$CLUSTER"
  echo
  kc get nodes -o wide
  echo
  kc -n headlamp get pods,svc
}

token() {
  cluster_exists || die "no cluster named $CLUSTER; run: hack/cluster.sh up"
  kc -n headlamp create token headlamp --duration=24h
}

case ${1:-} in
  up) up ;;
  down) down ;;
  status) status ;;
  token) token ;;
  *)
    sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'
    exit 2
    ;;
esac
