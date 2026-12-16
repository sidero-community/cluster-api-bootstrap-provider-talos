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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/internal/configowner"
)

const bootstrapSecretName = "machine-1-bootstrap-data"

// newSecretsScope builds a reconciler and scope for a Machine named machine-1, optionally
// with an existing bootstrap data secret.
func newSecretsScope(t *testing.T, inPlace bool, existing *corev1.Secret) (*TalosConfigReconciler, *TalosConfigScope) {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, capiv1.AddToScheme(scheme))
	require.NoError(t, bootstrapv1beta2.AddToScheme(scheme))

	builder := fake.NewClientBuilder().WithScheme(scheme)
	if existing != nil {
		builder = builder.WithObjects(existing)
	}

	annotations := map[string]string{}
	if inPlace {
		annotations[capiv1.UpdateInProgressAnnotation] = ""
	}

	config := &bootstrapv1beta2.TalosConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "machine-1",
			Namespace:   "default",
			Annotations: annotations,
		},
		Spec: bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker"},
	}

	machine := &capiv1.Machine{
		ObjectMeta: metav1.ObjectMeta{Name: "machine-1", Namespace: "default"},
		Spec:       capiv1.MachineSpec{ClusterName: "test", Version: "v1.34.0"},
	}

	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(machine)
	require.NoError(t, err)

	owned := &unstructured.Unstructured{Object: raw}
	owned.SetAPIVersion(capiv1.GroupVersion.String())
	owned.SetKind("Machine")

	owner := &configowner.ConfigOwner{Unstructured: owned}

	return &TalosConfigReconciler{
		Client: builder.Build(),
		Log:    ctrl.Log.WithName("test"),
		Scheme: scheme,
	}, &TalosConfigScope{
		Config:      config,
		ConfigOwner: owner,
		Cluster:     &capiv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"}},
	}
}

func existingSecret(data, hash string) *corev1.Secret {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: bootstrapSecretName},
		Data:       map[string][]byte{"value": []byte(data)},
	}

	if hash != "" {
		secret.Annotations = map[string]string{bootstrapv1beta2.InPlaceConfigHashAnnotation: hash}
	}

	return secret
}

func readSecret(t *testing.T, r *TalosConfigReconciler, scope *TalosConfigScope) *corev1.Secret {
	t.Helper()

	secret, err := r.fetchSecret(context.Background(), scope.Config, bootstrapSecretName)
	require.NoError(t, err)

	return secret
}

func TestWriteBootstrapData_CreatesSecretWithHash(t *testing.T) {
	t.Parallel()

	r, scope := newSecretsScope(t, false, nil)

	name, err := r.writeBootstrapData(context.Background(), scope, []byte("config-v1"), "hash-1", "")
	require.NoError(t, err)
	assert.Equal(t, bootstrapSecretName, name)

	secret := readSecret(t, r, scope)
	assert.Equal(t, "config-v1", string(secret.Data["value"]))
	assert.Equal(t, "hash-1", secret.Annotations[bootstrapv1beta2.InPlaceConfigHashAnnotation])
}

// Bootstrap data is immutable for the life of a Machine outside an in-place update.
func TestWriteBootstrapData_LeavesExistingSecretAlone(t *testing.T) {
	t.Parallel()

	r, scope := newSecretsScope(t, false, existingSecret("config-v1", "hash-1"))

	_, err := r.writeBootstrapData(context.Background(), scope, []byte("config-v2"), "hash-2", "")
	require.NoError(t, err)

	secret := readSecret(t, r, scope)
	assert.Equal(t, "config-v1", string(secret.Data["value"]), "must not rewrite outside an in-place update")
	assert.Equal(t, "hash-1", secret.Annotations[bootstrapv1beta2.InPlaceConfigHashAnnotation])
}

func TestWriteBootstrapData_RegeneratesDuringInPlaceUpdate(t *testing.T) {
	t.Parallel()

	r, scope := newSecretsScope(t, true, existingSecret("config-v1", "hash-1"))

	_, err := r.writeBootstrapData(context.Background(), scope, []byte("config-v2"), "hash-2", "")
	require.NoError(t, err)

	secret := readSecret(t, r, scope)
	assert.Equal(t, "config-v2", string(secret.Data["value"]))
	assert.Equal(t, "hash-2", secret.Annotations[bootstrapv1beta2.InPlaceConfigHashAnnotation],
		"the new hash is what tells the extension the secret is fresh")
}

// The update runs for many reconciles while the node settles; rewriting an already-current
// secret each time would churn its resourceVersion for no reason.
func TestWriteBootstrapData_SkipsRewriteWhenHashAlreadyMatches(t *testing.T) {
	t.Parallel()

	r, scope := newSecretsScope(t, true, existingSecret("config-v2", "hash-2"))

	before := readSecret(t, r, scope).ResourceVersion

	_, err := r.writeBootstrapData(context.Background(), scope, []byte("config-v2"), "hash-2", "")
	require.NoError(t, err)

	assert.Equal(t, before, readSecret(t, r, scope).ResourceVersion)
}

// The installer image the configuration installs is recorded next to the data, so an
// infrastructure provider can tell that re-imaging a pool member is due without parsing it.
func TestWriteBootstrapData_RecordsTheInstallerImage(t *testing.T) {
	t.Parallel()

	const image = "factory.talos.dev/metal-installer/abc:v1.14.4"

	r, scope := newSecretsScope(t, false, nil)

	_, err := r.writeBootstrapData(context.Background(), scope, []byte("config-v1"), "hash-1", image)
	require.NoError(t, err)

	assert.Equal(t, image, readSecret(t, r, scope).Annotations[bootstrapv1beta2.InstallerImageAnnotation])
}

func TestWriteBootstrapData_RewriteUpdatesTheInstallerImage(t *testing.T) {
	t.Parallel()

	existing := existingSecret("config-v1", "hash-1")
	existing.Annotations[bootstrapv1beta2.InstallerImageAnnotation] = "factory.talos.dev/metal-installer/abc:v1.14.3"

	r, scope := newSecretsScope(t, true, existing)

	_, err := r.writeBootstrapData(context.Background(), scope, []byte("config-v2"), "hash-2", "factory.talos.dev/metal-installer/abc:v1.14.4")
	require.NoError(t, err)

	assert.Equal(t, "factory.talos.dev/metal-installer/abc:v1.14.4",
		readSecret(t, r, scope).Annotations[bootstrapv1beta2.InstallerImageAnnotation])

	// A configuration that no longer names an image must not keep advertising the old one.
	_, err = r.writeBootstrapData(context.Background(), scope, []byte("config-v3"), "hash-3", "")
	require.NoError(t, err)

	assert.NotContains(t, readSecret(t, r, scope).Annotations, bootstrapv1beta2.InstallerImageAnnotation)
}

const (
	placeholderConfig = "providerID: PROVIDER_ID\n"
	testProviderID    = "tinkerbell://default/hw-1"
)

func setOwnerProviderID(t *testing.T, scope *TalosConfigScope) {
	t.Helper()

	require.NoError(t, unstructured.SetNestedField(scope.ConfigOwner.Object, testProviderID, "spec", "providerID"))
}

// Once the Machine has a provider ID a regenerated secret carries it, so that what the secret
// holds is what the node is meant to run. The hash annotation is what the UpdateMachine hook
// judges freshness by, and it is the one for the new spec.
func TestWriteBootstrapData_SubstitutesAKnownProviderID(t *testing.T) {
	t.Parallel()

	r, scope := newSecretsScope(t, true, existingSecret(placeholderConfig, "old"))
	setOwnerProviderID(t, scope)

	_, err := r.writeBootstrapData(context.Background(), scope, []byte(placeholderConfig), "new", "")
	require.NoError(t, err)

	secret := readSecret(t, r, scope)
	assert.Equal(t, "providerID: tinkerbell://default/hw-1\n", string(secret.Data["value"]))
	assert.Equal(t, "new", secret.Annotations[bootstrapv1beta2.InPlaceConfigHashAnnotation])
}

// At first provisioning the Machine has no provider ID: the placeholder is left for the
// infrastructure provider to replace when it copies the secret.
func TestWriteBootstrapData_KeepsThePlaceholderWithoutAProviderID(t *testing.T) {
	t.Parallel()

	r, scope := newSecretsScope(t, false, nil)

	_, err := r.writeBootstrapData(context.Background(), scope, []byte(placeholderConfig), "hash-1", "")
	require.NoError(t, err)

	assert.Equal(t, placeholderConfig, string(readSecret(t, r, scope).Data["value"]))
}

// A pool has one secret for members that each have a provider ID of their own.
func TestWriteBootstrapData_KeepsThePlaceholderForAMachinePool(t *testing.T) {
	t.Parallel()

	r, scope := newSecretsScope(t, false, nil)
	scope.ConfigOwner.SetKind("MachinePool")
	setOwnerProviderID(t, scope)

	_, err := r.writeBootstrapData(context.Background(), scope, []byte(placeholderConfig), "hash-1", "")
	require.NoError(t, err)

	assert.Equal(t, placeholderConfig, string(readSecret(t, r, scope).Data["value"]))
}
