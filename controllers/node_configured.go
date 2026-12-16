// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package controllers

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/conditions"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/internal/inplace"
	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/internal/maintenance"
)

const (
	// nodeConfiguredRecheck is how often a Machine without a Ready Node is asked about again.
	// Nothing tells the reconciler when a node loses its configuration, or gets it back by hand.
	nodeConfiguredRecheck = time.Minute

	// nodeUnreachableRecheck is how often that is while the node cannot be reached at all.
	// Finding that out is what costs: a connection attempt to an address that answers nothing
	// holds a reconcile worker until its deadline. Machines that are powered off are asked
	// about less often, so that many of them do not keep the workers from everything else.
	nodeUnreachableRecheck = 5 * time.Minute
)

// NodeCheckFunc observes the node behind addresses, in the cluster named by clusterKey, and
// returns its state and the address it was observed at.
type NodeCheckFunc func(ctx context.Context, clusterKey types.NamespacedName, addresses []string) (maintenance.State, string)

// nodeChecker returns the check the reconciler runs against a node of the cluster: reach it,
// ask it with the cluster's talosconfig, and only when that does not work ask it without
// credentials whether it is in maintenance mode.
func (r *TalosConfigReconciler) nodeChecker(clusterKey types.NamespacedName) maintenance.Checker {
	return maintenance.Checker{
		Reach: maintenance.Reach,
		Authenticated: func(ctx context.Context, address string) error {
			node, err := r.nodeClientFactory()(ctx, clusterKey, []string{address})
			if err != nil {
				return err
			}

			defer node.Close() //nolint:errcheck

			_, err = node.Version(ctx)

			return err
		},
		Maintenance: maintenance.Probe,
	}
}

// reconcileNodeConfigured reports a Machine's node that sits in Talos maintenance mode as
// NodeConfigured=False on the config, which Cluster API carries to the Machine through the
// config's Ready condition. It reports and nothing more: the node is not written to.
//
// Only a Machine that has an address and no Ready Node is asked, and it is asked again every
// nodeConfiguredRecheck for as long as that holds, or every nodeUnreachableRecheck while it
// cannot be reached. A Machine whose Node is Ready, one that is being deleted, and any Machine
// at all when detection is off, are not asked and carry no condition. Neither does a node that
// is not found in maintenance mode, whatever else is the matter with it: the condition says
// one thing only.
func (r *TalosConfigReconciler) reconcileNodeConfigured(ctx context.Context, log logr.Logger, scope *TalosConfigScope, machine *capiv1.Machine) ctrl.Result {
	config := scope.Config
	addresses := inplace.MachineAddresses(machine)

	if !r.MaintenanceModeDetection || !machine.DeletionTimestamp.IsZero() || len(addresses) == 0 ||
		conditions.IsTrue(machine, capiv1.MachineNodeReadyCondition) {
		conditions.Delete(config, bootstrapv1beta2.NodeConfiguredCondition)

		return ctrl.Result{}
	}

	clusterKey := client.ObjectKeyFromObject(scope.Cluster)

	check := r.NodeCheck
	if check == nil {
		check = func(ctx context.Context, clusterKey types.NamespacedName, addresses []string) (maintenance.State, string) {
			return r.nodeChecker(clusterKey).Check(ctx, addresses)
		}
	}

	state, address := check(ctx, clusterKey, addresses)
	reported := conditions.Has(config, bootstrapv1beta2.NodeConfiguredCondition)

	if state != maintenance.Maintenance {
		if reported {
			log.Info("the node is no longer found in maintenance mode")
		}

		conditions.Delete(config, bootstrapv1beta2.NodeConfiguredCondition)

		if state == maintenance.Unreachable {
			return ctrl.Result{RequeueAfter: nodeUnreachableRecheck}
		}

		return ctrl.Result{RequeueAfter: nodeConfiguredRecheck}
	}

	if !reported {
		log.Info("the node is in maintenance mode: it has no machine configuration", "address", address)
	}

	conditions.Set(config, metav1.Condition{
		Type:   bootstrapv1beta2.NodeConfiguredCondition,
		Status: metav1.ConditionFalse,
		Reason: bootstrapv1beta2.NodeConfiguredMaintenanceModeReason,
		Message: fmt.Sprintf("Talos at %s is in maintenance mode: it has no machine configuration. "+
			"Apply Secret %s (key \"value\") with talosctl apply-config --insecure, "+
			"or delete the Machine to re-provision it.", address, config.Status.DataSecretName),
	})

	return ctrl.Result{RequeueAfter: nodeConfiguredRecheck}
}

// nameMaintenanceModeInReady gives the config's Ready condition the reason of NodeConfigured
// when a node in maintenance mode is all that keeps the config from being ready.
//
// The summary Cluster API computes carries the message of NodeConfigured but a generic reason,
// and Ready is what the Machine's BootstrapConfigReady condition is a copy of: this is where
// the state gets its name on the Machine. Every other Ready keeps the reason it was given.
func nameMaintenanceModeInReady(config *bootstrapv1beta2.TalosConfig) {
	ready := conditions.Get(config, bootstrapv1beta2.TalosConfigReadyCondition)
	if ready == nil || ready.Status != metav1.ConditionFalse {
		return
	}

	if !conditions.IsFalse(config, bootstrapv1beta2.NodeConfiguredCondition) ||
		!conditions.IsTrue(config, bootstrapv1beta2.DataSecretAvailableCondition) {
		return
	}

	ready.Reason = bootstrapv1beta2.NodeConfiguredMaintenanceModeReason

	conditions.Set(config, *ready)
}
