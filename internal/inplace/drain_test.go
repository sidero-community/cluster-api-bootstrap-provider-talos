// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package inplace

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func readNode(t *testing.T, clientset *fake.Clientset, name string) *corev1.Node {
	t.Helper()

	node, err := clientset.CoreV1().Nodes().Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(t, err)

	return node
}

func TestSetCordonCordonsAndUncordonsItsOwnCordon(t *testing.T) {
	t.Parallel()

	clientset := fake.NewClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}})

	require.NoError(t, setCordon(context.Background(), clientset, "node-1", true))

	node := readNode(t, clientset, "node-1")
	assert.True(t, node.Spec.Unschedulable)
	assert.Contains(t, node.Annotations, cordonedAnnotation)

	require.NoError(t, setCordon(context.Background(), clientset, "node-1", false))

	node = readNode(t, clientset, "node-1")
	assert.False(t, node.Spec.Unschedulable)
	assert.NotContains(t, node.Annotations, cordonedAnnotation)
}

func TestSetCordonLeavesSomeoneElsesCordonAlone(t *testing.T) {
	t.Parallel()

	clientset := fake.NewClientset(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node-1"},
		Spec:       corev1.NodeSpec{Unschedulable: true},
	})

	require.NoError(t, setCordon(context.Background(), clientset, "node-1", true))
	assert.NotContains(t, readNode(t, clientset, "node-1").Annotations, cordonedAnnotation, "an existing cordon is not taken over")

	require.NoError(t, setCordon(context.Background(), clientset, "node-1", false))
	assert.True(t, readNode(t, clientset, "node-1").Spec.Unschedulable, "and not lifted")
}

func TestSetCordonIgnoresAMissingNode(t *testing.T) {
	t.Parallel()

	clientset := fake.NewClientset()

	require.NoError(t, setCordon(context.Background(), clientset, "gone", true))
	require.NoError(t, setCordon(context.Background(), clientset, "gone", false))
}
