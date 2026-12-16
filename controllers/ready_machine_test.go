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
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/internal/maintenance"
)

// readyFixture is a Machine whose TalosConfig is ready: its bootstrap data secret exists, and
// the Machine has an address but no Node yet.
type readyFixture struct {
	client     client.Client
	reconciler *TalosConfigReconciler
	key        types.NamespacedName

	// state is what the node check reports, a configured node unless a test says otherwise.
	// checks counts how often it ran, and checked holds what it was last asked about.
	state   maintenance.State
	checks  int
	checked nodeCheckCall
}

type nodeCheckCall struct {
	cluster   types.NamespacedName
	addresses []string
}

type readyOption func(machine *capiv1.Machine, config *bootstrapv1beta2.TalosConfig, secret *corev1.Secret)

func withProviderID(id string) readyOption {
	return func(machine *capiv1.Machine, _ *bootstrapv1beta2.TalosConfig, _ *corev1.Secret) {
		machine.Spec.ProviderID = id
	}
}

func withSecretValue(value string) readyOption {
	return func(_ *capiv1.Machine, _ *bootstrapv1beta2.TalosConfig, secret *corev1.Secret) {
		secret.Data = map[string][]byte{"value": []byte(value)}
	}
}

func withSecretData(data map[string][]byte) readyOption {
	return func(_ *capiv1.Machine, _ *bootstrapv1beta2.TalosConfig, secret *corev1.Secret) {
		secret.Data = data
	}
}

// withoutSecret leaves the bootstrap data secret out: a secret without a name is not created.
func withoutSecret() readyOption {
	return func(_ *capiv1.Machine, _ *bootstrapv1beta2.TalosConfig, secret *corev1.Secret) {
		secret.Name = ""
	}
}

func newReadyFixture(t *testing.T, opts ...readyOption) *readyFixture {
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
			Bootstrap: capiv1.Bootstrap{DataSecretName: new(bootstrapSecretName)},
		},
		Status: capiv1.MachineStatus{Addresses: []capiv1.MachineAddress{{Type: capiv1.MachineInternalIP, Address: "10.0.0.5"}}},
	}

	config := &bootstrapv1beta2.TalosConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name: owner, Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{{APIVersion: capiv1.GroupVersion.String(), Kind: "Machine", Name: owner, UID: "owner-uid"}},
		},
		Spec: bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker"},
		Status: bootstrapv1beta2.TalosConfigStatus{
			Initialization: bootstrapv1beta2.TalosConfigInitializationStatus{DataSecretCreated: new(true)},
			DataSecretName: bootstrapSecretName,
			Conditions:     []metav1.Condition{notPaused()},
		},
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: bootstrapSecretName, Namespace: testNamespace,
			Annotations: map[string]string{bootstrapv1beta2.InPlaceConfigHashAnnotation: "hash-1"},
		},
		Data: map[string][]byte{"value": []byte(placeholderConfig)},
	}

	for _, opt := range opts {
		opt(machine, config, secret)
	}

	objects := []client.Object{
		&capiv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: testClusterName, Namespace: testNamespace},
			Spec:       capiv1.ClusterSpec{ControlPlaneEndpoint: capiv1.APIEndpoint{Host: "1.2.3.4", Port: 6443}},
			Status:     capiv1.ClusterStatus{Initialization: capiv1.ClusterInitializationStatus{InfrastructureProvisioned: new(true)}},
		},
		machine, config,
	}

	if secret.Name != "" {
		objects = append(objects, secret)
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&bootstrapv1beta2.TalosConfig{}).WithObjects(objects...).Build()

	f := &readyFixture{
		client: c,
		key:    types.NamespacedName{Namespace: testNamespace, Name: owner},
		state:  maintenance.Configured,
	}

	f.reconciler = &TalosConfigReconciler{
		Client:                   c,
		Log:                      ctrl.Log.WithName("test"),
		Scheme:                   scheme,
		MaintenanceModeDetection: true,
		NodeCheck: func(_ context.Context, cluster types.NamespacedName, addresses []string) (maintenance.State, string) {
			f.checks++
			f.checked = nodeCheckCall{cluster: cluster, addresses: addresses}

			return f.state, "10.0.0.5"
		},
	}

	return f
}

func (f *readyFixture) reconcile(t *testing.T) ctrl.Result {
	t.Helper()

	result, err := f.reconciler.Reconcile(context.Background(), ctrl.Request{NamespacedName: f.key})
	require.NoError(t, err)

	return result
}

func (f *readyFixture) config(t *testing.T) *bootstrapv1beta2.TalosConfig {
	t.Helper()

	config := &bootstrapv1beta2.TalosConfig{}
	require.NoError(t, f.client.Get(context.Background(), f.key, config))

	return config
}

func (f *readyFixture) secret(t *testing.T) *corev1.Secret {
	t.Helper()

	secret := &corev1.Secret{}
	require.NoError(t, f.client.Get(context.Background(),
		types.NamespacedName{Namespace: testNamespace, Name: bootstrapSecretName}, secret))

	return secret
}

func (f *readyFixture) updateMachine(t *testing.T, mutate func(*capiv1.Machine)) {
	t.Helper()

	machine := &capiv1.Machine{}
	require.NoError(t, f.client.Get(context.Background(), f.key, machine))

	mutate(machine)

	require.NoError(t, f.client.Update(context.Background(), machine))
}

// The secret an operator would apply to a node by hand carries the Machine's provider ID, not
// the placeholder. What marks it as rendered for the current spec is left alone.
func TestReadyMachineSecretGetsTheProviderID(t *testing.T) {
	f := newReadyFixture(t, withProviderID(testProviderID))

	f.reconcile(t)

	secret := f.secret(t)
	assert.Equal(t, "providerID: tinkerbell://default/hw-1\n", string(secret.Data["value"]))
	assert.Equal(t, "hash-1", secret.Annotations[bootstrapv1beta2.InPlaceConfigHashAnnotation])
}

// Before the infrastructure is provisioned there is nothing to put in its place, and the
// infrastructure provider still has to find the placeholder.
func TestReadyMachineSecretKeepsThePlaceholderWithoutAProviderID(t *testing.T) {
	f := newReadyFixture(t)

	f.reconcile(t)

	assert.Equal(t, placeholderConfig, string(f.secret(t).Data["value"]))
}

func TestReadyMachineSecretIsNotRewrittenWithoutThePlaceholder(t *testing.T) {
	f := newReadyFixture(t, withProviderID(testProviderID), withSecretValue("providerID: tinkerbell://default/hw-1\n"))

	before := f.secret(t).ResourceVersion

	f.reconcile(t)

	assert.Equal(t, before, f.secret(t).ResourceVersion)
}

func TestReadyMachineSecretFollowsAProviderIDThatAppearsLater(t *testing.T) {
	f := newReadyFixture(t)

	f.reconcile(t)
	require.Equal(t, placeholderConfig, string(f.secret(t).Data["value"]))

	f.updateMachine(t, func(machine *capiv1.Machine) { machine.Spec.ProviderID = testProviderID })
	f.reconcile(t)

	assert.Equal(t, "providerID: tinkerbell://default/hw-1\n", string(f.secret(t).Data["value"]))
}

// A secret that is gone, or that holds something else, is not this step's to repair, and it
// must not fail the reconcile of a config that is otherwise ready.
func TestReadyMachineToleratesAnUnusableSecret(t *testing.T) {
	for name, opt := range map[string]readyOption{
		"secret removed": withoutSecret(),
		"no value key":   withSecretData(map[string][]byte{"other": []byte("x")}),
	} {
		t.Run(name, func(t *testing.T) {
			f := newReadyFixture(t, withProviderID(testProviderID), opt)

			f.reconcile(t)
		})
	}
}

// A pool has one secret for members that each have a provider ID of their own, which CABPT
// substitutes per member when it applies the configuration.
func TestReadyMachinePoolSecretKeepsThePlaceholder(t *testing.T) {
	enableMachinePools(t)

	f := newFixture(t, fixtureOptions{
		ownerKind:        "MachinePool",
		poolMachines:     map[string]string{"pool-1-a": "10.0.0.1"},
		providerIDs:      map[string]string{"pool-1-a": "tinkerbell://hw/node-a"},
		strategicPatches: []string{providerIDPatch},
	})

	f.provision(t)
	f.reconcile(t)

	assert.Contains(t, string(f.secret(t).Data["value"]), "PROVIDER_ID")
}
