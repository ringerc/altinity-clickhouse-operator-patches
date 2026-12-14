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
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sTesting "k8s.io/client-go/testing"

	api "github.com/altinity/clickhouse-operator/pkg/apis/clickhouse.altinity.com/v1"
	"github.com/altinity/clickhouse-operator/pkg/interfaces"
	chiLabeler "github.com/altinity/clickhouse-operator/pkg/model/chi/tags/labeler"
)

// When the API server rejects the update that drains or re-admits a host, the labeler must report
// it. The drain is what keeps traffic away from a host about to restart; a swallowed failure lets
// the pass go on as if the host were out of the Services when it is not.
func TestReadyMarkUpdateFailureIsReturned(t *testing.T) {
	w, client, newCR := newReadsWorker()
	cr := w.buildCR(context.Background(), newCR())
	var host *api.Host
	cr.WalkHosts(func(h *api.Host) error {
		if host == nil {
			host = h
		}
		return nil
	})
	require.NotNil(t, host)

	// A pod that is currently in service.
	podMeta := meta.ObjectMeta{
		Name:      w.c.namer.Name(interfaces.NamePod, host),
		Namespace: host.Runtime.Address.Namespace,
	}
	require.True(t, chiLabeler.New(host.GetCR()).AppendLabelReady(&podMeta))
	_, err := client.CoreV1().Pods(podMeta.Namespace).Create(context.Background(), &core.Pod{ObjectMeta: podMeta}, meta.CreateOptions{})
	require.NoError(t, err)

	client.PrependReactor("update", "pods", func(k8sTesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("update rejected")
	})

	t.Run("drain", func(t *testing.T) {
		require.Error(t, w.c.ctrlLabeler.DeleteReadyMarkOnPodAndService(context.Background(), host),
			"the host is still marked ready, the caller must be told")
	})
	t.Run("re-admit", func(t *testing.T) {
		unready := podMeta.DeepCopy()
		require.True(t, chiLabeler.New(host.GetCR()).DeleteLabelReady(unready))
		client.PrependReactor("get", "pods", func(k8sTesting.Action) (bool, runtime.Object, error) {
			return true, &core.Pod{ObjectMeta: *unready}, nil
		})
		require.Error(t, w.c.ctrlLabeler.SetReadyMarkOnPodAndService(context.Background(), host),
			"the host is still not marked ready, the caller must be told")
	})
}
