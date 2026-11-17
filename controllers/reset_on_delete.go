// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package controllers

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/types"
	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/conditions"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/internal/inplace"
)

const (
	// ResetHookAnnotation is the Cluster API pre-terminate hook CABPT puts on a worker
	// Machine whose TalosConfig sets spec.resetOnDelete. While it is present the Machine
	// controller holds the Machine after drain and before the infrastructure is deleted,
	// the one point where the node is empty and can still be reached.
	ResetHookAnnotation = capiv1.PreTerminateDeleteHookAnnotationPrefix + "/talos-reset"

	// InstalledImageAnnotation names, on a Machine, the operating system image its
	// provisioning installs. It is a contract with infrastructure providers that can reuse
	// an installed disk (Cluster API Provider Tinkerbell): they compare it with what the
	// previous machine left on the hardware.
	InstalledImageAnnotation = "infrastructure.cluster.x-k8s.io/installed-image"

	// ReusableImageAnnotation is set on a deleting Machine once its node was reset and went
	// away: the named image is still installed, with no configuration or data left, so the
	// hardware can be powered on for a later Machine that installs the same image.
	ReusableImageAnnotation = "infrastructure.cluster.x-k8s.io/reusable-image"

	// resetObservedAtAnnotation and resetRequestedAtAnnotation keep, in RFC3339, when the
	// Machine was first seen waiting for the hook and when its node accepted the reset. They
	// live on the Machine so that a controller restart neither resets the node twice nor
	// restarts the clock.
	resetObservedAtAnnotation  = "bootstrap.cluster.x-k8s.io/talos-reset-observed-at"
	resetRequestedAtAnnotation = "bootstrap.cluster.x-k8s.io/talos-reset-requested-at"

	// defaultResetTimeout bounds the whole hook. A node that cannot be reset in that time is
	// usually the reason the Machine is being deleted.
	defaultResetTimeout = 5 * time.Minute

	// defaultResetSettle is how long the node gets, after accepting the reset, to wipe and
	// shut down. Its API stops answering before the wipe starts, so unreachability alone does
	// not mean the disk is clean, and the infrastructure provider may cut the power as soon
	// as the hook is released.
	defaultResetSettle = time.Minute

	resetRequeueAfter = 15 * time.Second
	resetCallTimeout  = 10 * time.Second
)

func (r *TalosConfigReconciler) clock() time.Time {
	if r.now != nil {
		return r.now()
	}

	return time.Now()
}

func (r *TalosConfigReconciler) resetTimeout() time.Duration {
	if r.ResetTimeout > 0 {
		return r.ResetTimeout
	}

	return defaultResetTimeout
}

func (r *TalosConfigReconciler) resetSettle() time.Duration {
	if r.ResetSettle > 0 {
		return r.ResetSettle
	}

	return defaultResetSettle
}

// reconcileResetOnDelete implements spec.resetOnDelete for a Machine-owned worker config.
//
// A living Machine carries the pre-terminate hook and the image it installs. A deleting one
// is reset when Cluster API waits for the hook, and released once its node is gone, with the
// image left on the disk named on it, or without when the reset could not be done in time.
// done reports that the Machine is being deleted with a reset asked for, and nothing else is
// to be reconciled.
func (r *TalosConfigReconciler) reconcileResetOnDelete(ctx context.Context, log logr.Logger, scope *TalosConfigScope) (_ ctrl.Result, done bool, _ error) {
	owner := scope.ConfigOwner
	if owner.IsMachinePool() || owner.GetKind() != "Machine" {
		return ctrl.Result{}, false, nil
	}

	machine := &capiv1.Machine{}
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: owner.GetNamespace(), Name: owner.GetName()}, machine); err != nil {
		return ctrl.Result{}, false, fmt.Errorf("failed to get the owning Machine: %w", err)
	}

	image := ""
	if scope.Config.Spec.ResetOnDelete && !owner.IsControlPlaneMachine() && scope.Config.Status.ImageFactory != nil {
		image = scope.Config.Status.ImageFactory.InstallerImage
	}

	deleting := !machine.DeletionTimestamp.IsZero()

	if image == "" || !deleting {
		return ctrl.Result{}, false, r.stampResetAnnotations(ctx, machine, image)
	}

	if _, held := machine.Annotations[ResetHookAnnotation]; !held {
		return ctrl.Result{}, true, nil
	}

	result, err := r.serviceResetHook(ctx, log, scope, machine, image)

	return result, true, err
}

// stampResetAnnotations makes the Machine carry the hook and the installed image when image
// is set, and neither when it is not, so that turning the option off releases the Machine.
func (r *TalosConfigReconciler) stampResetAnnotations(ctx context.Context, machine *capiv1.Machine, image string) error {
	_, held := machine.Annotations[ResetHookAnnotation]
	current, stamped := machine.Annotations[InstalledImageAnnotation]

	if image == "" && !held && !stamped {
		return nil
	}

	if image != "" && held && current == image {
		return nil
	}

	base := machine.DeepCopy()

	if image == "" {
		delete(machine.Annotations, ResetHookAnnotation)
		delete(machine.Annotations, InstalledImageAnnotation)
	} else {
		if machine.Annotations == nil {
			machine.Annotations = map[string]string{}
		}

		machine.Annotations[ResetHookAnnotation] = ""
		machine.Annotations[InstalledImageAnnotation] = image
	}

	if err := r.Client.Patch(ctx, machine, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("failed to patch the Machine's reset annotations: %w", err)
	}

	return nil
}

// serviceResetHook advances the reset of a deleting Machine by one step.
func (r *TalosConfigReconciler) serviceResetHook(ctx context.Context, log logr.Logger, scope *TalosConfigScope, machine *capiv1.Machine, image string) (ctrl.Result, error) {
	deletingCondition := conditions.Get(machine, capiv1.MachineDeletingCondition)
	if deletingCondition == nil || deletingCondition.Reason != capiv1.MachineDeletingWaitingForPreTerminateHookReason {
		return ctrl.Result{RequeueAfter: resetRequeueAfter}, nil
	}

	now := r.clock()

	observedAt, observed := annotationTime(machine, resetObservedAtAnnotation)
	if !observed {
		observedAt = now

		if err := r.annotateMachine(ctx, machine, resetObservedAtAnnotation, now.UTC().Format(time.RFC3339)); err != nil {
			return ctrl.Result{}, err
		}
	}

	if now.Sub(observedAt) > r.resetTimeout() {
		log.Info("the node was not reset in time, releasing the Machine; its disk is not marked reusable")

		return ctrl.Result{}, r.releaseResetHook(ctx, machine, "")
	}

	callCtx, cancel := context.WithTimeout(ctx, resetCallTimeout)
	defer cancel()

	version, versionErr := r.nodeVersion(callCtx, scope, machine)

	requestedAt, requested := annotationTime(machine, resetRequestedAtAnnotation)
	if requested {
		settled := requestedAt.Add(r.resetSettle())

		switch {
		case now.Before(settled):
			return ctrl.Result{RequeueAfter: settled.Sub(now)}, nil
		case versionErr == nil:
			// Still answering: the node has not shut down.
			return ctrl.Result{RequeueAfter: resetRequeueAfter}, nil
		}

		log.Info("the node was reset and is gone, releasing the Machine", "image", image)

		return ctrl.Result{}, r.releaseResetHook(ctx, machine, image)
	}

	if versionErr != nil {
		log.Info("waiting for the node to reset it", "error", versionErr.Error())

		return ctrl.Result{RequeueAfter: resetRequeueAfter}, nil
	}

	// The image named on the Machine is what CABPT asked for, not what it observed. A node
	// on another version, mid-upgrade for one, is not vouched for.
	if want := scope.Config.Status.ImageFactory.TalosVersion; version != want {
		log.Info("the node does not run the expected Talos version, releasing the Machine without a reset",
			"running", version, "expected", want)

		return ctrl.Result{}, r.releaseResetHook(ctx, machine, "")
	}

	if err := r.resetNode(callCtx, scope, machine); err != nil {
		log.Info("failed to reset the node, retrying", "error", err.Error())

		return ctrl.Result{RequeueAfter: resetRequeueAfter}, nil
	}

	if err := r.annotateMachine(ctx, machine, resetRequestedAtAnnotation, now.UTC().Format(time.RFC3339)); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: r.resetSettle()}, nil
}

func (r *TalosConfigReconciler) nodeClient(ctx context.Context, scope *TalosConfigScope, machine *capiv1.Machine) (inplace.NodeClient, error) {
	return r.nodeClientFactory()(ctx, client.ObjectKeyFromObject(scope.Cluster), inplace.MachineAddresses(machine))
}

func (r *TalosConfigReconciler) nodeVersion(ctx context.Context, scope *TalosConfigScope, machine *capiv1.Machine) (string, error) {
	node, err := r.nodeClient(ctx, scope, machine)
	if err != nil {
		return "", err
	}

	defer node.Close() //nolint:errcheck

	return node.Version(ctx)
}

func (r *TalosConfigReconciler) resetNode(ctx context.Context, scope *TalosConfigScope, machine *capiv1.Machine) error {
	node, err := r.nodeClient(ctx, scope, machine)
	if err != nil {
		return err
	}

	defer node.Close() //nolint:errcheck

	return node.Reset(ctx)
}

func (r *TalosConfigReconciler) annotateMachine(ctx context.Context, machine *capiv1.Machine, key, value string) error {
	base := machine.DeepCopy()

	if machine.Annotations == nil {
		machine.Annotations = map[string]string{}
	}

	machine.Annotations[key] = value

	if err := r.Client.Patch(ctx, machine, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("failed to annotate the Machine: %w", err)
	}

	return nil
}

// releaseResetHook lets the Machine's deletion continue. reusable names the image left on a
// disk that was wiped, and is empty when nothing can be said about the disk.
func (r *TalosConfigReconciler) releaseResetHook(ctx context.Context, machine *capiv1.Machine, reusable string) error {
	base := machine.DeepCopy()

	delete(machine.Annotations, ResetHookAnnotation)
	delete(machine.Annotations, ReusableImageAnnotation)

	if reusable != "" {
		machine.Annotations[ReusableImageAnnotation] = reusable
	}

	if err := r.Client.Patch(ctx, machine, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("failed to release the Machine's reset hook: %w", err)
	}

	return nil
}

func annotationTime(machine *capiv1.Machine, key string) (time.Time, bool) {
	at, err := time.Parse(time.RFC3339, machine.Annotations[key])

	return at, err == nil
}
