// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package crdmigration_test

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/controllers/crdmigrator"
	"sigs.k8s.io/cluster-api/util/contract"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/yaml"

	bootstrapv1alpha3 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1alpha3"
	bootstrapv1beta1 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta1"
	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/controllers/crdmigration"
)

const (
	crdDir           = "../../config/crd/bases"
	rolePath         = "../../config/rbac/role.yaml"
	webhookManifests = "../../config/webhook/manifests.yaml"
)

// providerCRDs reads the CRDs generated from the API types.
func providerCRDs(t *testing.T) []*apiextensionsv1.CustomResourceDefinition {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(crdDir, "*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	crds := make([]*apiextensionsv1.CustomResourceDefinition, 0, len(files))

	for _, file := range files {
		data, err := os.ReadFile(file)
		require.NoError(t, err)

		crd := &apiextensionsv1.CustomResourceDefinition{}
		require.NoError(t, yaml.Unmarshal(data, crd))

		crds = append(crds, crd)
	}

	return crds
}

// configByCRDName is Config keyed the way the migrator keys it.
func configByCRDName(t *testing.T) map[string]crdmigrator.ByObjectConfig {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, bootstrapv1beta2.AddToScheme(scheme))

	byName := map[string]crdmigrator.ByObjectConfig{}

	for obj, cfg := range crdmigration.Config() {
		gvk, err := apiutil.GVKForObject(obj, scheme)
		require.NoError(t, err)

		byName[contract.CalculateCRDName(gvk.Group, gvk.Kind)] = cfg
	}

	return byName
}

// hasStatusSubresource reports whether the storage version of crd has a status subresource.
func hasStatusSubresource(crd *apiextensionsv1.CustomResourceDefinition) bool {
	for _, version := range crd.Spec.Versions {
		if version.Storage {
			return version.Subresources != nil && version.Subresources.Status != nil
		}
	}

	return false
}

// A CRD the migrator is not configured for is never migrated.
func TestConfigCoversEveryCRDOfTheProvider(t *testing.T) {
	crds := providerCRDs(t)
	config := configByCRDName(t)

	require.Len(t, config, len(crds), "Config must name exactly the CRDs in %s", crdDir)

	for _, crd := range crds {
		cfg, ok := config[crd.Name]
		require.True(t, ok, "Config has no entry for %s", crd.Name)
		assert.False(t, cfg.UseCache, "%s must be read live: the manager's cache may not hold every object", crd.Name)
		assert.Equal(t, hasStatusSubresource(crd), cfg.UseStatusForStorageVersionMigration,
			"%s must be rewritten through its status subresource exactly when it has one", crd.Name)
	}
}

// The migrator annotates each CRD, sets its stored versions, lists the objects of the CRD and
// patches them, through status where Config says so.
func TestManagerRoleLetsTheMigratorWork(t *testing.T) {
	data, err := os.ReadFile(rolePath)
	require.NoError(t, err)

	role := &rbacv1.ClusterRole{}
	require.NoError(t, yaml.Unmarshal(data, role))

	allows := func(group, resource, verb, name string) bool {
		return slices.ContainsFunc(role.Rules, func(rule rbacv1.PolicyRule) bool {
			return slices.Contains(rule.APIGroups, group) && slices.Contains(rule.Resources, resource) && slices.Contains(rule.Verbs, verb) &&
				(len(rule.ResourceNames) == 0 || slices.Contains(rule.ResourceNames, name))
		})
	}

	for _, verb := range []string{"get", "list", "watch"} {
		assert.True(t, allows(apiextensionsv1.GroupName, "customresourcedefinitions", verb, ""), "%s on CRDs", verb)
	}

	config := configByCRDName(t)

	for _, crd := range providerCRDs(t) {
		assert.True(t, allows(apiextensionsv1.GroupName, "customresourcedefinitions", "patch", crd.Name), "patch on the CRD %s", crd.Name)
		assert.True(t, allows(apiextensionsv1.GroupName, "customresourcedefinitions/status", "patch", crd.Name), "patch on the status of the CRD %s", crd.Name)

		resource := crd.Spec.Names.Plural

		for _, verb := range []string{"get", "list", "patch"} {
			assert.True(t, allows(crd.Spec.Group, resource, verb, ""), "%s on %s", verb, resource)
		}

		if config[crd.Name].UseStatusForStorageVersionMigration {
			assert.True(t, allows(crd.Spec.Group, resource+"/status", "patch", ""), "patch on %s/status", resource)
		}
	}
}

func TestParsePhases(t *testing.T) {
	for name, tc := range map[string]struct {
		value   string
		want    []crdmigrator.Phase
		wantErr bool
	}{
		"nothing is skipped by default": {value: ""},
		"one phase":                     {value: "StorageVersionMigration", want: []crdmigrator.Phase{crdmigrator.StorageVersionMigrationPhase}},
		"both phases, with spaces": {
			value: "StorageVersionMigration, CleanupManagedFields",
			want:  []crdmigrator.Phase{crdmigrator.StorageVersionMigrationPhase, crdmigrator.CleanupManagedFieldsPhase},
		},
		"an unknown phase is refused": {value: "StorageVersionMigration,Everything", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := crdmigration.ParsePhases(tc.value)
			if tc.wantErr {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// setStorageVersion makes version the storage version of crd.
func setStorageVersion(crd *apiextensionsv1.CustomResourceDefinition, version string) {
	for i := range crd.Spec.Versions {
		crd.Spec.Versions[i].Storage = crd.Spec.Versions[i].Name == version
	}
}

// setServed says whether crd serves version.
func setServed(crd *apiextensionsv1.CustomResourceDefinition, version string, served bool) {
	for i := range crd.Spec.Versions {
		if crd.Spec.Versions[i].Name == version {
			crd.Spec.Versions[i].Served = served
		}
	}
}

// managedIn lists the API versions the field managers of obj wrote it in.
func managedIn(obj client.Object) []string {
	var versions []string

	for _, entry := range obj.GetManagedFields() {
		versions = append(versions, entry.APIVersion)
	}

	return versions
}

// TestMigratorRewritesObjectsStoredInAnOldVersion runs the migrator the way an upgrade meets it:
// against an API server that holds objects written while v1beta1 was the storage version and
// v1alpha3 was served, with the provider's conversion and admission webhooks behind the CRDs. The
// migrator reads every stored object in the new storage version and writes it back, so both have
// to let it through: one object that either refuses stops the migration of its whole kind. It also
// takes the field managers that wrote in v1alpha3 off the objects, now that the version is not
// served. It needs envtest's binaries (KUBEBUILDER_ASSETS), and is skipped without them.
func TestMigratorRewritesObjectsStoredInAnOldVersion(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("set KUBEBUILDER_ASSETS to run the CRD migrator against an API server")
	}

	ctx := t.Context()

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	require.NoError(t, bootstrapv1alpha3.AddToScheme(scheme))
	require.NoError(t, bootstrapv1beta1.AddToScheme(scheme))
	require.NoError(t, bootstrapv1beta2.AddToScheme(scheme))

	// The CRDs as the release before had them.
	crds := providerCRDs(t)
	for _, crd := range crds {
		setStorageVersion(crd, "v1beta1")
		setServed(crd, "v1alpha3", true)
	}

	env := &envtest.Environment{
		CRDs: crds,
		// The scheme is how envtest knows which CRDs convert through a webhook.
		CRDInstallOptions:     envtest.CRDInstallOptions{Scheme: scheme},
		WebhookInstallOptions: envtest.WebhookInstallOptions{Paths: []string{webhookManifests}},
	}

	cfg, err := env.Start()
	require.NoError(t, err)

	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Logf("stopping envtest: %v", err)
		}
	})

	webhooks, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:  scheme,
		Metrics: metricsserver.Options{BindAddress: "0"},
		WebhookServer: webhook.NewServer(webhook.Options{
			Host:    env.WebhookInstallOptions.LocalServingHost,
			Port:    env.WebhookInstallOptions.LocalServingPort,
			CertDir: env.WebhookInstallOptions.LocalServingCertDir,
		}),
	})
	require.NoError(t, err)
	require.NoError(t, (&bootstrapv1beta2.TalosConfig{}).SetupWebhookWithManager(webhooks))
	require.NoError(t, (&bootstrapv1beta2.TalosConfigTemplate{}).SetupWebhookWithManager(webhooks))

	go func() {
		if err := webhooks.Start(ctx); err != nil {
			t.Errorf("running the webhooks: %v", err)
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

	// Written while v1beta1 is the storage version, so all of them are in etcd as v1beta1: a config
	// with a status, one that came in as v1alpha3, a template, and a template that validation
	// would refuse today. Templates are not validated when they are created, so such a template
	// can exist in a cluster.
	config := &bootstrapv1beta1.TalosConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "from-v1beta1", Namespace: metav1.NamespaceDefault},
		Spec: bootstrapv1beta1.TalosConfigSpec{
			GenerateType: "worker",
			TalosVersion: "v1.14",
			ImageFactory: &bootstrapv1beta1.ImageFactorySpec{Extensions: []string{"siderolabs/nvme-cli"}},
			RestrictJoin: true,
		},
	}
	require.NoError(t, c.Create(ctx, config))

	config.Status.DataSecretName = "from-v1beta1-bootstrap-data"
	require.NoError(t, c.Status().Update(ctx, config))

	oldest := &bootstrapv1alpha3.TalosConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "from-v1alpha3", Namespace: metav1.NamespaceDefault},
		Spec:       bootstrapv1alpha3.TalosConfigSpec{GenerateType: "controlplane", TalosVersion: "v1.14"},
	}
	require.NoError(t, c.Create(ctx, oldest))
	require.Contains(t, managedIn(oldest), bootstrapv1alpha3.GroupVersion.String(), "the config is meant to be one a client wrote in v1alpha3")

	template := &bootstrapv1beta1.TalosConfigTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "from-v1beta1", Namespace: metav1.NamespaceDefault},
		Spec: bootstrapv1beta1.TalosConfigTemplateSpec{Template: bootstrapv1beta1.TalosConfigTemplateResource{
			Spec: bootstrapv1beta1.TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.14"},
		}},
	}
	require.NoError(t, c.Create(ctx, template))

	refusedToday := &bootstrapv1beta1.TalosConfigTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "refused-today", Namespace: metav1.NamespaceDefault},
		Spec: bootstrapv1beta1.TalosConfigTemplateSpec{Template: bootstrapv1beta1.TalosConfigTemplateResource{
			Spec: bootstrapv1beta1.TalosConfigSpec{
				GenerateType: "worker",
				TalosVersion: "v1.14",
				ImageFactory: &bootstrapv1beta1.ImageFactorySpec{Extensions: []string{"siderolabs/nvme-cli", "siderolabs/nvme-cli"}},
			},
		}},
	}
	require.NoError(t, c.Create(ctx, refusedToday))

	asHub := &bootstrapv1beta2.TalosConfigTemplate{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(refusedToday), asHub))

	_, err = asHub.ValidateCreate(ctx, asHub)
	require.Error(t, err, "the template is meant to be one that validation refuses")

	// What each of them reads as in the new version before anything is migrated.
	configs := &bootstrapv1beta2.TalosConfigList{}
	require.NoError(t, c.List(ctx, configs))
	require.Len(t, configs.Items, 2)

	templates := &bootstrapv1beta2.TalosConfigTemplateList{}
	require.NoError(t, c.List(ctx, templates))
	require.Len(t, templates.Items, 2)

	// What an upgrade of the provider does: v1beta2 becomes the storage version, v1alpha3 is no
	// longer served, and the CRDs record that objects of both versions may be stored.
	crd := &apiextensionsv1.CustomResourceDefinition{}

	for _, generated := range crds {
		require.NoError(t, c.Get(ctx, client.ObjectKey{Name: generated.Name}, crd))
		require.Equal(t, apiextensionsv1.WebhookConverter, crd.Spec.Conversion.Strategy, "the versions are meant to convert through the provider")
		setStorageVersion(crd, "v1beta2")
		setServed(crd, "v1alpha3", false)
		require.NoError(t, c.Update(ctx, crd))
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			require.NoError(collect, c.Get(ctx, client.ObjectKey{Name: generated.Name}, crd))
			assert.ElementsMatch(collect, []string{"v1beta1", "v1beta2"}, crd.Status.StoredVersions)
		}, 30*time.Second, 200*time.Millisecond)
	}

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}})
	require.NoError(t, err)
	require.NoError(t, crdmigration.SetupWithManager(ctx, mgr, nil))

	go func() {
		if err := mgr.Start(ctx); err != nil {
			t.Errorf("running the manager: %v", err)
		}
	}()

	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		list := &apiextensionsv1.CustomResourceDefinitionList{}
		require.NoError(collect, c.List(ctx, list))
		assert.Len(collect, list.Items, len(crds))

		for i := range list.Items {
			assert.Equal(collect, []string{"v1beta2"}, list.Items[i].Status.StoredVersions, list.Items[i].Name)
			assert.Contains(collect, list.Items[i].Annotations, capiv1.CRDMigrationObservedGenerationAnnotation, list.Items[i].Name)
		}
	}, time.Minute, 500*time.Millisecond)

	// Dropping v1beta1 from the stored versions is only true if every object was written again:
	// the API server stores an object anew, in the storage version, when it is. And what was
	// written is what was there.
	for i := range configs.Items {
		before := &configs.Items[i]

		after := &bootstrapv1beta2.TalosConfig{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(before), after))

		assert.NotEqual(t, before.ResourceVersion, after.ResourceVersion, "TalosConfig %s was not written again", before.Name)
		assert.Equal(t, before.Spec, after.Spec, "TalosConfig %s changed when it was written again", before.Name)
		assert.Equal(t, before.Status, after.Status, "TalosConfig %s changed when it was written again", before.Name)
	}

	for i := range templates.Items {
		before := &templates.Items[i]

		after := &bootstrapv1beta2.TalosConfigTemplate{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(before), after))

		assert.NotEqual(t, before.ResourceVersion, after.ResourceVersion, "TalosConfigTemplate %s was not written again", before.Name)
		assert.Equal(t, before.Spec, after.Spec, "TalosConfigTemplate %s changed when it was written again", before.Name)
	}

	migrated := &bootstrapv1beta2.TalosConfig{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(config), migrated))
	assert.Equal(t, "from-v1beta1-bootstrap-data", migrated.Status.DataSecretName)
	assert.True(t, migrated.Spec.RestrictJoin)

	// Nobody is left on the objects who wrote in the version that is not served any more. A
	// server-side apply has to convert an object into the version of each field manager it finds,
	// and one that wrote in v1alpha3 would have every field v1alpha3 lacks put back from the
	// annotation the conversion keeps them in.
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		list := &bootstrapv1beta2.TalosConfigList{}
		require.NoError(collect, c.List(ctx, list))

		for i := range list.Items {
			assert.NotContains(collect, managedIn(&list.Items[i]), bootstrapv1alpha3.GroupVersion.String(), list.Items[i].Name)
			assert.NotEmpty(collect, list.Items[i].ManagedFields, list.Items[i].Name)
		}
	}, time.Minute, 500*time.Millisecond)

	fromOldest := &bootstrapv1beta2.TalosConfig{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(oldest), fromOldest))
	assert.Equal(t, "controlplane", fromOldest.Spec.GenerateType)
	assert.Equal(t, "v1.14", fromOldest.Spec.TalosVersion)
}
