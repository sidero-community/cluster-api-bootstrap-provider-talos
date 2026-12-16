// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package v1beta2_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
)

// updateContext carries a non-dry-run admission request, which is what ValidateUpdate reads
// to distinguish a real write from a topology controller dry-run.
func updateContext() context.Context {
	return admission.NewContextWithRequest(context.Background(), admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Update,
		},
	})
}

func config(annotations map[string]string, spec bootstrapv1beta2.TalosConfigSpec) *bootstrapv1beta2.TalosConfig {
	return &bootstrapv1beta2.TalosConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "test",
			Namespace:   "default",
			Annotations: annotations,
		},
		Spec: spec,
	}
}

func withLabels(cfg *bootstrapv1beta2.TalosConfig, labels map[string]string) *bootstrapv1beta2.TalosConfig {
	cfg.Labels = labels

	return cfg
}

func TestValidateUpdate_SpecIsImmutableByDefault(t *testing.T) {
	t.Parallel()

	old := config(nil, bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.12"})
	updated := config(nil, bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.13"})

	_, err := updated.ValidateUpdate(updateContext(), old, updated)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "immutable")
}

// The owning controller stamps the annotation and the desired spec in the same admission
// request, so an in-place update is admitted while immutability holds for everyone else.
func TestValidateUpdate_SpecChangeAdmittedDuringInPlaceUpdate(t *testing.T) {
	t.Parallel()

	annotations := map[string]string{clusterv1.UpdateInProgressAnnotation: ""}

	old := config(nil, bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.12"})
	updated := config(annotations, bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.13"})

	_, err := updated.ValidateUpdate(updateContext(), old, updated)

	require.NoError(t, err)
}

// For a MachinePool the topology controller creates the TalosConfig itself and reconciles
// ClusterClass changes onto it with a real (non dry-run) apply, so immutability must not bind
// the objects it owns.
func TestValidateUpdate_SpecChangeAdmittedForTopologyOwnedConfig(t *testing.T) {
	t.Parallel()

	old := config(nil, bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.12"})
	updated := withLabels(
		config(nil, bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.13"}),
		map[string]string{clusterv1.ClusterTopologyOwnedLabel: ""},
	)

	_, err := updated.ValidateUpdate(updateContext(), old, updated)

	require.NoError(t, err)
}

// Only the topology ownership label opens the escape hatch; any other label leaves the spec
// immutable.
func TestValidateUpdate_SpecChangeRejectedForUnrelatedLabel(t *testing.T) {
	t.Parallel()

	old := config(nil, bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.12"})
	updated := withLabels(
		config(nil, bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.13"}),
		map[string]string{"example.com/owned": ""},
	)

	_, err := updated.ValidateUpdate(updateContext(), old, updated)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "immutable")
}

// Exempting the immutability check must not exempt the rest of validation.
func TestValidateUpdate_StillValidatesForTopologyOwnedConfig(t *testing.T) {
	t.Parallel()

	old := config(nil, bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker"})
	updated := withLabels(
		config(nil, bootstrapv1beta2.TalosConfigSpec{
			GenerateType: "worker",
			Hostname:     bootstrapv1beta2.HostnameSpec{Source: "NotARealSource"},
		}),
		map[string]string{clusterv1.ClusterTopologyOwnedLabel: ""},
	)

	_, err := updated.ValidateUpdate(updateContext(), old, updated)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "hostname")
}

func TestValidateUpdate_UnchangedSpecIsAlwaysAdmitted(t *testing.T) {
	t.Parallel()

	spec := bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.13"}

	_, err := config(nil, spec).ValidateUpdate(updateContext(), config(nil, spec), config(nil, spec))

	require.NoError(t, err)
}

// A config that is stored was admitted once, by the rules of the release that admitted it. A
// write that leaves its spec alone is not the place to hold a later release's rules against it:
// that would refuse labels, owner references and the clean-up of managed fields on a config whose
// spec nobody may change anyway.
func TestValidateUpdate_AnUnchangedSpecIsAdmittedEvenIfItWouldBeRefusedToday(t *testing.T) {
	t.Parallel()

	spec := bootstrapv1beta2.TalosConfigSpec{
		GenerateType: "worker",
		Hostname:     bootstrapv1beta2.HostnameSpec{Source: "NotARealSource"},
	}

	old := config(nil, spec)
	_, err := old.ValidateCreate(context.Background(), old)
	require.Error(t, err, "the spec is meant to be one that validation refuses")

	updated := withLabels(config(nil, spec), map[string]string{"example.com/pool": "workers"})

	_, err = updated.ValidateUpdate(updateContext(), old, updated)

	require.NoError(t, err)
}

// Exempting the immutability check must not exempt the rest of validation.
func TestValidateUpdate_StillValidatesDuringInPlaceUpdate(t *testing.T) {
	t.Parallel()

	annotations := map[string]string{clusterv1.UpdateInProgressAnnotation: ""}

	old := config(nil, bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker"})
	updated := config(annotations, bootstrapv1beta2.TalosConfigSpec{
		GenerateType: "worker",
		Hostname:     bootstrapv1beta2.HostnameSpec{Source: "NotARealSource"},
	})

	_, err := updated.ValidateUpdate(updateContext(), old, updated)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "hostname")
}

func TestIsInPlaceUpdate(t *testing.T) {
	t.Parallel()

	assert.False(t, bootstrapv1beta2.IsInPlaceUpdate(config(nil, bootstrapv1beta2.TalosConfigSpec{})))
	assert.False(t, bootstrapv1beta2.IsInPlaceUpdate(config(map[string]string{"other": "x"}, bootstrapv1beta2.TalosConfigSpec{})))
	assert.True(t, bootstrapv1beta2.IsInPlaceUpdate(
		config(map[string]string{clusterv1.UpdateInProgressAnnotation: ""}, bootstrapv1beta2.TalosConfigSpec{}),
	))
}

// The hash guards against acting on a stale bootstrap data secret, so it has to move when
// either input moves. The Kubernetes version matters because a version bump changes the
// rendered config while leaving the TalosConfig spec untouched.
func TestInPlaceConfigHash(t *testing.T) {
	t.Parallel()

	spec := bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.13"}

	base, err := bootstrapv1beta2.InPlaceConfigHash(spec, "1.34.0", "")
	require.NoError(t, err)

	same, err := bootstrapv1beta2.InPlaceConfigHash(spec, "1.34.0", "")
	require.NoError(t, err)
	assert.Equal(t, base, same, "hash must be stable for identical inputs")

	otherVersion, err := bootstrapv1beta2.InPlaceConfigHash(spec, "1.35.0", "")
	require.NoError(t, err)
	assert.NotEqual(t, base, otherVersion, "a Kubernetes version bump must change the hash")

	otherSpec, err := bootstrapv1beta2.InPlaceConfigHash(
		bootstrapv1beta2.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.12"},
		"1.34.0",
		"",
	)
	require.NoError(t, err)
	assert.NotEqual(t, base, otherSpec, "a spec change must change the hash")

	// The installer image is injected into the rendered config by the infrastructure provider
	// without appearing in the spec, so it has to move the hash too.
	otherImage, err := bootstrapv1beta2.InPlaceConfigHash(spec, "1.34.0",
		"factory.talos.dev/metal-installer/abc:v1.14.0")
	require.NoError(t, err)
	assert.NotEqual(t, base, otherImage, "an installer image change must change the hash")
}
