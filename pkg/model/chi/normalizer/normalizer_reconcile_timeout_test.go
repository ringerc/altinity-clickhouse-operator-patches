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

package normalizer

import (
	"testing"

	"github.com/stretchr/testify/require"

	chi "github.com/altinity/clickhouse-operator/pkg/apis/clickhouse.altinity.com/v1"
	commonNormalizer "github.com/altinity/clickhouse-operator/pkg/model/common/normalizer"
)

// TestReconcileConfigMapPropagationTimeoutDefault checks that the default timeout applies whenever the
// CR does not set it, not only when the whole reconcile section is absent.
func TestReconcileConfigMapPropagationTimeoutDefault(t *testing.T) {
	normalize := func(t *testing.T, reconcile *chi.ChiReconcile) int {
		t.Helper()
		cr := &chi.ClickHouseInstallation{}
		cr.Name = "chi"
		cr.Namespace = precedenceNamespace
		cr.Spec.Reconcile = reconcile
		got, err := New(nil).CreateTemplated(cr, commonNormalizer.NewOptions[chi.ClickHouseInstallation]())
		require.NoError(t, err)
		return got.Spec.Reconcile.GetConfigMapPropagationTimeout()
	}

	t.Run("no reconcile section", func(t *testing.T) {
		require.Equal(t, 10, normalize(t, nil))
	})

	t.Run("reconcile section without timeout", func(t *testing.T) {
		got := normalize(t, &chi.ChiReconcile{Policy: chi.ReconcilingPolicyWait})
		require.Equal(t, 10, got, "timeout omitted from a non-empty reconcile section must still default to 10")
	})

	t.Run("explicit timeout is kept", func(t *testing.T) {
		got := normalize(t, &chi.ChiReconcile{Policy: chi.ReconcilingPolicyWait, ConfigMapPropagationTimeout: 90})
		require.Equal(t, 90, got)
	})
}
