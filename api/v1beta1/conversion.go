// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package v1beta1

import (
	"sigs.k8s.io/controller-runtime/pkg/conversion"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
)

// This version and the hub, v1beta2, both implement the Cluster API v1beta2 contract and have the
// same fields, so every conversion below is the generated one and nothing has to be stashed on the
// way down. A field that is added to the hub alone changes that: it then needs a place in the
// conversion-data annotation, as v1alpha3 has for the fields it lacks. The round-trip test in this
// package fails until it gets one.

// ConvertTo converts this TalosConfig to the Hub version (v1beta2).
func (src *TalosConfig) ConvertTo(dstRaw conversion.Hub) error {
	return Convert_v1beta1_TalosConfig_To_v1beta2_TalosConfig(src, dstRaw.(*bootstrapv1beta2.TalosConfig), nil)
}

// ConvertFrom converts from the Hub version (v1beta2) to this version.
func (dst *TalosConfig) ConvertFrom(srcRaw conversion.Hub) error {
	return Convert_v1beta2_TalosConfig_To_v1beta1_TalosConfig(srcRaw.(*bootstrapv1beta2.TalosConfig), dst, nil)
}

// ConvertTo converts this TalosConfigList to the Hub version (v1beta2).
func (src *TalosConfigList) ConvertTo(dstRaw conversion.Hub) error {
	return Convert_v1beta1_TalosConfigList_To_v1beta2_TalosConfigList(src, dstRaw.(*bootstrapv1beta2.TalosConfigList), nil)
}

// ConvertFrom converts from the Hub version (v1beta2) to this version.
func (dst *TalosConfigList) ConvertFrom(srcRaw conversion.Hub) error {
	return Convert_v1beta2_TalosConfigList_To_v1beta1_TalosConfigList(srcRaw.(*bootstrapv1beta2.TalosConfigList), dst, nil)
}

// ConvertTo converts this TalosConfigTemplate to the Hub version (v1beta2).
func (src *TalosConfigTemplate) ConvertTo(dstRaw conversion.Hub) error {
	return Convert_v1beta1_TalosConfigTemplate_To_v1beta2_TalosConfigTemplate(src, dstRaw.(*bootstrapv1beta2.TalosConfigTemplate), nil)
}

// ConvertFrom converts from the Hub version (v1beta2) to this version.
func (dst *TalosConfigTemplate) ConvertFrom(srcRaw conversion.Hub) error {
	return Convert_v1beta2_TalosConfigTemplate_To_v1beta1_TalosConfigTemplate(srcRaw.(*bootstrapv1beta2.TalosConfigTemplate), dst, nil)
}

// ConvertTo converts this TalosConfigTemplateList to the Hub version (v1beta2).
func (src *TalosConfigTemplateList) ConvertTo(dstRaw conversion.Hub) error {
	return Convert_v1beta1_TalosConfigTemplateList_To_v1beta2_TalosConfigTemplateList(src, dstRaw.(*bootstrapv1beta2.TalosConfigTemplateList), nil)
}

// ConvertFrom converts from the Hub version (v1beta2) to this version.
func (dst *TalosConfigTemplateList) ConvertFrom(srcRaw conversion.Hub) error {
	return Convert_v1beta2_TalosConfigTemplateList_To_v1beta1_TalosConfigTemplateList(srcRaw.(*bootstrapv1beta2.TalosConfigTemplateList), dst, nil)
}
