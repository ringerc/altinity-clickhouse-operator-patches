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
	"testing"

	"github.com/stretchr/testify/require"
	core "k8s.io/api/core/v1"

	api "github.com/altinity/clickhouse-operator/pkg/apis/clickhouse.altinity.com/v1"
	"github.com/altinity/clickhouse-operator/pkg/apis/common/types"
	a "github.com/altinity/clickhouse-operator/pkg/controller/common/announcer"
)

// newTwoReplicaCR builds a CR with one cluster and one shard holding the named replicas,
// each wired back to the CR and addressed so shard and ancestor lookups resolve.
func newTwoReplicaCR(replicas ...string) *api.ClickHouseInstallation {
	cr := makeCompletedCR("c1", "s1", replicas[0])
	shard := cr.Spec.Configuration.Clusters[0].Layout.Shards[0]
	shard.Hosts = nil
	for _, name := range replicas {
		host := hostWithAddress(name)
		host.SetCR(cr)
		shard.Hosts = append(shard.Hosts, host)
	}
	return cr
}

// A pod template change rolls the pod even though the image and restart policy are
// unchanged, so the host must leave the Services first when a healthy peer can serve.
func TestShouldExcludeHostDrainsTemplateOnlyRollout(t *testing.T) {
	cr := newTwoReplicaCR("r1", "r2")
	cr.SetAncestor(newTwoReplicaCR("r1", "r2"))
	host := cr.Spec.Configuration.Clusters[0].Layout.Shards[0].Hosts[0]
	host.GetReconcileAttributes().SetStatus(types.ObjectStatusModified)

	healthyPod := &core.Pod{Status: core.PodStatus{
		Phase:             core.PodRunning,
		ContainerStatuses: []core.ContainerStatus{{Ready: true}},
	}}
	w := &worker{
		a: a.NewAnnouncer(nil, nil),
		c: &Controller{kube: &statusFakeKube{pod: &statusFakePod{pod: healthyPod}}},
	}

	require.False(t, w.shouldForceRestartHost(context.Background(), host),
		"precondition: nothing forces a software restart, only the pod template differs")
	require.True(t, w.isShardSafeToDisruptHost(context.Background(), host),
		"precondition: the peer is healthy")

	require.True(t, w.shouldExcludeHost(context.Background(), host),
		"a host whose pod is about to be rolled must be drained while a healthy peer serves")
}
