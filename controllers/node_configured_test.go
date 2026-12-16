// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package controllers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/conditions"
	ctrl "sigs.k8s.io/controller-runtime"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/internal/inplace"
	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/internal/maintenance"
)

func withNodeReady() readyOption {
	return func(machine *capiv1.Machine, _ *bootstrapv1beta2.TalosConfig, _ *corev1.Secret) {
		setNodeReady(machine)
	}
}

func withoutAddresses() readyOption {
	return func(machine *capiv1.Machine, _ *bootstrapv1beta2.TalosConfig, _ *corev1.Secret) {
		machine.Status.Addresses = nil
	}
}

// withResetOnDelete makes the Machine a worker that is reset when it is deleted, which takes
// its deletion down a path of its own through the reconciler.
func withResetOnDelete() readyOption {
	return func(_ *capiv1.Machine, config *bootstrapv1beta2.TalosConfig, _ *corev1.Secret) {
		config.Spec.ResetOnDelete = true
		config.Status.ImageFactory = &bootstrapv1beta2.ImageFactoryStatus{InstallerImage: resetImage, TalosVersion: resetVersion}
	}
}

// withoutRenderedConfig is a Machine whose config has not been rendered yet: the reconcile
// that follows is the one that writes its bootstrap data.
func withoutRenderedConfig() readyOption {
	return func(machine *capiv1.Machine, config *bootstrapv1beta2.TalosConfig, secret *corev1.Secret) {
		machine.Spec.Bootstrap.DataSecretName = nil
		config.Status = bootstrapv1beta2.TalosConfigStatus{Conditions: []metav1.Condition{notPaused()}}
		secret.Name = ""
	}
}

func setNodeReady(machine *capiv1.Machine) {
	conditions.Set(machine, metav1.Condition{
		Type: capiv1.MachineNodeReadyCondition, Status: metav1.ConditionTrue, Reason: capiv1.MachineNodeReadyReason,
	})
}

// deleteMachine starts the Machine's deletion and holds it there, as Cluster API's own
// finalizer does.
func (f *readyFixture) deleteMachine(t *testing.T) {
	t.Helper()

	f.updateMachine(t, func(machine *capiv1.Machine) { machine.Finalizers = []string{capiv1.MachineFinalizer} })

	machine := &capiv1.Machine{}
	require.NoError(t, f.client.Get(context.Background(), f.key, machine))
	require.NoError(t, f.client.Delete(context.Background(), machine))
}

// assertNotReported holds for every config whose node is not known to be in maintenance mode:
// it reports what it reported before this condition existed.
func assertNotReported(t *testing.T, config *bootstrapv1beta2.TalosConfig) {
	t.Helper()

	assert.Nil(t, conditions.Get(config, bootstrapv1beta2.NodeConfiguredCondition))
	assert.True(t, conditions.IsTrue(config, bootstrapv1beta2.TalosConfigReadyCondition))
}

// The Machine shows what Cluster API copies from the config's Ready condition, so that is
// where the state, the address and the way out have to be readable.
func TestNodeInMaintenanceModeIsReported(t *testing.T) {
	f := newReadyFixture(t)
	f.state = maintenance.Maintenance

	assert.Equal(t, time.Minute, f.reconcile(t).RequeueAfter)

	config := f.config(t)
	cond := conditions.Get(config, bootstrapv1beta2.NodeConfiguredCondition)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, "MaintenanceMode", cond.Reason)
	assert.Equal(t, `Talos at 10.0.0.5 is in maintenance mode: it has no machine configuration. `+
		`Apply Secret machine-1-bootstrap-data (key "value") with talosctl apply-config --insecure, `+
		`or delete the Machine to re-provision it.`, cond.Message)
	assert.True(t, conditions.IsFalse(config, bootstrapv1beta2.TalosConfigReadyCondition))

	ready := conditions.Get(config, bootstrapv1beta2.TalosConfigReadyCondition)
	assert.Equal(t, "MaintenanceMode", ready.Reason)
	assert.Contains(t, ready.Message, "Talos at 10.0.0.5 is in maintenance mode")
	assert.Contains(t, ready.Message, "talosctl apply-config --insecure")
}

func TestNodeConfiguredClears(t *testing.T) {
	for name, tc := range map[string]struct {
		opts   []readyOption
		change func(t *testing.T, f *readyFixture)
	}{
		"configured":  {change: func(_ *testing.T, f *readyFixture) { f.state = maintenance.Configured }},
		"unreachable": {change: func(_ *testing.T, f *readyFixture) { f.state = maintenance.Unreachable }},
		"unknown":     {change: func(_ *testing.T, f *readyFixture) { f.state = maintenance.Unknown }},
		"node ready":  {change: func(t *testing.T, f *readyFixture) { f.updateMachine(t, setNodeReady) }},
		"machine deleting": {change: func(t *testing.T, f *readyFixture) {
			f.deleteMachine(t)
		}},
		// A Machine that is held for its reset never reaches the check again.
		"machine deleting, reset asked for": {
			opts:   []readyOption{withResetOnDelete()},
			change: func(t *testing.T, f *readyFixture) { f.deleteMachine(t) },
		},
		"detection off": {change: func(_ *testing.T, f *readyFixture) { f.reconciler.MaintenanceModeDetection = false }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReadyFixture(t, tc.opts...)
			f.state = maintenance.Maintenance

			f.reconcile(t)
			require.NotNil(t, conditions.Get(f.config(t), bootstrapv1beta2.NodeConfiguredCondition))

			tc.change(t, f)
			f.reconcile(t)

			assertNotReported(t, f.config(t))
		})
	}
}

// Nothing is asked of a node that is fine, that is going away, or that has no address to ask.
func TestNodeCheckIsSkipped(t *testing.T) {
	for name, tc := range map[string]struct {
		opts  []readyOption
		setup func(t *testing.T, f *readyFixture)
	}{
		"node ready":       {opts: []readyOption{withNodeReady()}},
		"no addresses":     {opts: []readyOption{withoutAddresses()}},
		"machine deleting": {setup: func(t *testing.T, f *readyFixture) { f.deleteMachine(t) }},
		"detection off":    {setup: func(_ *testing.T, f *readyFixture) { f.reconciler.MaintenanceModeDetection = false }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReadyFixture(t, tc.opts...)
			f.state = maintenance.Maintenance

			if tc.setup != nil {
				tc.setup(t, f)
			}

			assert.Zero(t, f.reconcile(t))

			assert.Zero(t, f.checks)
			assertNotReported(t, f.config(t))
		})
	}
}

// A Machine without a Ready Node is asked about again and again: nothing tells the
// reconciler when a node loses its configuration.
func TestNodeCheckRunsWhileTheNodeIsNotReady(t *testing.T) {
	f := newReadyFixture(t)

	assert.Equal(t, ctrl.Result{RequeueAfter: time.Minute}, f.reconcile(t))

	assert.Equal(t, 1, f.checks)
	assert.Equal(t, nodeCheckCall{
		cluster:   types.NamespacedName{Namespace: testNamespace, Name: testClusterName},
		addresses: []string{"10.0.0.5"},
	}, f.checked)
	assertNotReported(t, f.config(t))
}

// A node that cannot be reached is the expensive one to ask, a connection attempt that runs
// into its deadline, and the least likely to have changed. It is asked about less often, so
// that machines that are powered off do not keep the reconciler from its other work.
func TestUnreachableNodeIsAskedAboutLessOften(t *testing.T) {
	f := newReadyFixture(t)
	f.state = maintenance.Unreachable

	assert.Equal(t, ctrl.Result{RequeueAfter: 5 * time.Minute}, f.reconcile(t))

	assert.Equal(t, 1, f.checks)
	assertNotReported(t, f.config(t))
}

// A config that is still being rendered reports what it always reported: the node check
// belongs to a config that is ready, and this Machine's node has nothing to lose yet.
func TestBootstrappingConfigIsNotChecked(t *testing.T) {
	f := newReadyFixture(t, withoutRenderedConfig())
	f.state = maintenance.Maintenance

	assert.Zero(t, f.reconcile(t))

	config := f.config(t)
	require.True(t, conditions.IsTrue(config, bootstrapv1beta2.DataSecretAvailableCondition), "the config was rendered")
	assert.Zero(t, f.checks)
	assertNotReported(t, config)
}

// A pool's config stands for many nodes; none of them is asked.
func TestMachinePoolConfigIsNotChecked(t *testing.T) {
	enableMachinePools(t)

	f := newFixture(t, fixtureOptions{
		ownerKind:    "MachinePool",
		poolMachines: map[string]string{"pool-1-a": "10.0.0.1"},
	})

	f.reconciler.MaintenanceModeDetection = true
	f.reconciler.NodeCheck = func(context.Context, types.NamespacedName, []string) (maintenance.State, string) {
		t.Error("a MachinePool's nodes were checked")

		return maintenance.Maintenance, "10.0.0.1"
	}

	f.provision(t)
	assert.Zero(t, f.reconcile(t))

	assert.Nil(t, conditions.Get(f.config(t), bootstrapv1beta2.NodeConfiguredCondition))
}

// The authenticated step is the cluster's own credentials against the one address that was
// reached. Whatever keeps it from working, a missing talosconfig included, is an error and
// not a failed reconcile: the probe that follows decides what the node is.
func TestNodeCheckerAuthenticatedStep(t *testing.T) {
	cluster := types.NamespacedName{Namespace: testNamespace, Name: testClusterName}

	for name, tc := range map[string]struct {
		node       *resetNode
		factoryErr error
		wantErr    bool
	}{
		"no client":       {factoryErr: errors.New("no talosconfig"), wantErr: true},
		"version refused": {node: &resetNode{versionErr: errors.New("x509: certificate signed by unknown authority")}, wantErr: true},
		"version answers": {node: &resetNode{version: resetVersion}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReadyFixture(t)
			f.reconciler.NodeClientFactory = func(_ context.Context, key types.NamespacedName, endpoints []string) (inplace.NodeClient, error) {
				assert.Equal(t, cluster, key)
				assert.Equal(t, []string{"10.0.0.5"}, endpoints)

				if tc.factoryErr != nil {
					return nil, tc.factoryErr
				}

				return tc.node, nil
			}

			checker := f.reconciler.nodeChecker(cluster)
			require.NotNil(t, checker.Reach)
			require.NotNil(t, checker.Maintenance)

			err := checker.Authenticated(context.Background(), "10.0.0.5")

			assert.Equal(t, tc.wantErr, err != nil, "error: %v", err)
		})
	}

	t.Run("talosconfig secret missing", func(t *testing.T) {
		f := newReadyFixture(t)

		// The factory the manager runs with, against a cluster that has no talosconfig secret.
		assert.Error(t, f.reconciler.nodeChecker(cluster).Authenticated(context.Background(), "10.0.0.5"))
	})
}
