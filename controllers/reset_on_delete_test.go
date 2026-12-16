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
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/internal/inplace"
)

const (
	resetImage   = "factory.talos.dev/metal-installer/abc:v1.14.4"
	resetVersion = "v1.14.4"
)

// resetNode is the Talos node behind a machine being deleted.
type resetNode struct {
	version    string
	versionErr error
	resetErr   error
	resets     int
}

func (n *resetNode) Version(context.Context) (string, error)   { return n.version, n.versionErr }
func (n *resetNode) ApplyConfig(context.Context, []byte) error { return nil }
func (n *resetNode) Upgrade(context.Context, string, func(context.Context) error) error {
	return nil
}
func (n *resetNode) LegacyUpgrade(context.Context, string) error { return nil }
func (n *resetNode) Close() error                                { return nil }
func (n *resetNode) APIServer(context.Context) (inplace.APIServerState, error) {
	return inplace.APIServerState{}, nil
}

func (n *resetNode) Reset(context.Context) error {
	if n.resetErr != nil {
		return n.resetErr
	}

	n.resets++

	return nil
}

type resetFixture struct {
	client     client.Client
	reconciler *TalosConfigReconciler
	node       *resetNode
	now        time.Time
	key        types.NamespacedName
}

type resetOption func(machine *capiv1.Machine, config *bootstrapv1beta2.TalosConfig)

// deleting puts the machine where Cluster API holds it for pre-terminate hooks, or at an
// earlier deletion phase.
func deleting(reason string) resetOption {
	return func(machine *capiv1.Machine, _ *bootstrapv1beta2.TalosConfig) {
		now := metav1.Now()
		machine.DeletionTimestamp = &now
		machine.Finalizers = []string{capiv1.MachineFinalizer}
		machine.Status.Conditions = []metav1.Condition{{
			Type: capiv1.MachineDeletingCondition, Status: metav1.ConditionTrue, Reason: reason,
			LastTransitionTime: now,
		}}
	}
}

func controlPlane() resetOption {
	return func(machine *capiv1.Machine, _ *bootstrapv1beta2.TalosConfig) {
		machine.Labels = map[string]string{capiv1.MachineControlPlaneLabel: ""}
	}
}

func withoutImage() resetOption {
	return func(_ *capiv1.Machine, config *bootstrapv1beta2.TalosConfig) {
		config.Status.ImageFactory = nil
	}
}

func notOptedIn() resetOption {
	return func(_ *capiv1.Machine, config *bootstrapv1beta2.TalosConfig) {
		config.Spec.ResetOnDelete = false
	}
}

func annotated(annotations map[string]string) resetOption {
	return func(machine *capiv1.Machine, _ *bootstrapv1beta2.TalosConfig) {
		machine.Annotations = annotations
	}
}

// newResetFixture is a ready, Machine-owned worker TalosConfig that opted into the reset,
// with its installer image resolved.
func newResetFixture(t *testing.T, opts ...resetOption) *resetFixture {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, capiv1.AddToScheme(scheme))
	require.NoError(t, bootstrapv1beta2.AddToScheme(scheme))

	const owner = "machine-1"

	machine := &capiv1.Machine{
		ObjectMeta: metav1.ObjectMeta{Name: owner, Namespace: testNamespace, UID: "owner-uid"},
		Spec: capiv1.MachineSpec{
			ClusterName: testClusterName, Version: "v1.34.0",
			Bootstrap: capiv1.Bootstrap{DataSecretName: new("machine-1-bootstrap-data")},
		},
		Status: capiv1.MachineStatus{Addresses: []capiv1.MachineAddress{{Type: capiv1.MachineInternalIP, Address: "10.0.0.5"}}},
	}

	config := &bootstrapv1beta2.TalosConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name: owner, Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{{APIVersion: capiv1.GroupVersion.String(), Kind: "Machine", Name: owner, UID: "owner-uid"}},
		},
		Spec: bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", ResetOnDelete: true},
		Status: bootstrapv1beta2.TalosConfigStatus{
			Initialization: bootstrapv1beta2.TalosConfigInitializationStatus{DataSecretCreated: new(true)},
			DataSecretName: "machine-1-bootstrap-data",
			ImageFactory:   &bootstrapv1beta2.ImageFactoryStatus{TalosVersion: resetVersion, InstallerImage: resetImage},
			Conditions:     []metav1.Condition{notPaused()},
		},
	}

	for _, opt := range opts {
		opt(machine, config)
	}

	objects := []client.Object{
		&capiv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: testClusterName, Namespace: testNamespace},
			Spec:       capiv1.ClusterSpec{ControlPlaneEndpoint: capiv1.APIEndpoint{Host: "1.2.3.4", Port: 6443}},
			Status:     capiv1.ClusterStatus{Initialization: capiv1.ClusterInitializationStatus{InfrastructureProvisioned: new(true)}},
		},
		machine, config,
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&bootstrapv1beta2.TalosConfig{}).WithObjects(objects...).Build()

	f := &resetFixture{
		client: c,
		node:   &resetNode{version: resetVersion},
		now:    time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC),
		key:    types.NamespacedName{Namespace: testNamespace, Name: owner},
	}

	f.reconciler = &TalosConfigReconciler{
		Client: c,
		Log:    ctrl.Log.WithName("test"),
		Scheme: scheme,
		NodeClientFactory: func(context.Context, types.NamespacedName, []string) (inplace.NodeClient, error) {
			return f.node, nil
		},
		now: func() time.Time { return f.now },
	}

	return f
}

func (f *resetFixture) reconcile(t *testing.T) ctrl.Result {
	t.Helper()

	result, err := f.reconciler.Reconcile(context.Background(), ctrl.Request{NamespacedName: f.key})
	require.NoError(t, err)

	return result
}

func (f *resetFixture) machine(t *testing.T) *capiv1.Machine {
	t.Helper()

	machine := &capiv1.Machine{}
	require.NoError(t, f.client.Get(context.Background(), f.key, machine))

	return machine
}

// A worker that opted in carries the hook that holds its deletion for the reset, and the
// image its provisioning installs, which the infrastructure provider compares against what
// a previous machine left on the disk.
func TestResetOnDeleteStampsTheMachine(t *testing.T) {
	f := newResetFixture(t)

	assert.Zero(t, f.reconcile(t))

	annotations := f.machine(t).Annotations
	assert.Contains(t, annotations, ResetHookAnnotation)
	assert.Equal(t, resetImage, annotations[InstalledImageAnnotation])
}

func TestResetOnDeleteLeavesOtherMachinesAlone(t *testing.T) {
	for name, opt := range map[string]resetOption{
		"not opted in":           notOptedIn(),
		"control plane machine":  controlPlane(),
		"no image factory image": withoutImage(),
	} {
		t.Run(name, func(t *testing.T) {
			f := newResetFixture(t, opt)

			f.reconcile(t)

			annotations := f.machine(t).Annotations
			assert.NotContains(t, annotations, ResetHookAnnotation)
			assert.NotContains(t, annotations, InstalledImageAnnotation)
		})
	}
}

// Turning the option off must not leave a hook nothing will ever release.
func TestResetOnDeleteTurnedOffReleasesTheMachine(t *testing.T) {
	f := newResetFixture(t, notOptedIn(), annotated(map[string]string{
		ResetHookAnnotation: "", InstalledImageAnnotation: resetImage, "keep": "me",
	}))

	f.reconcile(t)

	assert.Equal(t, map[string]string{"keep": "me"}, f.machine(t).Annotations)
}

func stamped() resetOption {
	return annotated(map[string]string{ResetHookAnnotation: "", InstalledImageAnnotation: resetImage})
}

// The node is only reset once Cluster API has drained it and waits for the hook.
func TestResetOnDeleteWaitsForThePreTerminatePhase(t *testing.T) {
	f := newResetFixture(t, stamped(), deleting(capiv1.MachineDeletingDrainingNodeReason))

	result := f.reconcile(t)

	assert.NotZero(t, result.RequeueAfter)
	assert.Zero(t, f.node.resets)
	assert.Contains(t, f.machine(t).Annotations, ResetHookAnnotation)
}

// The whole sequence: reset, wait for the wipe to settle and the node to go away, then
// say what is left on the disk and let the deletion continue.
func TestResetOnDeleteResetsThenReleases(t *testing.T) {
	f := newResetFixture(t, stamped(), deleting(capiv1.MachineDeletingWaitingForPreTerminateHookReason))

	result := f.reconcile(t)
	assert.NotZero(t, result.RequeueAfter)
	assert.Equal(t, 1, f.node.resets)

	machine := f.machine(t)
	assert.Contains(t, machine.Annotations, ResetHookAnnotation)
	assert.NotContains(t, machine.Annotations, ReusableImageAnnotation)

	// The API going away is not the end of the wipe: the hook is held for the settle time.
	f.node.versionErr = errors.New("connection refused")
	f.now = f.now.Add(defaultResetSettle - time.Second)
	assert.NotZero(t, f.reconcile(t).RequeueAfter)
	assert.Contains(t, f.machine(t).Annotations, ResetHookAnnotation)

	// Settled, but a node that still answers has not shut down.
	f.node.versionErr = nil
	f.now = f.now.Add(2 * time.Second)
	assert.NotZero(t, f.reconcile(t).RequeueAfter)
	assert.Contains(t, f.machine(t).Annotations, ResetHookAnnotation)

	f.node.versionErr = errors.New("connection refused")
	assert.Zero(t, f.reconcile(t))

	machine = f.machine(t)
	assert.NotContains(t, machine.Annotations, ResetHookAnnotation)
	assert.Equal(t, resetImage, machine.Annotations[ReusableImageAnnotation])
	assert.Equal(t, 1, f.node.resets, "the node is reset once")
}

// A node that does not run the image CABPT believes it does is not vouched for: the next
// machine on that disk must be provisioned in full.
func TestResetOnDeleteDoesNotVouchForAnotherVersion(t *testing.T) {
	f := newResetFixture(t, stamped(), deleting(capiv1.MachineDeletingWaitingForPreTerminateHookReason))
	f.node.version = "v1.14.3"

	assert.Zero(t, f.reconcile(t))

	machine := f.machine(t)
	assert.Zero(t, f.node.resets)
	assert.NotContains(t, machine.Annotations, ResetHookAnnotation)
	assert.NotContains(t, machine.Annotations, ReusableImageAnnotation)
}

// An unreachable node, the usual reason a machine is remediated, must not hold its deletion
// forever: the hook is released without vouching for the disk.
func TestResetOnDeleteGivesUpOnAnUnreachableNode(t *testing.T) {
	f := newResetFixture(t, stamped(), deleting(capiv1.MachineDeletingWaitingForPreTerminateHookReason))
	f.node.versionErr = errors.New("no route to host")

	assert.NotZero(t, f.reconcile(t).RequeueAfter)
	assert.Contains(t, f.machine(t).Annotations, ResetHookAnnotation)

	f.now = f.now.Add(defaultResetTimeout + time.Second)
	assert.Zero(t, f.reconcile(t))

	machine := f.machine(t)
	assert.Zero(t, f.node.resets)
	assert.NotContains(t, machine.Annotations, ResetHookAnnotation)
	assert.NotContains(t, machine.Annotations, ReusableImageAnnotation)
}

// A node that was reset but never goes away is not vouched for either.
func TestResetOnDeleteGivesUpOnANodeThatStaysUp(t *testing.T) {
	f := newResetFixture(t, stamped(), deleting(capiv1.MachineDeletingWaitingForPreTerminateHookReason))

	f.reconcile(t)
	require.Equal(t, 1, f.node.resets)

	f.now = f.now.Add(defaultResetTimeout + time.Second)
	assert.Zero(t, f.reconcile(t))

	machine := f.machine(t)
	assert.NotContains(t, machine.Annotations, ResetHookAnnotation)
	assert.NotContains(t, machine.Annotations, ReusableImageAnnotation)
}

// A failed reset call is retried, not counted as a reset.
func TestResetOnDeleteRetriesAFailedReset(t *testing.T) {
	f := newResetFixture(t, stamped(), deleting(capiv1.MachineDeletingWaitingForPreTerminateHookReason))
	f.node.resetErr = errors.New("locked")

	assert.NotZero(t, f.reconcile(t).RequeueAfter)

	f.node.resetErr = nil
	assert.NotZero(t, f.reconcile(t).RequeueAfter)
	assert.Equal(t, 1, f.node.resets)
}

// The infrastructure provider starts provisioning as soon as the configuration is ready, so
// the Machine must already say which image it installs in the reconcile that makes it ready.
func TestResetOnDeleteStampsBeforeTheConfigIsReady(t *testing.T) {
	spec := specWith("v1.14", "siderolabs/nvme-cli")
	spec.ResetOnDelete = true

	f := newImageFactoryFixture(t, spec, newFakeFactory())

	require.NoError(t, f.reconcile(t))
	require.True(t, *f.config(t).Status.Initialization.DataSecretCreated)

	machine := &capiv1.Machine{}
	require.NoError(t, f.client.Get(context.Background(), f.key, machine))

	assert.Equal(t, "factory.example.test/metal-installer/sid-siderolabs/nvme-cli:v1.14.2", machine.Annotations[InstalledImageAnnotation])
	assert.Contains(t, machine.Annotations, ResetHookAnnotation)
}

// A deleting Machine that never asked for a reset is reconciled as it always was.
func TestResetOnDeleteDoesNotChangeOtherDeletions(t *testing.T) {
	f := newResetFixture(t, notOptedIn(), deleting(capiv1.MachineDeletingWaitingForPreTerminateHookReason))

	assert.Zero(t, f.reconcile(t))

	config := &bootstrapv1beta2.TalosConfig{}
	require.NoError(t, f.client.Get(context.Background(), f.key, config))
	assert.NotNil(t, meta.FindStatusCondition(config.Status.Conditions, bootstrapv1beta2.ClientConfigAvailableCondition),
		"the reconcile must reach the usual path")
}
