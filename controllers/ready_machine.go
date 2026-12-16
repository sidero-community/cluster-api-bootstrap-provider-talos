// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package controllers

import (
	"bytes"
	"context"
	"fmt"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/internal/inplace"
)

// reconcileReadyMachine is what a ready config owned by a Machine is reconciled for: its
// rendered configuration is frozen, but the secret holding it still has to be made right once
// the Machine's provider ID is known, and the node it was rendered for may have lost it.
//
// A MachinePool's config is not handled here: its one secret serves members that each have a
// provider ID of their own, and it stands for many nodes.
func (r *TalosConfigReconciler) reconcileReadyMachine(ctx context.Context, log logr.Logger, scope *TalosConfigScope) (ctrl.Result, error) {
	owner := scope.ConfigOwner
	if owner.IsMachinePool() || owner.GetKind() != "Machine" {
		return ctrl.Result{}, nil
	}

	machine := &capiv1.Machine{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(owner.Object, machine); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to read the owning Machine: %w", err)
	}

	if err := r.correctBootstrapDataProviderID(ctx, scope, machine); err != nil {
		return ctrl.Result{}, err
	}

	return r.reconcileNodeConfigured(ctx, log, scope, machine), nil
}

// correctBootstrapDataProviderID replaces the provider ID placeholder in the Machine's
// bootstrap data secret once the Machine has a provider ID.
//
// The secret is rendered before the infrastructure exists, so it carries the placeholder, and
// the infrastructure provider replaces it in the copy it hands the machine. The secret itself
// stayed as it was, which is wrong for anyone who reads it later: an operator applying it to
// a node that lost its configuration would give the kubelet the literal as its provider ID.
// The substitution is the infrastructure provider's, so its copy does not change.
//
// Whether the secret matches the desired spec is told by its hash annotation, which this does
// not touch. A secret that is missing or holds no placeholder is left alone.
func (r *TalosConfigReconciler) correctBootstrapDataProviderID(ctx context.Context, scope *TalosConfigScope, machine *capiv1.Machine) error {
	if machine.Spec.ProviderID == "" || scope.Config.Status.DataSecretName == "" {
		return nil
	}

	secret := &corev1.Secret{}
	key := types.NamespacedName{Namespace: scope.Config.Namespace, Name: scope.Config.Status.DataSecretName}

	if err := r.Client.Get(ctx, key, secret); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("failed to read bootstrap data secret %s: %w", key, err)
	}

	corrected := inplace.ReplaceProviderID(secret.Data["value"], machine.Spec.ProviderID)
	if bytes.Equal(corrected, secret.Data["value"]) {
		return nil
	}

	base := secret.DeepCopy()
	secret.Data["value"] = corrected

	// The optimistic lock keeps a secret that was rewritten in between from being overwritten
	// with the configuration this read.
	if err := r.Client.Patch(ctx, secret, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("failed to set the provider ID in bootstrap data secret %s: %w", key, err)
	}

	return nil
}
