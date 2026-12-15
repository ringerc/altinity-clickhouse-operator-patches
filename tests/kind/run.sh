#!/bin/bash
# Usage: run.sh [setup] [test-glob...]   e.g. ./run.sh setup ; ./run.sh 03 05
# Exit status per test: 0 PASS, 1 FAIL (bug reproduced), 2 SKIP (setup problem).
cd "$(dirname "$0")"; source ./lib.sh
if [ "${1:-}" = setup ]; then
  shift
  kind get clusters | grep -qx "$CLUSTER" || kind create cluster --name "$CLUSTER" --image kindest/node:v1.32.3
  build_operator && install_operator || exit 1
fi
sel=("$@"); [ ${#sel[@]} -eq 0 ] && sel=("")
for s in "${sel[@]}"; do for t in ${s}[0-9]*.sh "${s}"*.sh; do
  [ -f "$t" ] && [ "$t" != run.sh ] && [ "$t" != lib.sh ] && echo "$t"; done; done | sort -u | while read -r t; do ./"$t" 2>&1 | tail -1; done
