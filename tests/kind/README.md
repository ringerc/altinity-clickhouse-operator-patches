# kind reproduction suite for the reconciler bugs

Scratch-branch only. Each script asserts the correct behaviour, so `FAIL` means the
bug in `docs/potential-reconciler-bugs.md` reproduced. Racy by nature; some need minutes.

    ./run.sh setup        # create kind cluster "chop-bugs", build operator from this tree, install
    ./run.sh 03 05        # run selected tests

`kubectl` runs inside the kind node (`docker exec`), because the host cannot reach the
apiserver port on this machine. Images must exist locally (no pulls, `imagePullPolicy: Never`).
Operator under test is whatever this tree builds, so the suite can be re-run on a fix branch.

| Test | Bug | Observed on the unfixed operator |
|---|---|---|
| 01 | 1, 9 | Not reproduced: 4 of 4 in-place restarts came up with the new value. |
| 02 | 13 | Reproduced: idle pod sees a ConfigMap write 58-67s later. |
| 03 | 2 | Reproduced: pods rolled with no host drained. |
| 04 | 4, 11 | Not reproduced: host drained, pass Aborted, host re-included once its pod went NotReady to Ready. |
| 05 | 10 | Reproduced: the retry pass restarts, in place, a pod that already has the new config. |
| 07 | 12 | Reproduced: two operator replicas both reconcile one CHI change. |

Not covered live: 3, 5, 6, 7, 8 (need fault injection or are unit-level), 14 (unit test).
