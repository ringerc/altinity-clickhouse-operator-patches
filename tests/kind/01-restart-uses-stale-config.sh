#!/bin/bash
# Bugs 1, 9, 13: an in-place restart must start from the new config files.
# Racy by nature (depends on kubelet refresh phase), so repeat and count.
T=01-restart-uses-stale-config; source "$(dirname "$0")/lib.sh"
ITER=${ITER:-5}
fresh_ns; apply_chi 1 1000
wait_chi t Completed 300 || SKIP "initial CHI did not complete"
P=$(pod t 0 0); stale=0; ran=0; mc=1000
for i in $(seq 1 $ITER); do
  mc=$((mc+10))
  c0=$(k -n $NS get pod $P -o jsonpath='{.status.containerStatuses[0].restartCount}')
  apply_chi 1 $mc; sleep 5
  wait_chi t Completed 400 || SKIP "iteration $i did not complete"
  c1=$(k -n $NS get pod $P -o jsonpath='{.status.containerStatuses[0].restartCount}')
  got=$(running_mc $P)
  [ "$c1" -gt "$c0" ] || { log "iter $i: no in-place restart ($c0 -> $c1)"; continue; }
  ran=$((ran+1))
  if [ "$got" != "$mc" ]; then stale=$((stale+1)); log "iter $i: STALE running=$got want=$mc"; else log "iter $i: ok ($mc)"; fi
  sleep 70   # let the kubelet catch up before the next change
done
[ $ran -gt 0 ] || SKIP "no in-place restarts happened"
[ $stale -eq 0 ] && PASS "$ran restarts, none stale" || FAIL "$stale of $ran restarts came up with the old value"
