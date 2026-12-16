// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package v1beta2_test

import (
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	bootstrapv1alpha3 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1alpha3"
	bootstrapv1beta1 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta1"
	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
)

// servedVersions starts an API server with the provider's CRDs as they are generated, and the
// provider's webhooks behind them: conversion between the versions, and validation. It needs
// envtest's binaries (KUBEBUILDER_ASSETS), and the test is skipped without them.
func servedVersions(t *testing.T) client.Client {
	t.Helper()

	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("set KUBEBUILDER_ASSETS to run the API versions against an API server")
	}

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	require.NoError(t, bootstrapv1alpha3.AddToScheme(scheme))
	require.NoError(t, bootstrapv1beta1.AddToScheme(scheme))
	require.NoError(t, bootstrapv1beta2.AddToScheme(scheme))

	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{crdDir},
		ErrorIfCRDPathMissing: true,
		// The scheme is how envtest knows which CRDs convert through a webhook.
		CRDInstallOptions:     envtest.CRDInstallOptions{Scheme: scheme},
		WebhookInstallOptions: envtest.WebhookInstallOptions{Paths: []string{"../../config/webhook/manifests.yaml"}},
	}

	cfg, err := env.Start()
	require.NoError(t, err)

	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Logf("stopping envtest: %v", err)
		}
	})

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:  scheme,
		Metrics: metricsserver.Options{BindAddress: "0"},
		WebhookServer: webhook.NewServer(webhook.Options{
			Host:    env.WebhookInstallOptions.LocalServingHost,
			Port:    env.WebhookInstallOptions.LocalServingPort,
			CertDir: env.WebhookInstallOptions.LocalServingCertDir,
		}),
	})
	require.NoError(t, err)
	require.NoError(t, (&bootstrapv1beta2.TalosConfig{}).SetupWebhookWithManager(mgr))
	require.NoError(t, (&bootstrapv1beta2.TalosConfigTemplate{}).SetupWebhookWithManager(mgr))

	go func() {
		if err := mgr.Start(t.Context()); err != nil {
			t.Errorf("running the manager: %v", err)
		}
	}()

	address := net.JoinHostPort(env.WebhookInstallOptions.LocalServingHost, strconv.Itoa(env.WebhookInstallOptions.LocalServingPort))

	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		conn, err := net.DialTimeout("tcp", address, time.Second)
		if assert.NoError(collect, err) {
			_ = conn.Close()
		}
	}, 30*time.Second, 200*time.Millisecond, "the webhook server did not come up")

	c, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	return c
}

// One object, three names for it: whichever version it is written in, it is stored as v1beta2 and
// reads the same in all of them.
func TestEveryServedVersionReadsWhatAnotherWrote(t *testing.T) {
	c := servedVersions(t)
	ctx := t.Context()

	crd := &apiextensionsv1.CustomResourceDefinition{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "talosconfigs.bootstrap.cluster.x-k8s.io"}, crd))
	require.Equal(t, apiextensionsv1.WebhookConverter, crd.Spec.Conversion.Strategy, "the versions are meant to convert through the provider")

	spec := bootstrapv1beta2.TalosConfigSpec{
		GenerateType:  "worker",
		TalosVersion:  "v1.14",
		Hostname:      bootstrapv1beta2.HostnameSpec{Source: bootstrapv1beta2.HostnameSourceMachineName},
		ImageFactory:  &bootstrapv1beta2.ImageFactorySpec{Extensions: []string{"siderolabs/nvme-cli"}},
		RestrictJoin:  true,
		ResetOnDelete: true,
	}

	t.Run("written as v1beta1", func(t *testing.T) {
		written := &bootstrapv1beta1.TalosConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "from-v1beta1", Namespace: metav1.NamespaceDefault},
			Spec: bootstrapv1beta1.TalosConfigSpec{
				GenerateType:  "worker",
				TalosVersion:  "v1.14",
				Hostname:      bootstrapv1beta1.HostnameSpec{Source: bootstrapv1beta1.HostnameSourceMachineName},
				ImageFactory:  &bootstrapv1beta1.ImageFactorySpec{Extensions: []string{"siderolabs/nvme-cli"}},
				RestrictJoin:  true,
				ResetOnDelete: true,
			},
		}
		require.NoError(t, c.Create(ctx, written))

		hub := &bootstrapv1beta2.TalosConfig{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(written), hub))
		require.Equal(t, spec, hub.Spec)
		require.NotContains(t, hub.Annotations, "cluster.x-k8s.io/conversion-data")

		// The status is written by the controller, in the hub version, and read by everyone.
		hub.Status.DataSecretName = "from-v1beta1-bootstrap-data"
		hub.Status.Initialization.DataSecretCreated = new(true)
		hub.Status.Conditions = []metav1.Condition{{
			Type: "Ready", Status: metav1.ConditionTrue, Reason: "Ready", LastTransitionTime: metav1.Now(),
		}}
		require.NoError(t, c.Status().Update(ctx, hub))

		read := &bootstrapv1beta1.TalosConfig{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(written), read))
		require.Equal(t, written.Spec, read.Spec)
		require.Equal(t, "from-v1beta1-bootstrap-data", read.Status.DataSecretName)
		require.Equal(t, new(true), read.Status.Initialization.DataSecretCreated)
		require.Len(t, read.Status.Conditions, 1)

		oldest := &bootstrapv1alpha3.TalosConfig{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(written), oldest))
		require.Equal(t, "worker", oldest.Spec.GenerateType)
		require.True(t, oldest.Status.Ready)
	})

	t.Run("written as v1beta2", func(t *testing.T) {
		written := &bootstrapv1beta2.TalosConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "from-v1beta2", Namespace: metav1.NamespaceDefault},
			Spec:       spec,
		}
		require.NoError(t, c.Create(ctx, written))

		read := &bootstrapv1beta1.TalosConfig{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(written), read))
		require.Equal(t, "v1.14", read.Spec.TalosVersion)
		require.Equal(t, []string{"siderolabs/nvme-cli"}, read.Spec.ImageFactory.Extensions)
		require.True(t, read.Spec.RestrictJoin)
		require.True(t, read.Spec.ResetOnDelete)
		require.NotContains(t, read.Annotations, "cluster.x-k8s.io/conversion-data")
	})

	t.Run("written as v1alpha3", func(t *testing.T) {
		written := &bootstrapv1alpha3.TalosConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "from-v1alpha3", Namespace: metav1.NamespaceDefault},
			Spec:       bootstrapv1alpha3.TalosConfigSpec{GenerateType: "controlplane", TalosVersion: "v1.14"},
		}
		require.NoError(t, c.Create(ctx, written))

		middle := &bootstrapv1beta1.TalosConfig{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(written), middle))
		require.Equal(t, "controlplane", middle.Spec.GenerateType)
		require.Equal(t, "v1.14", middle.Spec.TalosVersion)

		hub := &bootstrapv1beta2.TalosConfig{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(written), hub))
		require.Equal(t, "controlplane", hub.Spec.GenerateType)
		require.Equal(t, "v1.14", hub.Spec.TalosVersion)
	})

	// The oldest version has no place for much of the spec. A client that reads a config in it and
	// writes it back must not lose the rest -- and could not: the spec is immutable, so a round
	// trip that dropped a field would be refused as a change of the spec.
	t.Run("a write through v1alpha3 keeps what only newer versions hold", func(t *testing.T) {
		written := &bootstrapv1beta2.TalosConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "kept-through-v1alpha3", Namespace: metav1.NamespaceDefault},
			Spec:       spec,
		}
		require.NoError(t, c.Create(ctx, written))

		oldest := &bootstrapv1alpha3.TalosConfig{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(written), oldest))

		oldest.Labels = map[string]string{"example.com/pool": "workers"}
		require.NoError(t, c.Update(ctx, oldest))

		hub := &bootstrapv1beta2.TalosConfig{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(written), hub))
		require.Equal(t, spec, hub.Spec)
		require.Equal(t, "workers", hub.Labels["example.com/pool"])
	})

	t.Run("a list holds all of them in any version", func(t *testing.T) {
		for _, list := range []client.ObjectList{
			&bootstrapv1alpha3.TalosConfigList{}, &bootstrapv1beta1.TalosConfigList{}, &bootstrapv1beta2.TalosConfigList{},
		} {
			require.NoError(t, c.List(ctx, list, client.InNamespace(metav1.NamespaceDefault)))
		}

		list := &bootstrapv1beta1.TalosConfigList{}
		require.NoError(t, c.List(ctx, list, client.InNamespace(metav1.NamespaceDefault)))
		require.Len(t, list.Items, 4)
	})

	t.Run("the stored version is v1beta2", func(t *testing.T) {
		require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "talosconfigs.bootstrap.cluster.x-k8s.io"}, crd))
		require.Equal(t, []string{"v1beta2"}, crd.Status.StoredVersions)
	})
}

// The validation is registered for v1beta2 alone, and the API server converts what arrives in
// another version before it asks: an older version is no way around it.
func TestValidationCoversEveryServedVersion(t *testing.T) {
	c := servedVersions(t)
	ctx := t.Context()

	t.Run("an invalid object is refused in v1beta1", func(t *testing.T) {
		invalid := &bootstrapv1beta1.TalosConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "invalid", Namespace: metav1.NamespaceDefault},
			Spec: bootstrapv1beta1.TalosConfigSpec{
				GenerateType: "worker",
				Hostname:     bootstrapv1beta1.HostnameSpec{Source: "NotARealSource"},
			},
		}
		require.Error(t, c.Create(ctx, invalid))
	})

	t.Run("the spec stays immutable through v1beta1", func(t *testing.T) {
		config := &bootstrapv1beta1.TalosConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "immutable", Namespace: metav1.NamespaceDefault},
			Spec:       bootstrapv1beta1.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.13"},
		}
		require.NoError(t, c.Create(ctx, config))

		config.Spec.TalosVersion = "v1.14"

		err := c.Update(ctx, config)
		require.ErrorContains(t, err, "TalosConfig.Spec is immutable")
	})

	t.Run("a template's spec stays immutable through v1beta1", func(t *testing.T) {
		template := &bootstrapv1beta1.TalosConfigTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: "immutable", Namespace: metav1.NamespaceDefault},
			Spec: bootstrapv1beta1.TalosConfigTemplateSpec{Template: bootstrapv1beta1.TalosConfigTemplateResource{
				Spec: bootstrapv1beta1.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.13"},
			}},
		}
		require.NoError(t, c.Create(ctx, template))

		template.Spec.Template.Spec.TalosVersion = "v1.14"

		require.Error(t, c.Update(ctx, template))
	})
}
