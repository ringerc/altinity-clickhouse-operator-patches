#!/bin/bash
# Shared helpers for the kind-based reproduction suite. Ugly on purpose.
# Env: NS (default chop-t), CH_IMAGE, OP_IMAGE.
set -u
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
NS=${NS:-chop-t}
CH_IMAGE=${CH_IMAGE:-clickhouse/clickhouse-server:25.8}
OP_IMAGE=${OP_IMAGE:-chop-bugs/operator:test}
OPNS=kube-system
CLUSTER=${CLUSTER:-chop-bugs}
NODE=${CLUSTER}-control-plane
# Host->apiserver TLS hangs here (NetSkope); run kubectl inside the kind node.
k() { docker exec -i $NODE kubectl --kubeconfig /etc/kubernetes/admin.conf --request-timeout=60s "$@"; }
load_image() { docker save "$1" | docker exec -i $NODE ctr -n k8s.io images import --local - >/dev/null; }
log() { echo "[$(date +%T)] $*" >&2; }
now() { date +%s; }

# Build the operator binary from this tree and bake an image; load into kind.
build_operator() {
  local out=$HERE/.build; mkdir -p "$out"
  (cd "$ROOT" && CGO_ENABLED=0 go build -o "$out/clickhouse-operator" ./cmd/operator) || return 1
  cp "$HERE/Dockerfile" "$out/"
  docker build -q -t "$OP_IMAGE" "$out" >/dev/null || return 1
  load_image "$OP_IMAGE"
}

install_operator() {
  local b=$ROOT/deploy/operator/clickhouse-operator-install-bundle.yaml
  for i in "$CH_IMAGE"; do
    load_image "$i" || true
  done
  # OPERATOR_IMAGE etc. in the bundle are templated; swap the operator image only.
  sed -e "s#altinity/clickhouse-operator:[0-9.]*#$OP_IMAGE#" "$b" | k apply -f - >/dev/null
  k -n $OPNS patch deploy clickhouse-operator --type json -p \
    '[{"op":"replace","path":"/spec/template/spec/containers/0/imagePullPolicy","value":"Never"},
      {"op":"replace","path":"/spec/template/spec/containers/1/imagePullPolicy","value":"Never"}]' >/dev/null
  k -n $OPNS rollout status deploy/clickhouse-operator --timeout=120s >/dev/null
}

restart_operator() { k -n $OPNS rollout restart deploy/clickhouse-operator >/dev/null; k -n $OPNS rollout status deploy/clickhouse-operator --timeout=120s >/dev/null; }
stop_operator()  { k -n $OPNS scale deploy/clickhouse-operator --replicas=0 >/dev/null; k -n $OPNS wait --for=delete pod -l app=clickhouse-operator --timeout=60s >/dev/null 2>&1; }
start_operator() { k -n $OPNS scale deploy/clickhouse-operator --replicas=1 >/dev/null; k -n $OPNS rollout status deploy/clickhouse-operator --timeout=120s >/dev/null; }
op_logs() { k -n $OPNS logs deploy/clickhouse-operator -c clickhouse-operator "$@"; }

fresh_ns() { k delete ns $NS --ignore-not-found --wait=true >/dev/null; k create ns $NS >/dev/null; }

chi_status() { k -n $NS get chi "${1:-t}" -o jsonpath='{.status.status}' 2>/dev/null; }
wait_chi() { # name status timeout
  local t=$(( $(now) + ${3:-300} )); while [ "$(now)" -lt $t ]; do
    [ "$(chi_status "$1")" = "$2" ] && return 0; sleep 3; done; return 1; }

pod() { echo "chi-${1:-t}-c-${2:-0}-${3:-0}-0"; }  # chi shard replica -> pod name
sql() { local p=$1; shift; k -n $NS exec "$p" -c clickhouse -- clickhouse-client -q "$*" 2>&1; }

# Verdicts: tests assert CORRECT behaviour. FAIL = bug reproduced.
PASS() { echo "PASS  $T: $*"; exit 0; }
FAIL() { echo "FAIL  $T: $*  (bug reproduced)"; exit 1; }
SKIP() { echo "SKIP  $T: $*"; exit 2; }

# apply_chi <replicas> <max_connections> [extra reconcile yaml, 4-space indented lines]
# One shard, N replicas, one restart-only server setting (max_connections).
apply_chi() {
  local reps=$1 mc=$2 rec=${3:-}
  k apply -f - >/dev/null <<YAML
apiVersion: clickhouse.altinity.com/v1
kind: ClickHouseInstallation
metadata: {name: t, namespace: $NS}
spec:
  defaults:
    templates: {podTemplate: p}
  reconcile:
    configMapPropagationTimeout: ${PROP_TIMEOUT:-60}
    host:
      wait: {queries: true, exclude: true, include: true}
$rec
  configuration:
    settings:
      max_connections: $mc
    clusters:
    - name: c
      layout: {shardsCount: 1, replicasCount: $reps}
  templates:
    podTemplates:
    - name: p
      metadata:
        annotations: {bump: "${ANN:-0}"}
      spec:
        containers:
        - name: clickhouse
          image: "${IMG:-$CH_IMAGE}"
          imagePullPolicy: Never
${PROBE:-}
YAML
}
running_mc() { sql "$1" "select value from system.server_settings where name='max_connections'"; }

# pod label state: "yes" when the host is in the Service, "" when drained
ready_label() { k -n $NS get pod "$1" -o jsonpath='{.metadata.labels.clickhouse\.altinity\.com/ready}' 2>/dev/null; }
