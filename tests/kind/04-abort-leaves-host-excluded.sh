#!/bin/bash
# Bugs 4, 11: after a pass Aborts (update timeout shorter than pod start), a host that
# later becomes healthy must be back in the Service and the CHI must not stay stuck.
T=04-abort-leaves-host-excluded; source "$(dirname "$0")/lib.sh"; NS=${NS:-chop-t4}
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
log "ready-label while aborted: '$(ready_label $P0)'"
log "making the image available; the pod should recover without any spec change"
docker exec $NODE ctr -n k8s.io images tag docker.io/clickhouse/clickhouse-server:25.8 $LATE >/dev/null
k -n $NS wait --for=condition=Ready pod/$P0 --timeout=240s >/dev/null || SKIP "pod never became Ready"
sleep 45   # time for anything automatic to re-include the host / retry
lbl=$(ready_label $P0); st=$(chi_status t)
log "pod Ready, ready-label='$lbl', CHI status=$st"
R=0; [ "$lbl" = yes ] && R=1
docker exec $NODE ctr -n k8s.io images rm $LATE >/dev/null 2>&1
[ $R = 1 ] && PASS "healthy host is back in the Service" ||
  FAIL "pod is Ready but ready-label is '$lbl' (excluded from the Service); CHI status=$st"
docker exec $NODE ctr -n k8s.io images rm $LATE >/dev/null 2>&1
