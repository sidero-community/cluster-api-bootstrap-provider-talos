// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package crdmigration_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
	"sigs.k8s.io/yaml"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/controllers/crdmigration"
)

const (
	crdDir   = "../../config/crd/bases"
	rolePath = "../../config/rbac/role.yaml"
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

// The kinds the envtest below migrates: one that is rewritten through its status subresource,
// and one that has none and is rewritten as a whole.
var migratedKinds = map[string]string{
	"TalosConfig":         "talosconfigs.bootstrap.cluster.x-k8s.io",
	"TalosConfigTemplate": "talosconfigtemplates.bootstrap.cluster.x-k8s.io",
}

// setStorageVersion makes version the storage version of crd.
func setStorageVersion(crd *apiextensionsv1.CustomResourceDefinition, version string) {
	for i := range crd.Spec.Versions {
		crd.Spec.Versions[i].Storage = crd.Spec.Versions[i].Name == version
	}
}

// storedAsV1beta1 is an object of kind the way a client of the old version writes it.
func storedAsV1beta1(t *testing.T, kind string) *unstructured.Unstructured {
	t.Helper()

	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(bootstrapv1beta2.GroupVersion.Group + "/v1beta1")
	obj.SetKind(kind)
	obj.SetNamespace(metav1.NamespaceDefault)
	obj.SetName("workers")

	path := []string{"spec", "generateType"}
	if kind == "TalosConfigTemplate" {
		path = []string{"spec", "template", "spec", "generateType"}
	}

	require.NoError(t, unstructured.SetNestedField(obj.Object, "worker", path...))

	return obj
}

// TestMigratorRewritesObjectsStoredInAnOldVersion runs the migrator against a real API server
// that holds a TalosConfig and a TalosConfigTemplate written while v1beta1 was the storage
// version. It needs envtest's binaries (KUBEBUILDER_ASSETS), and is skipped without them.
func TestMigratorRewritesObjectsStoredInAnOldVersion(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("set KUBEBUILDER_ASSETS to run the CRD migrator against an API server")
	}

	ctx := t.Context()

	crds := providerCRDs(t)
	require.Len(t, crds, len(migratedKinds), "the test migrates every CRD of the provider")

	for _, crd := range crds {
		setStorageVersion(crd, "v1beta1")
	}

	env := &envtest.Environment{CRDs: crds}

	cfg, err := env.Start()
	require.NoError(t, err)

	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Logf("stopping envtest: %v", err)
		}
	})

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	require.NoError(t, bootstrapv1beta2.AddToScheme(scheme))

	c, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	// Written while v1beta1 is the storage version, so they are in etcd as v1beta1.
	stored := map[string]*unstructured.Unstructured{}

	for kind := range migratedKinds {
		obj := storedAsV1beta1(t, kind)
		require.NoError(t, c.Create(ctx, obj))

		stored[kind] = obj
	}

	// What an upgrade of the provider does: v1beta2 becomes the storage version, and the CRDs
	// record that objects of both versions may be stored.
	for _, name := range migratedKinds {
		crd := &apiextensionsv1.CustomResourceDefinition{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Name: name}, crd))
		setStorageVersion(crd, "v1beta2")
		require.NoError(t, c.Update(ctx, crd))
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			require.NoError(collect, c.Get(ctx, client.ObjectKey{Name: name}, crd))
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
		for kind, name := range migratedKinds {
			crd := &apiextensionsv1.CustomResourceDefinition{}
			require.NoError(collect, c.Get(ctx, client.ObjectKey{Name: name}, crd))
			assert.Equal(collect, []string{"v1beta2"}, crd.Status.StoredVersions, kind)
			assert.Contains(collect, crd.Annotations, capiv1.CRDMigrationObservedGenerationAnnotation, kind)
		}
	}, time.Minute, 500*time.Millisecond)

	// Dropping v1beta1 from the stored versions is only true if every object was written again:
	// the API server stores an object anew, in the storage version, when it is.
	for kind, before := range stored {
		after := &unstructured.Unstructured{}
		after.SetGroupVersionKind(bootstrapv1beta2.GroupVersion.WithKind(kind))
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(before), after))

		assert.NotEqual(t, before.GetResourceVersion(), after.GetResourceVersion(), "%s was not written again", kind)
		assert.Equal(t, before.Object["spec"], after.Object["spec"], "%s changed when it was written again", kind)
	}
}
