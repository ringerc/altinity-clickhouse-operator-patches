#!/bin/bash
# Bug 13 premise: a ConfigMap write is not visible in a running pod's volume
# immediately. Plain Kubernetes, no operator. FAIL = lag observed (the operator
# has no signal for it); PASS = file updated within 2s every time.
T=02-kubelet-refresh-lag; source "$(dirname "$0")/lib.sh"
k delete ns lag --ignore-not-found --wait=true >/dev/null; k create ns lag >/dev/null
k -n lag create cm c --from-literal=v=0 >/dev/null
k -n lag apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: {name: p}
spec:
  containers:
  - {name: c, image: "$CH_IMAGE", imagePullPolicy: Never, command: ["sleep", "86400"], volumeMounts: [{name: v, mountPath: /cfg}]}
  volumes: [{name: v, configMap: {name: c}}]
YAML
k -n lag wait --for=condition=Ready pod/p --timeout=120s >/dev/null || SKIP "pod did not start"
max=0
for i in 1 2 3; do
  sleep $((RANDOM%20+5))   # vary the phase against the kubelet sync period
  k -n lag patch cm c --type merge -p "{\"data\":{\"v\":\"$i\"}}" >/dev/null; t0=$(now)
  until [ "$(k -n lag exec p -- cat /cfg/v)" = $i ]; do [ $(( $(now)-t0 )) -gt 180 ] && break; sleep 1; done
  d=$(( $(now)-t0 )); log "write $i visible in pod after ${d}s"; [ $d -gt $max ] && max=$d
done
k delete ns lag --wait=false >/dev/null
[ $max -le 2 ] && PASS "max lag ${max}s" || FAIL "max lag ${max}s between ConfigMap write and the pod seeing it"
