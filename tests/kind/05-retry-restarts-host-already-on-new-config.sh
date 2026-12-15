#!/bin/bash
# Bugs 10 (and #2199): the pod was recreated with the new config by the aborted pass.
# The retry pass must not restart it in place again. Same Abort setup as test 04.
T=05-retry-restarts-host-already-on-new-config; source "$(dirname "$0")/lib.sh"; NS=${NS:-chop-t5}
fresh_ns; export PROP_TIMEOUT=5
REC='    statefulSet:
      update: {timeout: 20, pollInterval: 3, onFailure: abort}'
ANN=0 apply_chi 2 1000 "$REC"
wait_chi t Completed 400 || SKIP "initial CHI did not complete"
P0=$(pod t 0 0)
# the new image does not exist on the node yet -> pod never launches -> update times out -> Abort
LATE=docker.io/clickhouse/clickhouse-server:late
docker exec $NODE ctr -n k8s.io images rm $LATE >/dev/null 2>&1
# restart-only setting change too, so the host IS drained before the roll
ANN=1 IMG=clickhouse/clickhouse-server:late apply_chi 2 1200 "$REC"
t0=$(now); st=
while [ $(( $(now)-t0 )) -lt 360 ]; do st=$(chi_status t); [ "$st" = Aborted ] && break; sleep 3; done
log "CHI status after update: $st"; [ "$st" = Aborted ] || SKIP "pass did not abort (status $st)"
docker exec $NODE ctr -n k8s.io images tag docker.io/clickhouse/clickhouse-server:25.8 $LATE >/dev/null
wait_chi t Completed 400 || { docker exec $NODE ctr -n k8s.io images rm $LATE >/dev/null 2>&1; SKIP "no retry pass completed"; }
docker exec $NODE ctr -n k8s.io images rm $LATE >/dev/null 2>&1
rc=$(k -n $NS get pod $P0 -o jsonpath='{.status.containerStatuses[0].restartCount}')
log "restartCount of $P0 after the retry pass: $rc; running max_connections=$(running_mc $P0)"
[ "$rc" = 0 ] && PASS "retry pass left the already-updated host alone" ||
  FAIL "retry pass restarted $P0 in place (restartCount=$rc) though the recreated pod already had the new config"
