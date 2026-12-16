// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package workload_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/siderolabs/cluster-api-bootstrap-provider-talos/internal/workload"
)

const kubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: workload
  cluster:
    server: https://10.0.0.10:6443
contexts:
- name: workload
  context:
    cluster: workload
    user: admin
current-context: workload
users:
- name: admin
  user:
    token: not-a-real-token
`

var cluster = types.NamespacedName{Namespace: "default", Name: "workload"}

func management(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, capiv1.AddToScheme(scheme))

	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func kubeconfigSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: cluster.Name + "-kubeconfig"},
		Data:       map[string][]byte{"value": []byte(kubeconfig)},
	}
}

// The connection is what Cluster API's own helper built before v1.15 removed it: the cluster's
// kubeconfig secret, a bounded timeout, and a user agent that names this provider.
func TestRESTConfig(t *testing.T) {
	cfg, err := workload.RESTConfig(context.Background(), management(t, kubeconfigSecret()), cluster)
	require.NoError(t, err)

	assert.Equal(t, "https://10.0.0.10:6443", cfg.Host)
	assert.Equal(t, "not-a-real-token", cfg.BearerToken)
	assert.Equal(t, 10*time.Second, cfg.Timeout)
	assert.Contains(t, cfg.UserAgent, "cluster-api-bootstrap-provider-talos")
}

func TestRESTConfigWithoutAKubeconfig(t *testing.T) {
	_, err := workload.RESTConfig(context.Background(), management(t), cluster)

	assert.ErrorContains(t, err, "default/workload")
}

func TestRESTConfigWithAnUnreadableKubeconfig(t *testing.T) {
	secret := kubeconfigSecret()
	secret.Data["value"] = []byte("{not a kubeconfig")

	_, err := workload.RESTConfig(context.Background(), management(t, secret), cluster)

	assert.ErrorContains(t, err, "default/workload")
}

// The client speaks the management client's scheme, so the types the caller already works
// with are the ones it can read from the workload cluster.
func TestNewClient(t *testing.T) {
	mgmt := management(t, kubeconfigSecret())

	c, err := workload.NewClient(context.Background(), mgmt, cluster)
	require.NoError(t, err)

	assert.Same(t, mgmt.Scheme(), c.Scheme())
}
