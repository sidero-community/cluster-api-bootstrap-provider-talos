// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package inplace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	kubedrain "k8s.io/kubectl/pkg/drain"
	"sigs.k8s.io/cluster-api/controllers/remote"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// cordonedAnnotation marks a Node that the in-place upgrade cordoned, so that only that cordon
// is lifted again. Talos' own talos.dev/cordoned cannot be used: the node's Talos lifts every
// cordon carrying it while the node runs.
const cordonedAnnotation = "bootstrap.cluster.x-k8s.io/in-place-cordoned"

const (
	// drainTimeout bounds the eviction of a node's pods before an upgrade reboots it. It matches
	// the default of talosctl upgrade --drain. Pods are evicted in parallel, so it bounds the
	// slowest pod rather than the sum. A drain that runs out fails the upgrade instead of
	// rebooting the node with pods still on it.
	drainTimeout = 5 * time.Minute

	// evictRetryDelay is the pause before retrying an eviction that a PodDisruptionBudget refused,
	// as in kubectl drain.
	evictRetryDelay = 5 * time.Second

	// uncordonTimeout bounds lifting the cordon. It runs within a hook call, which Cluster API
	// gives 10 seconds by default.
	uncordonTimeout = 5 * time.Second
)

// NodeDrainer cordons and drains a workload cluster Node before an upgrade reboots it, and
// uncordons it once the node runs the new version.
//
// Talos 1.13+ is upgraded through the lifecycle service and then rebooted, and Talos' reboot
// sequence does not drain: only its legacy upgrade sequence did. talosctl upgrade drains from
// the client for the same reason.
type NodeDrainer interface {
	// Drain cordons the node and evicts its pods, honoring PodDisruptionBudgets and each pod's
	// grace period; DaemonSet and mirror pods stay.
	Drain(ctx context.Context, cluster types.NamespacedName, node string) error

	// Uncordon lifts a cordon that Drain set. Any other cordon, and a missing node, are left
	// alone.
	Uncordon(ctx context.Context, cluster types.NamespacedName, node string) error
}

// workloadDrainer is the NodeDrainer that reaches the workload cluster through its
// <cluster>-kubeconfig secret.
type workloadDrainer struct {
	client client.Client
}

// NewNodeDrainer builds a NodeDrainer backed by the management cluster client c.
func NewNodeDrainer(c client.Client) NodeDrainer {
	return &workloadDrainer{client: c}
}

func (d *workloadDrainer) clientset(ctx context.Context, cluster types.NamespacedName) (kubernetes.Interface, error) {
	cfg, err := remote.RESTConfig(ctx, "cluster-api-bootstrap-provider-talos", d.client, cluster)
	if err != nil {
		return nil, fmt.Errorf("failed to read the workload cluster kubeconfig: %w", err)
	}

	return kubernetes.NewForConfig(cfg)
}

func (d *workloadDrainer) Drain(ctx context.Context, cluster types.NamespacedName, node string) error {
	clientset, err := d.clientset(ctx, cluster)
	if err != nil {
		return err
	}

	if err := setCordon(ctx, clientset, node, true); err != nil {
		return err
	}

	drainCtx, cancel := context.WithTimeout(ctx, drainTimeout)
	defer cancel()

	helper := &kubedrain.Helper{
		Ctx:                  drainCtx,
		Client:               clientset,
		Force:                true,
		GracePeriodSeconds:   -1,
		IgnoreAllDaemonSets:  true,
		DeleteEmptyDirData:   true,
		Timeout:              drainTimeout,
		EvictErrorRetryDelay: evictRetryDelay,
		Out:                  io.Discard,
		ErrOut:               io.Discard,
	}

	if err := kubedrain.RunNodeDrain(helper, node); err != nil {
		return fmt.Errorf("failed to drain node %q: %w", node, err)
	}

	return nil
}

func (d *workloadDrainer) Uncordon(ctx context.Context, cluster types.NamespacedName, node string) error {
	clientset, err := d.clientset(ctx, cluster)
	if err != nil {
		return err
	}

	return setCordon(ctx, clientset, node, false)
}

// setCordon cordons a schedulable node and marks it with cordonedAnnotation, or uncordons a node
// carrying the annotation. A node cordoned by someone else, or missing, is left alone.
func setCordon(ctx context.Context, clientset kubernetes.Interface, name string, cordon bool) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		node, err := clientset.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("failed to read node %q: %w", name, err)
		}

		_, ours := node.Annotations[cordonedAnnotation]

		if (cordon && node.Spec.Unschedulable) || (!cordon && !ours) {
			return nil
		}

		if _, err := clientset.CoreV1().Nodes().Patch(ctx, name, types.MergePatchType, cordonPatch(node, cordon), metav1.PatchOptions{}); err != nil {
			return fmt.Errorf("failed to update node %q: %w", name, err)
		}

		return nil
	})
}

// cordonPatch sets the unschedulable flag and cordonedAnnotation together. The resourceVersion
// makes the patch fail with a conflict if the node changed after it was read.
func cordonPatch(node *corev1.Node, cordon bool) []byte {
	var annotation any // nil removes it

	if cordon {
		annotation = "true"
	}

	patch, _ := json.Marshal(map[string]any{ //nolint:errchkjson // plain maps always marshal
		"metadata": map[string]any{
			"resourceVersion": node.ResourceVersion,
			"annotations":     map[string]any{cordonedAnnotation: annotation},
		},
		"spec": map[string]any{"unschedulable": cordon},
	})

	return patch
}
