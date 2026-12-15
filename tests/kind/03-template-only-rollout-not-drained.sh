#!/bin/bash
# Bug 2: a pod-template-only change rolls the pods; each host must be drained first.
T=03-template-only-rollout-not-drained; source "$(dirname "$0")/lib.sh"; NS=${NS:-chop-t3}
fresh_ns; ANN=0 apply_chi 2 1000
wait_chi t Completed 400 || SKIP "initial CHI did not complete"
sleep 5; t0=$(date -u +%Y-%m-%dT%H:%M:%SZ)
uid0=$(k -n $NS get pod -o jsonpath='{.items[*].metadata.uid}')
ANN=1 apply_chi 2 1000; sleep 5
wait_chi t Completed 600 || SKIP "template change pass did not complete"
uid1=$(k -n $NS get pod -o jsonpath='{.items[*].metadata.uid}')
[ "$uid0" != "$uid1" ] || SKIP "pods were not rolled"
logs=$(op_logs --since-time=$t0 | grep -E "Exclude host from cluster|No need to exclude host" | grep -c "Exclude host from cluster")
log "hosts excluded from cluster during the rollout: $logs"
[ "$logs" -ge 2 ] && PASS "both hosts drained before the roll" || FAIL "only $logs of 2 hosts drained before their pods were rolled"
