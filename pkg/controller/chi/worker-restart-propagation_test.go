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
	"time"

	meta "k8s.io/apimachinery/pkg/apis/meta/v1"

	api "github.com/altinity/clickhouse-operator/pkg/apis/clickhouse.altinity.com/v1"
	"github.com/altinity/clickhouse-operator/pkg/controller/common"
	a "github.com/altinity/clickhouse-operator/pkg/controller/common/announcer"
	"github.com/altinity/clickhouse-operator/pkg/interfaces"
)

// restartPodFake records when the restart sequence first touches the pod.
// GetRestartCounters is the first step before SHUTDOWN is issued.
type restartPodFake struct {
	interfaces.IKubePod
	firstCall time.Time
}

func (f *restartPodFake) GetRestartCounters(context.Context, ...any) (map[string]int, error) {
	f.firstCall = time.Now()
	return nil, errors.New("stop here: restart sequence started")
}

type restartPodKube struct {
	interfaces.IKube
	pod interfaces.IKubePod
}

func (k *restartPodKube) Pod() interfaces.IKubePod { return k.pod }

// A host that is restarted in place has not been drained, so nothing else
// waits for the kubelet to sync the ConfigMap volume. The restart must wait
// out the propagation timeout, measured from the last ConfigMap update,
// before SHUTDOWN is issued.
func TestHostSoftwareRestartWaitsForConfigMapPropagation(t *testing.T) {
	const timeoutSeconds = 1

	cr := &api.ClickHouseInstallation{ObjectMeta: meta.ObjectMeta{Namespace: "ns", Name: "chi"}}
	cr.GetSpecT().Reconcile = &api.ChiReconcile{}
	cr.GetReconcile().SetConfigMapPropagationTimeout(timeoutSeconds)
	host := hostWithAddress("r1")
	host.SetCR(cr)

	pod := &restartPodFake{}
	task := common.NewTask(nil, nil)
	cmUpdated := time.Now()
	task.SetCmUpdate(cmUpdated)
	w := &worker{
		c:    &Controller{kube: &restartPodKube{pod: pod}},
		a:    a.NewAnnouncer(nil, nil),
		task: task,
	}

	_ = w.hostSoftwareRestart(context.Background(), host)

	if pod.firstCall.IsZero() {
		t.Fatal("restart sequence did not start")
	}
	waited := pod.firstCall.Sub(cmUpdated)
	minWait := timeoutSeconds*time.Second - 100*time.Millisecond
	if waited < minWait {
		t.Fatalf("restart started %v after the ConfigMap update, want at least the %ds propagation timeout",
			waited, timeoutSeconds)
	}
}
