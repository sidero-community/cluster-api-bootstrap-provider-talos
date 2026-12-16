// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

// Package crdmigration runs Cluster API's CRD migrator for the provider's own CRDs.
//
// When a CRD changes its storage version, the objects already in etcd stay in the old version
// until something rewrites them, and that version cannot be removed from the CRD while
// status.storedVersions still lists it. clusterctl used to do the rewrite during an upgrade; since
// Cluster API v1.13 it no longer does, and each provider migrates its own CRDs. The migrator also
// removes managed fields entries of versions that are no longer served, which would otherwise make
// server-side apply fail.
package crdmigration

import (
	"context"
	"fmt"
	"strings"

	"sigs.k8s.io/cluster-api/controllers/crdmigrator"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
)

// The resourceNames below and Config have to name the same CRDs.

// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,verbs=get;list;watch
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions;customresourcedefinitions/status,verbs=update;patch,resourceNames=talosconfigs.bootstrap.cluster.x-k8s.io;talosconfigtemplates.bootstrap.cluster.x-k8s.io
// +kubebuilder:rbac:groups=bootstrap.cluster.x-k8s.io,resources=talosconfigs;talosconfigtemplates,verbs=get;list;patch
// +kubebuilder:rbac:groups=bootstrap.cluster.x-k8s.io,resources=talosconfigs/status,verbs=patch

// Config names every kind the provider has a CRD for, so a kind that gains a version later is
// migrated without anyone having to remember it.
//
// None of them is read through the cache: the manager's cache is the reconcilers', and a migration
// that rewrote only what it holds would still mark the whole CRD as migrated. The kind with a
// status subresource is rewritten through it, which keeps its validating webhook from rejecting an
// object that was valid when it was written.
func Config() map[client.Object]crdmigrator.ByObjectConfig {
	return map[client.Object]crdmigrator.ByObjectConfig{
		&bootstrapv1beta2.TalosConfig{}:         {UseStatusForStorageVersionMigration: true},
		&bootstrapv1beta2.TalosConfigTemplate{}: {},
	}
}

// ParsePhases reads the value of --skip-crd-migration-phases: a comma-separated list of the phases
// not to run.
func ParsePhases(value string) ([]crdmigrator.Phase, error) {
	var phases []crdmigrator.Phase

	for name := range strings.SplitSeq(value, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}

		switch phase := crdmigrator.Phase(name); phase {
		case crdmigrator.StorageVersionMigrationPhase, crdmigrator.CleanupManagedFieldsPhase:
			phases = append(phases, phase)
		default:
			return nil, fmt.Errorf("unknown CRD migration phase %q: valid phases are %s and %s",
				name, crdmigrator.StorageVersionMigrationPhase, crdmigrator.CleanupManagedFieldsPhase)
		}
	}

	return phases, nil
}

// SetupWithManager adds the CRD migrator to mgr. The scheme of mgr has to know
// apiextensions.k8s.io/v1.
func SetupWithManager(ctx context.Context, mgr ctrl.Manager, skip []crdmigrator.Phase) error {
	migrator := &crdmigrator.CRDMigrator{
		Client:                 mgr.GetClient(),
		APIReader:              mgr.GetAPIReader(),
		SkipCRDMigrationPhases: skip,
		Config:                 Config(),
	}

	// One CRD at a time: a migration patches every object of the CRD, and several at once could
	// overwhelm the API server.
	if err := migrator.SetupWithManager(ctx, mgr, controller.Options{MaxConcurrentReconciles: 1}); err != nil {
		return fmt.Errorf("setting up the CRD migrator: %w", err)
	}

	return nil
}
