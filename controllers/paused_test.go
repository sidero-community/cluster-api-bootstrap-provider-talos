// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package controllers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/controller-runtime/pkg/event"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
)

// notPaused is the Paused condition of a config that was reconciled before and is not paused.
// Fixtures start with it, the way every config but a brand new one does.
func notPaused() metav1.Condition {
	return metav1.Condition{
		Type:               capiv1.PausedCondition,
		Status:             metav1.ConditionFalse,
		Reason:             capiv1.NotPausedReason,
		LastTransitionTime: metav1.Now(),
	}
}

// neverReconciled drops the Paused condition a fixture starts with.
func neverReconciled() readyOption {
	return func(_ *capiv1.Machine, config *bootstrapv1beta2.TalosConfig, _ *corev1.Secret) {
		config.Status.Conditions = nil
	}
}

func (f *readyFixture) updateCluster(t *testing.T, mutate func(*capiv1.Cluster)) {
	t.Helper()

	cluster := &capiv1.Cluster{}
	require.NoError(t, f.client.Get(context.Background(),
		types.NamespacedName{Namespace: testNamespace, Name: testClusterName}, cluster))

	mutate(cluster)

	require.NoError(t, f.client.Update(context.Background(), cluster))
}

func (f *readyFixture) updateConfig(t *testing.T, mutate func(*bootstrapv1beta2.TalosConfig)) {
	t.Helper()

	config := f.config(t)

	mutate(config)

	require.NoError(t, f.client.Update(context.Background(), config))
}

func (f *readyFixture) paused(t *testing.T) *metav1.Condition {
	t.Helper()

	paused := conditions.Get(f.config(t), capiv1.PausedCondition)
	require.NotNil(t, paused, "the config has no Paused condition")

	return paused
}

// The Cluster API contract asks a provider to say that an object is paused, not only to leave it
// alone: without the condition a config that is not moving looks the same as a broken one.
func TestPausedClusterIsReportedOnTheConfig(t *testing.T) {
	f := newReadyFixture(t)
	f.updateCluster(t, func(cluster *capiv1.Cluster) { cluster.Spec.Paused = new(true) })

	f.reconcile(t)

	paused := f.paused(t)
	assert.Equal(t, metav1.ConditionTrue, paused.Status)
	assert.Equal(t, capiv1.PausedReason, paused.Reason)
	assert.Contains(t, paused.Message, "Cluster spec.paused is set to true")
	assert.Zero(t, f.checks, "a paused config was reconciled")
}

func TestPausedAnnotationIsReportedOnTheConfig(t *testing.T) {
	f := newReadyFixture(t)
	f.updateConfig(t, func(config *bootstrapv1beta2.TalosConfig) {
		config.Annotations = map[string]string{capiv1.PausedAnnotation: ""}
	})

	f.reconcile(t)

	paused := f.paused(t)
	assert.Equal(t, metav1.ConditionTrue, paused.Status)
	assert.Contains(t, paused.Message, "TalosConfig has the cluster.x-k8s.io/paused annotation")
	assert.Zero(t, f.checks, "a paused config was reconciled")
}

// A config says that it is not paused before anything else happens to it, and is reconciled from
// then on.
func TestConfigThatIsNotPausedSaysSo(t *testing.T) {
	f := newReadyFixture(t, neverReconciled())

	f.reconcile(t)

	paused := f.paused(t)
	assert.Equal(t, metav1.ConditionFalse, paused.Status)
	assert.Equal(t, capiv1.NotPausedReason, paused.Reason)

	f.reconcile(t)

	assert.Equal(t, 1, f.checks, "a config that is not paused was not reconciled")
}

func TestUnpausedConfigIsReconciledAgain(t *testing.T) {
	f := newReadyFixture(t)
	f.updateCluster(t, func(cluster *capiv1.Cluster) { cluster.Spec.Paused = new(true) })
	f.reconcile(t)
	require.Equal(t, metav1.ConditionTrue, f.paused(t).Status)

	f.updateCluster(t, func(cluster *capiv1.Cluster) { cluster.Spec.Paused = new(false) })
	f.reconcile(t)

	assert.Equal(t, metav1.ConditionFalse, f.paused(t).Status)

	f.reconcile(t)

	assert.Equal(t, 1, f.checks, "a config that was unpaused was not reconciled")
}

// Pausing a config by annotation is an event of a paused object. It has to reach the reconciler,
// or the condition goes on saying that the config is not paused.
func TestEventsOfAPausedConfigReachTheReconciler(t *testing.T) {
	f := newReadyFixture(t)

	before := f.config(t)
	after := before.DeepCopy()
	after.Annotations = map[string]string{capiv1.PausedAnnotation: ""}

	filter := f.reconciler.eventFilter(context.Background())

	assert.True(t, filter.Update(event.UpdateEvent{ObjectOld: before, ObjectNew: after}), "the update that pauses the config")
	assert.True(t, filter.Create(event.CreateEvent{Object: after}), "a config that is paused when the controller starts")
}

// The watch filter label still decides whose config it is.
func TestEventsOfAConfigForAnotherControllerAreDropped(t *testing.T) {
	f := newReadyFixture(t)
	f.reconciler.WatchFilterValue = "ours"

	theirs := f.config(t)

	ours := theirs.DeepCopy()
	ours.Labels = map[string]string{capiv1.WatchLabel: "ours"}

	filter := f.reconciler.eventFilter(context.Background())

	assert.False(t, filter.Update(event.UpdateEvent{ObjectOld: theirs, ObjectNew: theirs}))
	assert.True(t, filter.Update(event.UpdateEvent{ObjectOld: ours, ObjectNew: ours}))
}

// A paused config is left as it is. Only the Paused condition is written, by the check itself;
// nothing else of the status is, not even the summary of the other conditions.
func TestPausedConfigIsLeftAsItIs(t *testing.T) {
	f := newReadyFixture(t)
	f.updateCluster(t, func(cluster *capiv1.Cluster) { cluster.Spec.Paused = new(true) })

	// The first pass writes the condition, the second finds it written.
	for range 2 {
		f.reconcile(t)

		config := f.config(t)
		require.Equal(t, metav1.ConditionTrue, f.paused(t).Status)
		assert.Len(t, config.Status.Conditions, 1, "conditions of a paused config: %v", config.Status.Conditions)
		assert.Zero(t, config.Status.ObservedGeneration)
	}
}
