// Copyright 2019 Altinity Ltd and/or its affiliates. All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package chi

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"

	api "github.com/altinity/clickhouse-operator/pkg/apis/clickhouse.altinity.com/v1"
	"github.com/altinity/clickhouse-operator/pkg/apis/common/types"
	"github.com/altinity/clickhouse-operator/pkg/chop"
	a "github.com/altinity/clickhouse-operator/pkg/controller/common/announcer"
	"github.com/altinity/clickhouse-operator/pkg/model"
)

func hostWithAddress(name string) *api.Host {
	host := &api.Host{Name: name}
	host.Runtime.Address.ClusterName = "c1"
	host.Runtime.Address.ShardName = "s1"
	host.Runtime.Address.HostName = name
	return host
}

func hostWithServerSettingChange() *api.Host {
	ancestor := &api.ClickHouseInstallation{
		Spec: api.ChiSpec{
			Configuration: &api.Configuration{
				Settings: api.NewSettings().SetScalarsFromMap(map[string]string{"max_concurrent_queries": "10"}),
			},
		},
	}
	cr := &api.ClickHouseInstallation{
		Spec: api.ChiSpec{
			Configuration: &api.Configuration{
				Settings: api.NewSettings().SetScalarsFromMap(map[string]string{"max_concurrent_queries": "20"}),
			},
		},
	}
	cr.SetAncestor(ancestor)
	host := hostWithAddress("r1")
	host.SetCR(cr)
	return host
}

func TestShouldForceRestartHostFollowsCurrentPolicy(t *testing.T) {
	cr := &api.ClickHouseInstallation{}
	host := hostWithAddress("r1")
	host.SetCR(cr)
	w := &worker{a: a.NewAnnouncer(nil, nil)}

	if w.shouldForceRestartHost(context.Background(), host) {
		t.Fatal("a host with no ancestor does not restart")
	}

	ancestor := makeCompletedCR("c1", "s1", "r1")
	shard := ancestor.Spec.Configuration.Clusters[0].Layout.Shards[0]
	shard.Hosts[0].SetCR(ancestor)
	otherAncestor := hostWithAddress("r2")
	otherAncestor.SetCR(ancestor)
	shard.Hosts = append(shard.Hosts, otherAncestor)
	cr.SetAncestor(ancestor)
	cr.Spec.Restart = types.NewString(api.RestartRollingUpdate)

	if !w.shouldForceRestartHost(context.Background(), host) {
		t.Fatal("RollingUpdate is evaluated against the host's current state")
	}
}

func hostReloadabilityDone(cache *reconcileReloadability, host *api.Host) bool {
	value, ok := cache.hosts.Load(host)
	if !ok {
		return false
	}
	entry := value.(*hostReloadability)
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.done
}

func TestReconcileReloadabilityAsksOnce(t *testing.T) {
	host := hostWithServerSettingChange()
	if !model.IsServerSettingsChanged(host) {
		t.Fatal("fixture must change a server setting")
	}
	w := &worker{a: a.NewAnnouncer(nil, nil)}
	cache := &reconcileReloadability{}

	cache.hosts.Store(host, &hostReloadability{
		done:     true,
		settings: model.NewSettingsChangeableWithoutRestart([]string{"logger.level"}),
	})
	if !cache.get(context.Background(), w, host).Contains("logger.level") {
		t.Fatal("a list already fetched for this host is reused")
	}

	// A cancelled query is not an answer. The next check asks again.
	changed := hostWithServerSettingChange()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if cache.get(ctx, w, changed) != nil {
		t.Fatal("a cancelled query leaves configurationRestartPolicy in charge")
	}
	if hostReloadabilityDone(cache, changed) {
		t.Fatal("a failed query must not stay the answer for this reconcile")
	}

	// No server setting changed: nothing to ask, and that is an answer.
	unchanged := hostWithAddress("r3")
	unchanged.SetCR(&api.ClickHouseInstallation{})
	if cache.get(context.Background(), w, unchanged) != nil {
		t.Fatal("a host without server setting changes needs no list")
	}
	if !hostReloadabilityDone(cache, unchanged) {
		t.Fatal("a host without server setting changes is answered without a query")
	}

	fresh := &reconcileReloadability{}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if fresh.get(ctx, w, host).Contains("logger.level") {
		t.Fatal("the next reconcile does not keep the previous list")
	}
}

func TestReconcileReloadabilityConcurrentHosts(t *testing.T) {
	w := &worker{a: a.NewAnnouncer(nil, nil)}
	cache := &reconcileReloadability{}
	host := hostWithServerSettingChange()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if cache.get(ctx, w, host) != nil {
				t.Error("a cancelled query leaves configurationRestartPolicy in charge")
			}
		}()
	}
	wg.Wait()
	if hostReloadabilityDone(cache, host) {
		t.Fatal("a failed query must not stay the answer for this reconcile")
	}
}

func TestReconcileReloadabilityWithoutTask(t *testing.T) {
	w := &worker{}
	if w.reconcileReloadability() == nil {
		t.Fatal("a worker without a task still gets a cache")
	}
	if w.reloadability != nil {
		t.Fatal("a worker without a task must not store a cache: shard goroutines would race on it")
	}
}

// The restart decision for a host is made once per reconcile pass. Time passing during the
// pass (here: the pod crossing the sustained-NotReady threshold while queries drain) must
// not change it, otherwise the host is drained on one answer and restarted on another.
func TestShouldForceRestartHostIsStableWithinPass(t *testing.T) {
	cfg := chop.Config()
	prev := cfg.Reconcile.Recovery.OnStatus.Completed.OnPodNotReady
	cfg.Reconcile.Recovery.OnStatus.Completed.OnPodNotReady = types.NewString(api.RecoveryActionRetry)
	t.Cleanup(func() { cfg.Reconcile.Recovery.OnStatus.Completed.OnPodNotReady = prev })

	cr := newTwoReplicaCR("r1", "r2")
	cr.SetAncestor(newTwoReplicaCR("r1", "r2"))
	host := cr.Spec.Configuration.Clusters[0].Layout.Shards[0].Hosts[0]

	threshold := cfg.CompletedOnPodNotReadyThreshold()
	pod := &core.Pod{Status: core.PodStatus{
		Phase: core.PodRunning,
		Conditions: []core.PodCondition{{
			Type:               core.PodReady,
			Status:             core.ConditionFalse,
			LastTransitionTime: meta.NewTime(time.Now().Add(-threshold / 2)),
		}},
	}}
	w := &worker{
		a: a.NewAnnouncer(nil, nil),
		c: &Controller{kube: &statusFakeKube{pod: &statusFakePod{pod: pod}}},
	}

	before := w.shouldForceRestartHost(context.Background(), host)

	// The pod has now been NotReady past the threshold; desired state is unchanged.
	pod.Status.Conditions[0].LastTransitionTime = meta.NewTime(time.Now().Add(-threshold - time.Minute))

	after := w.shouldForceRestartHost(context.Background(), host)
	require.Equal(t, before, after,
		"the same host with unchanged desired state must get the same restart decision throughout one pass")
}

// Characterization of current behaviour: spec.restart RollingUpdate forces a restart of
// every host on every pass, even a healthy host whose configuration is identical to the
// last completed generation (so it already runs the current config). The decision does
// not change between passes.
func TestShouldForceRestartHostRollingUpdateRestartsUnchangedHostEveryPass(t *testing.T) {
	cr := newTwoReplicaCR("r1", "r2")
	cr.SetAncestor(newTwoReplicaCR("r1", "r2"))
	cr.Spec.Restart = types.NewString(api.RestartRollingUpdate)
	host := cr.Spec.Configuration.Clusters[0].Layout.Shards[0].Hosts[0]

	healthyPod := &core.Pod{Status: core.PodStatus{
		Phase:             core.PodRunning,
		ContainerStatuses: []core.ContainerStatus{{Ready: true}},
	}}
	w := &worker{
		a: a.NewAnnouncer(nil, nil),
		c: &Controller{kube: &statusFakeKube{pod: &statusFakePod{pod: healthyPod}}},
	}

	for pass := 1; pass <= 3; pass++ {
		require.True(t, w.shouldForceRestartHost(context.Background(), host),
			"pass %d: RollingUpdate restarts the host although nothing changed and the pod is healthy", pass)
	}

	cr.Spec.Restart = nil
	require.False(t, w.shouldForceRestartHost(context.Background(), host),
		"without spec.restart RollingUpdate the same unchanged host is not restarted")
}
