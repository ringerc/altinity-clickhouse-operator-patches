# Potential reconciler bugs: restart and config rollout

Found while working on upstream #2199 and #2200. Each entry cites the unit test, if there is one,
that supports it. Tests assert the correct behaviour, so a failing test shows the bug is present.

Line numbers are against `origin/0.28.1` at the time of writing and will drift.
Paths are under `pkg/controller/` unless stated.

Evidence levels:
- **reviewer-verified**: an independent review agent read the code and confirmed it; the author
  has not re-checked it.
- **checked**: the author read the cited code.
- **inferred**: reasoning from code, not reproduced or confirmed.

None of these have been reproduced at runtime. Each entry says where to look and what a
reproduction would need. A failing unit test is not a runtime reproduction.

Vocabulary: "ancestor" = the last completed CR spec (`status.normalizedCompleted`), advanced only in
`finalizeReconcileAndMarkCompleted` at the very end of a CR reconcile. "Drain" = remove a host from
Services and the ClickHouse cluster (`descend`, in `chi/worker-wait-exclude-include-restart.go`).
"Host" = one ClickHouse server pod.

---

## 1. In-place restart may not wait for ConfigMap propagation

- **Test:** `TestHostSoftwareRestartWaitsForConfigMapPropagation` (`pkg/controller/chi/worker-restart-propagation_test.go`). Restarts a host in place and asserts the restart starts only after the propagation timeout has elapsed since the ConfigMap update.
- **Where:** `chi/worker-reconciler-chi.go:720-733` (`reconcileHostStatefulSet` -> `hostSoftwareRestart`).
  The wait is `Task.WaitForConfigMapPropagation` (`common/task.go:74`). It is called from descend/ascend
  (`chi/worker-wait-exclude-include-restart.go:294,309`), `chi/worker-reconciler-chi.go:591` and
  `common/statefulset/statefulset-reconciler.go:320`, but not on the in-place restart path (checked by grep).
- **Problem:** when the host is not drained, SHUTDOWN can race the kubelet syncing the ConfigMap
  volume. The server can come back with the old files, the ancestor then advances, and a
  restart-only setting is never applied.
- **When the host is not drained** (`shouldExcludeHost`, same file, ~360-452): single-host shards
  (`HostsCount()==1`, the #2199 repro shape), unhealthy hosts, hosts with no other healthy replica
  in the shard.
- **Evidence:** reviewer-verified (call-site absence checked by me).
- **Reproduce:** single-host shard, change a restart-only setting, with `configMapPropagationTimeout`
  set. Watch whether the SHUTDOWN is issued before that timeout has elapsed since the ConfigMap write.
  A unit test would fake the pod/ClickHouse calls and assert the wait is invoked before restart.
- **Related:** the wait is time-based, and `Task.cmUpdate` is in memory only (see 9).

## 2. Template-only StatefulSet rollouts are not drained

- **Test:** `TestShouldExcludeHostDrainsTemplateOnlyRollout` (`pkg/controller/chi/worker-exclude-template-rollout_test.go`). A Modified host with a healthy peer, no forced restart and no image change must be drained.
- **Where:** `shouldExcludeHost` (`chi/worker-wait-exclude-include-restart.go:360-452`) drains only for
  an image change or when `shouldForceRestartHost` is true. A change that only modifies the pod
  template (host status Modified) falls to the default `false`, so the pod is rolled without drain.
- **Scope:** only where a drain helps: a shard with two or more replicas, the host healthy, and a
  healthy peer to serve. `shouldExcludeHost` already skips the drain, by design, for a single-host
  shard, an unhealthy host, and a shard with no other healthy replica (draining there would empty the
  Service). The bug is that a template-only change skips the drain in the case where an image change or
  a forced restart would get one.
- **Inconsistency:** `hostDisruptionWouldDegradeShard` (`chi/worker-status-helpers.go:287`) uses
  `!Same || forceRestart`, a wider condition than the drain logic.
- **Evidence:** reviewer-verified.
- **Reproduce:** change only a pod template field (e.g. an annotation or resource limit) on a
  multi-replica shard and watch whether the host leaves Services before the pod is replaced.
- **Hazard for fixes:** if a #2199 fix makes `shouldForceRestartHost` false for a caught-up host while a
  template rollout is pending, that host stops being drained.

## 3. `shouldForceRestartHost` answers differently at different points in one pass

- **Test:** `TestShouldForceRestartHostIsStableWithinPass` (`pkg/controller/chi/worker_force_restart_test.go`). Moves the pod's not-ready time past the threshold between two calls and asserts the same decision. The transient server-settings query error is not covered.
- **Where:** `chi/worker.go:164-238`. Callers: `shouldExcludeHost`, `reconcileHostStatefulSet`
  (`chi/worker-reconciler-chi.go:720`), `chi/worker-status-helpers.go:288`, `chi/worker-hooks-events.go:51`,
  CHK `chk/worker-reconciler-chk.go:468` and `chk/worker-raft-safety.go:593`.
- **Problem:** besides the ancestor diff it reads live state: `isPodCrushed` with unknown version,
  `isPodSustainedNotReady` (a time threshold that can flip during the complete-queries wait), and the
  `changeable_without_restart` query whose failure is not cached (`chi/worker.go:287-306`).
  `hostForceRestart` also re-checks stuck-NotReady (`chi/worker-reconciler-chi.go:~852`).
  Drain and restart are decided by separate calls, so they can disagree today. The inputs that can
  change between calls are pod state, the not-ready time threshold, and the server-settings query.
- **Related:** `shouldExcludeHost` deliberately skips drain for unhealthy hosts while the restart goes
  ahead, so undrained restarts already happen.
- **Evidence:** reviewer-verified.
- **Reproduce:** unit-level: fake a pod that becomes sustained-NotReady between two calls, or a
  `server_settings` query that errors once, and compare the answers.
- **Side effect of fixing:** the hooks payload `forceRestart` is an external contract; computing it
  once per host per pass changes its meaning.

## 4. An Abort leaves the host excluded from the Service

- **Test:** `TestShouldRestoreHostToServiceOnAbort` (`pkg/controller/chi/worker-migrator_test.go`). Covers only the deciding function, not its call site. The existing "hard error restores nothing" subtest in the same file encodes the current behaviour.
- **Where:** only Deferred errors re-include a host (`shouldRestoreHostToServiceOnDeferral`);
  an Abort (the #2199 path) does not.
- **Result:** the pod keeps running but its `ready` label and Service annotation stay removed, so it
  takes no Service traffic. It comes back only if a later pass reaches `includeHost` for it, and see 11
  for when a later pass starts.
- **Evidence:** reviewer-verified.
- **Reproduce:** make a pass abort after descend (e.g. force the StatefulSet wait to time out) and
  inspect the pod `ready` label and Service annotation (`chi/labeler/labeler.go`).

## 5. Replication-lag failure leaves a host out of the Service but the pass completes

- **Test:** none. `waitHostHasNoReplicationDelay` polls with a very long timeout and a schemer error reads as zero delay, so the failure cannot happen in a unit test without a timeout hook. The expected behaviour is also undecided.
- **Where:** `catchReplicationLag` failing, then `includeHost` returns nil.
- **Result:** the host stays out of the Service, the pass completes, the ancestor advances. Whether a
  later pass re-includes it is not established here; it stays excluded until something does.
- **Evidence:** reviewer-verified.
- **Reproduce:** fake a replication-lag query failure after a restart and check the final labels and
  that `normalizedCompleted` advanced.

## 6. A crash between descend and ascend leaves the shared ConfigMap with the host's priority lowered

- **Test:** none. The low-priority flag is in memory only and the generator never reads the persisted Service label, so "consistent with the drain state" has no test input until the intended behaviour is chosen.
- **Where:** `chi/worker-wait-exclude-include-restart.go:283-310`; `<priority>1000</priority>` set in
  `pkg/model/chi/config/generator.go:255`.
- **Problem:** descend writes the common ConfigMap with a low priority for the drained host. The write
  itself is atomic; the inconsistency is between the ConfigMap and the Service state. After a crash the
  ConfigMap can keep the host at low priority with nothing to undo it, or the next pass can re-render it
  without the priority while the Service label stays removed. The write is verified; the crash
  consequence is inferred.
- **Why it matters (guess):** ClickHouse distributed queries would prefer other replicas, so load skews;
  I expect results stay correct. Low severity on its own. The next point matters more.
- **Also:** because drain changes the ConfigMap for every drained host in every pass, any fingerprint
  or change time used to decide "config changed" must exclude `remote_servers`, and probably the
  hot-reloaded users config.
- **Evidence:** write is reviewer-verified; crash consequence inferred.

## 7. Labeler errors are silently dropped

- **Test:** `TestReadyMarkUpdateFailureIsReturned` (`pkg/controller/chi/worker-ready-mark_test.go`), with `drain` and `re-admit` subtests. Covers the labeler only, not the two callers that also discard the result.
- **Where:** `chi/labeler/labeler.go:251-290`.
- **Problem:** a drain can fail without the pass noticing, and so can a re-admit (the host then stays
  excluded silently). The labeler discards the update error, and `includeHostIntoService` and
  `excludeHostFromService` discard the labeler result, so the error is lost at two levels.
- **Evidence:** reviewer-verified.

## 8. `spec.restart: RollingUpdate` restarts every host on every pass

- **Test:** `TestShouldForceRestartHostRollingUpdateRestartsUnchangedHostEveryPass` (`pkg/controller/chi/worker_force_restart_test.go`). Passes today: it documents the current behaviour, which may be intended.
- **Where:** `chi/worker.go:210`.
- **Problem:** while the field is set, every host restarts on every pass. After an aborted pass plus
  recovery, or an operator restart, all hosts restart again. Same "forgetting" shape as #2199 (nothing
  records that a restart was done), though #2199 restarts a host already on the new config. Not covered
  by any per-host record or digest.
- **May be by design:** `spec.restart` could be meant as a one-shot trigger the user removes. The test
  documents current behaviour only.
- **Evidence:** reviewer-verified.

## 9. Config-propagation wait state is in memory and optional

- **Test:** `TestHostSoftwareRestartWaitsWhenConfigMapWriteTimeUnknown` (`pkg/controller/chi/worker-restart-propagation_test.go`). A task with no ConfigMap write time must still wait the full timeout before the first in-place restart, and not again for later ones in the same pass.
- **Where:** `common/task.go:34,74-109`.
- **Problem:** `cmUpdate` is lost on operator restart, so the wait is skipped even if the ConfigMap
  changed seconds ago. The wait is also skipped entirely if no propagation timeout is configured,
  and it is time-based, not an observation.
- **Evidence:** checked. See 13 for the wider refresh-gap problem.

## 10. Operator restart replays restarts

- **Test:** none. Nothing records the config a host runs, so the correct behaviour has no test input yet.
- **Where:** `AddFunc` in `chi/controller.go` re-adds every CHI; the diff is against the stale ancestor.
- **Problem:** any CHI whose last pass aborted is restarted again on operator start, a second trigger
  for #2199.
- **Evidence:** reviewer-verified.

## 11. No automatic retry after an Abort

- **Test:** none. Informer and queue wiring; needs a cluster-level test that checks no reconcile starts after an Abort.
- **Where:** `chi/controller.go:714-718` (`prepareCHIUpdate` drops an empty ActionPlan) and
  `chi/worker-pod-retry.go`.
- **Problem:** there is no automatic retry. The 60s informer resync does not start a CHI reconcile.
  After an Abort, a reconcile starts only on a pod going NotReady -> Ready (Aborted CHIs only), a spec
  edit, an operator restart, or an in-memory `time.AfterFunc` timer (lost on operator restart).
- **Evidence:** reviewer-verified.

## 12. CHI controller has no leader election

- **Test:** none. A deployment property.
- **Where:** only the backup controller has it.
- **Problem:** two operator replicas would race on all of the above. Out of scope for this work but
  affects any "remembered state" design.
- **Evidence:** reviewer-verified.

## 13. ConfigMap-to-pod refresh gap is invisible to the operator, and an operator restart forgets it

- **Test:** none. Kubelet refresh behaviour; needs a cluster. The operator-side part is covered by the tests for 1 and 9.
- **Background:** a ConfigMap write returns as soon as the apiserver stores it. The kubelet then
  refreshes the mounted volume on its own schedule (sync period plus cache TTL, so up to a minute or
  more; the exact figure depends on cluster settings and is not checked here). Kubernetes exposes no
  signal for "this pod's volume now has revision N". ConfigMap metadata (annotations, labels) is not
  projected into the volume, only `data`/`binaryData` keys, and the Downward API only exposes the
  pod's own metadata. So neither a ConfigMap annotation nor a label can be read from inside the pod.
- **How the operator copes today:** a time-based wait since the last ConfigMap write
  (`common/task.go:74-109`, see 9), using an in-memory timestamp.
- **Gap A (restart path):** the wait is not applied before an in-place restart (see 1).
- **Gap B (operator restart):** the timestamp is lost when the operator restarts. A new operator
  process has no record that a ConfigMap was written moments ago, so it restarts the host (or
  considers the config propagated) without waiting. The replay of an aborted pass (see 10) is the
  usual way to hit this: the ConfigMap is already written, the pass restarts, the host may start
  with the old files.
- **Gap C (no observation):** the wait is a guess, not a check. Too short and the host restarts with
  old files; too long and every change is slowed. If `configMapPropagationTimeout` is unset there is
  no wait at all.
- **Consequence for designs that record "restarted after X":** a restart (or container start) that
  follows the ConfigMap write only means the new files were loaded if the volume had already
  refreshed. Any record or digest scheme that infers "host runs config N" from a timestamp
  comparison inherits this gap unless it also accounts for the refresh delay (margin) or observes
  the file contents.
- **Possible observation, unverified:** put a generation marker in the ConfigMap `data` (in a key
  excluded from the restart-relevant fingerprint) and read it back from the pod, e.g. via a
  `<macros>` entry visible in `system.macros` after ClickHouse hot-reloads the file (exec is ruled
  out, see the decision below). This would prove the files landed, not that a restart
  happened.
- **Prior art (superficial web survey; mostly unverified beyond the cited docs):**
  - Kubernetes exposes no API that reports which ConfigMap revision a mounted volume holds.
    Propagation is only observable from inside the pod. The kubelet refresh takes up to the sync
    period plus a cache term (roughly 30-90s in blog reports; docs say "as long as the kubelet sync
    period"). The `..data` symlink swap is atomic. `subPath` mounts and env vars never refresh.
  - Reloader and the Helm `checksum/config` annotation change the pod template to force a rolling
    restart. They prove nothing about propagation and do not apply to an in-place restart.
  - The `configmap-reload` sidecar, the Prometheus operator config-reloader and the Thanos reloader
    watch the volume (fsnotify on `..data`, plus periodic file hashing) and call the app's reload
    endpoint. This is the established way to observe propagation, but it needs a sidecar.
  - A marker key in `data` read back from the pod is not an established pattern in any operator
    found.
  - CloudNativePG does not auto-reload its operator config and says to restart the operator pods.
    Flux and Argo do not check in-pod propagation.
- **Decision for now:** no new sidecar (the operator has none for ClickHouse pods) and no reliance on
  `pods/exec`. Stay with the time-based wait (`configMapPropagationTimeout`), made to apply on every
  restart path and not only when the timestamp happens to be in memory. Fallback if the timer proves
  too fragile: a canary variable or macro in the generated config, read back over SQL.
- **Canary check (done, kind, single node, ClickHouse 26.8):** a ConfigMap mounted at `config.d`
  with a `<macros>` entry was updated while the pod ran. The kubelet refreshed the file about 25-35s
  after the update, and `system.macros` showed the new value within the 2s polling interval of the
  file landing, with no container restart (same `startedAt`, restartCount 0). So a macro canary
  works as a "file landed and ClickHouse re-read it" signal over plain SQL. It says nothing about
  restart-only settings being applied. Not checked: operator-mounted layout (the operator mounts
  several ConfigMaps), larger clusters, a ClickHouse that is down or not yet Ready, and how the
  read-back interacts with `config_reload_interval_ms` overrides.
- **Evidence:** the time-based, in-memory nature of the wait is checked; the kubelet refresh timing
  and the operator-restart consequence are inferred.
- **Reproduce:** write a restart-only setting change, kill the operator process right after the
  ConfigMap update and before the host is restarted, start it again, and observe whether the new
  process restarts the host before the kubelet has refreshed the volume (compare the pod's file
  mtime with the container start time).

## 14. Default configMapPropagationTimeout is lost when the reconcile section is set without it

- **Test:** `TestReconcileConfigMapPropagationTimeoutDefault` (`pkg/model/chi/normalizer/normalizer_reconcile_timeout_test.go`). The "reconcile section without timeout" case fails: the timeout normalises to 0, not 10.
- **Where:** `ChiReconcile.SetDefaults` (`pkg/apis/clickhouse.altinity.com/v1/type_reconcile.go`) sets the
  timeout to 10s. `normalizeReconcile` (`pkg/model/chi/normalizer/normalizer.go`, and the CHK copy) calls it
  only when the whole `reconcile` section is nil.
- **Effect:** a CR that sets any other `reconcile` field (for example `policy`) and omits the timeout
  normalises to 0. `HasConfigMapPropagationTimeout` is `> 0`, so every propagation wait is skipped, including
  the in-place restart wait. Operator-level config cannot supply the value; only a
  ClickHouseInstallationTemplate that sets a non-zero timeout can fill it.
- **Test:** `TestReconcileConfigMapPropagationTimeoutDefault` (`pkg/model/chi/normalizer`). Fails today on the
  "reconcile section without timeout" case.
- **Relation:** fix A only takes effect for CRs with a non-zero timeout, so this should land with or before it.
  The 10s default is also shorter than the kubelet lag seen on kind; see 13.

---

## The two upstream issues these relate to

- **#2199:** auto-recovery restarts a host that already runs the new config. The StatefulSet rollout
  recreates the pod, the wait times out, the pass aborts, the ancestor is stale, and recovery
  restarts the host again.
- **#2200:** an in-pod restart is done, then the pod is recreated anyway by the StatefulSet rollout.
  `hostRequiresStatefulSetRollout` compares only container Env and VolumeMounts
  (`chi/worker-reconciler-chi.go`, see also `common/statefulset/statefulset-reconciler.go`), so a
  template change outside those fields is not seen before the in-place restart.

---

## Test status per entry

Tests are Go unit tests, written to assert the correct behaviour, so the "failing" ones fail
today. Seriousness is the author's reading of the code, not reproduced.

| # | Seriousness | Test | Status |
|---|---|---|---|
| 1 | high | `TestHostSoftwareRestartWaitsForConfigMapPropagation` | Failing. Calls `hostSoftwareRestart` directly; needs a different entry point if the fix lands in `reconcileHostStatefulSet` or `hostForceRestart`. |
| 2 | medium-low | `TestShouldExcludeHostDrainsTemplateOnlyRollout`; kind `03` | Failing. Reproduced on kind: pods rolled with no host drained. |
| 3 | low-medium | `TestShouldForceRestartHostIsStableWithinPass` | Failing. Flip faked by moving the pod NotReady time past the threshold; the transient-query-error flip is not covered. |
| 4 | high (with 11) | `TestShouldRestoreHostToServiceOnAbort` | Failing. Covers only the deciding function, not the `reconcileHost` call site. The fix must change the existing "hard error restores nothing" subtest and probably rename the function. |
| 5 | medium-high | none | Blocked. `waitHostHasNoReplicationDelay` polls with a 100-year timeout and a schemer error reads as zero delay, so a failure can't happen in a unit test without a small timeout seam. Expected behaviour undecided (return the lag error is the leading option). |
| 6 | low | none | Blocked. The low-priority drain flag is in memory only; the generator never reads the persisted Service label, so "consistent with drain state" has no input. Needs a choice: render from the label, or force an ascend on recovery. |
| 7 | low-medium | `TestReadyMarkUpdateFailureIsReturned` | Failing. Covers the labeler only; `includeHostIntoService` and `excludeHostFromService` also discard the result and are not covered. |
| 8 | low | `TestShouldForceRestartHostRollingUpdateRestartsUnchangedHostEveryPass` | Passes today; documents current behaviour, which may be by design. |
| 9 | high | `TestHostSoftwareRestartWaitsWhenConfigMapWriteTimeUnknown` | Failing. A new task has no ConfigMap write time, as after an operator restart; the first in-place restart of a pass must still wait the full timeout, and later ones in the same pass must not wait again. |
| 10 | medium | kind `05` (no unit test) | Reproduced on kind: a retry pass restarted in place a pod that already had the new config. Unit test blocked: Nothing records the config a host runs or when config changed; the ancestor is the only record and is stale in this case. Same decision as 9. |
| 11 | amplifies 4 | kind `04` (partial) | Not unit-testable. On kind the retry started when the aborted host's pod went NotReady to Ready, which re-included the host, so the bad case needs an Abort with no pod transition; not reproduced. |
| 12 | out of scope | kind `07` | Reproduced on kind: two operator replicas both reconciled one CHI change. |
| 13 | high | kind `02`, `01` | `02` reproduces the lag (58-67s on an idle pod). `01` did not reproduce stale config after an in-place restart (4 of 4 fine): the container restart appears to refresh the volume first, so the practical impact of 1 and 9 may be lower than assumed. One environment only. |
| 14 | medium | `TestReconcileConfigMapPropagationTimeoutDefault` | Failing on the "reconcile section without timeout" case. |

Open questions, in the order they unblock work:
1. Where "config this host runs" lives (10, and the per-host staleness change). For 9 see the
   proposal below.
2. Failure behaviour and a timeout seam for the replication-lag wait (5).
3. Render from the Service label or force an ascend on recovery (6).

## Reproducing in a live cluster

`tests/kind` has a kind-based suite (see its README) for 1, 2, 4, 9, 10, 11, 12 and 13. It uses no
fault-injection hooks: Abort is induced with an image that is missing from the node, then made
available. Bugs 5 and 6 were not exercised live.

## Proposed handling for 9 (propagation wait lost on operator restart)

When the ConfigMap write time is unknown (new Task, e.g. after an operator
restart), the first in-place restart of a pass waits the full
configMapPropagationTimeout. Later restarts in the same pass do not wait again.
No new stored state. Write timestamps (ConfigMap annotation, managedFields) were
rejected: they only time the apiserver write, not kubelet propagation. Shortening
the wait needs the canary macro read back over SQL (the canary described in 13). Existing
callers treat a zero write time as "ConfigMap unchanged, skip", so the unknown
case needs a restart-specific wait, not a change to that meaning.
