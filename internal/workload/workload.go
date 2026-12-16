// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

// Package workload opens connections to a workload cluster through its <cluster>-kubeconfig
// secret.
//
// Cluster API offered this as controllers/remote.RESTConfig and NewClusterClient until v1.15
// removed them in favour of its ClusterCache. The callers here talk to a workload cluster
// rarely, for a drain or to keep the join gate in step, and need no cache of it: this is the
// same connection, built on the spot.
package workload

import (
	"context"
	"fmt"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/cluster-api/controllers/remote"
	"sigs.k8s.io/cluster-api/util/kubeconfig"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// sourceName names this provider in the user agent of its workload cluster requests.
	sourceName = "cluster-api-bootstrap-provider-talos"

	// clientTimeout bounds every request made to a workload cluster.
	clientTimeout = 10 * time.Second
)

// RESTConfig returns the configuration to reach the workload cluster with, read from the
// cluster's kubeconfig secret in the management cluster behind c.
func RESTConfig(ctx context.Context, c client.Reader, cluster client.ObjectKey) (*rest.Config, error) {
	data, err := kubeconfig.FromSecret(ctx, c, cluster)
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve kubeconfig secret for Cluster %s: %w", cluster, err)
	}

	cfg, err := clientcmd.RESTConfigFromKubeConfig(data)
	if err != nil {
		return nil, fmt.Errorf("failed to create REST configuration for Cluster %s: %w", cluster, err)
	}

	cfg.UserAgent = remote.DefaultClusterAPIUserAgent(sourceName)
	cfg.Timeout = clientTimeout

	return cfg, nil
}

// NewClient returns a client for the workload cluster that uses the scheme of c.
func NewClient(ctx context.Context, c client.Client, cluster client.ObjectKey) (client.Client, error) {
	cfg, err := RESTConfig(ctx, c, cluster)
	if err != nil {
		return nil, err
	}

	workload, err := client.New(cfg, client.Options{Scheme: c.Scheme()})
	if err != nil {
		return nil, fmt.Errorf("failed to create client for Cluster %s: %w", cluster, err)
	}

	return workload, nil
}
