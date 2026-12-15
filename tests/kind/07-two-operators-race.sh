#!/bin/bash
# Bug 12: no leader election. With two operator replicas, one CHI change must be
# reconciled by exactly one of them.
T=07-two-operators-race; source "$(dirname "$0")/lib.sh"; NS=${NS:-chop-t7}
fresh_ns; export PROP_TIMEOUT=5; ANN=0 apply_chi 1 1000
wait_chi t Completed 300 || SKIP "initial CHI did not complete"
k -n $OPNS scale deploy/clickhouse-operator --replicas=2 >/dev/null
k -n $OPNS rollout status deploy/clickhouse-operator --timeout=120s >/dev/null; sleep 10
t0=$(date -u +%Y-%m-%dT%H:%M:%SZ)
ANN=1 apply_chi 1 1000; sleep 60
n=0; for p in $(k -n $OPNS get pod -l app=clickhouse-operator -o name); do
  c=$(k -n $OPNS logs $p -c clickhouse-operator --since-time=$t0 | grep -c "reconcileCR():start:CHI:$NS/t")
  log "$p reconciled the CHI $c time(s)"; [ "$c" -gt 0 ] && n=$((n+1)); done
k -n $OPNS scale deploy/clickhouse-operator --replicas=1 >/dev/null
[ $n -le 1 ] && PASS "one operator reconciled it" || FAIL "$n operator replicas reconciled the same CHI change"
