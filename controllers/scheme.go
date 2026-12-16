// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package controllers

import (
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	capiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	runtimev1 "sigs.k8s.io/cluster-api/api/runtime/v1beta2"

	bootstrapv1alpha3 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1alpha3"
	bootstrapv1beta1 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta1"
	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
	// +kubebuilder:scaffold:imports
)

// Use shared scheme for all calls.
func init() {
	utilruntime.Must(capiv1.AddToScheme(scheme.Scheme))
	// Every served version has to be known here: the conversion webhook turns the two older ones
	// into v1beta2, the one the controllers work with and the API server stores.
	utilruntime.Must(bootstrapv1alpha3.AddToScheme(scheme.Scheme))
	utilruntime.Must(bootstrapv1beta1.AddToScheme(scheme.Scheme))
	utilruntime.Must(bootstrapv1beta2.AddToScheme(scheme.Scheme))
	// ExtensionConfig is written by the in-place update registrar, which reaches it through the
	// manager's client and so needs the type in this shared scheme.
	utilruntime.Must(runtimev1.AddToScheme(scheme.Scheme))
	// The CRD migrator reads and patches the provider's CustomResourceDefinitions.
	utilruntime.Must(apiextensionsv1.AddToScheme(scheme.Scheme))

	// +kubebuilder:scaffold:scheme
}
