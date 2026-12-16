package v1alpha3

import (
	"reflect"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apimachineryconversion "k8s.io/apimachinery/pkg/conversion"
	"k8s.io/utils/ptr"
	clusterv1beta2 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	utilconversion "sigs.k8s.io/cluster-api/util/conversion"
	"sigs.k8s.io/controller-runtime/pkg/conversion"

	bsv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
)

// ConvertTo converts this TalosConfig to the Hub version (v1beta2).
func (src *TalosConfig) ConvertTo(dstRaw conversion.Hub) error {
	dst := dstRaw.(*bsv1beta2.TalosConfig)
	if err := Convert_v1alpha3_TalosConfig_To_v1beta2_TalosConfig(src, dst, nil); err != nil {
		return err
	}

	// Restore the Hub-only fields that ConvertFrom stashed on the way down.
	restored := &bsv1beta2.TalosConfig{}
	ok, err := utilconversion.UnmarshalData(src, restored)
	if err != nil {
		return err
	}

	// spec.imageFactory and status.imageFactory exist only in the hub.
	dst.Spec.ImageFactory = restored.Spec.ImageFactory
	dst.Spec.RestrictJoin = restored.Spec.RestrictJoin
	dst.Spec.ResetOnDelete = restored.Spec.ResetOnDelete
	dst.Status.ImageFactory = restored.Status.ImageFactory

	// Recover intent for bool values converted to *bool.
	initialization := bsv1beta2.TalosConfigInitializationStatus{}
	restoredBootstrapDataSecretCreated := restored.Status.Initialization.DataSecretCreated
	clusterv1beta2.Convert_bool_To_Pointer_bool(src.Status.Ready, ok, restoredBootstrapDataSecretCreated, &initialization.DataSecretCreated)
	if !reflect.DeepEqual(initialization, bsv1beta2.TalosConfigInitializationStatus{}) {
		dst.Status.Initialization = initialization
	}

	return nil
}

// ConvertFrom converts from the Hub version (v1beta2) to this version (v1alpha3).
func (dst *TalosConfig) ConvertFrom(srcRaw conversion.Hub) error {
	src := srcRaw.(*bsv1beta2.TalosConfig)
	if err := Convert_v1beta2_TalosConfig_To_v1alpha3_TalosConfig(src, dst, nil); err != nil {
		return err
	}

	// Stash the Hub-only fields this version cannot hold, so ConvertTo can restore them.
	// The hub object is not used after this point, so the no-copy variant is safe.
	if err := utilconversion.MarshalDataUnsafeNoCopy(src, dst); err != nil {
		return err
	}

	return nil
}

func (src *TalosConfigList) ConvertTo(dstRaw conversion.Hub) error {
	dst := dstRaw.(*bsv1beta2.TalosConfigList)
	return Convert_v1alpha3_TalosConfigList_To_v1beta2_TalosConfigList(src, dst, nil)
}

func (dst *TalosConfigList) ConvertFrom(srcRaw conversion.Hub) error {
	src := srcRaw.(*bsv1beta2.TalosConfigList)
	return Convert_v1beta2_TalosConfigList_To_v1alpha3_TalosConfigList(src, dst, nil)
}

// ConvertTo converts this TalosConfigTemplate to the Hub version (v1beta2).
func (src *TalosConfigTemplate) ConvertTo(dstRaw conversion.Hub) error {
	dst := dstRaw.(*bsv1beta2.TalosConfigTemplate)
	if err := Convert_v1alpha3_TalosConfigTemplate_To_v1beta2_TalosConfigTemplate(src, dst, nil); err != nil {
		return err
	}

	// Restore the Hub-only fields that ConvertFrom stashed on the way down.
	restored := &bsv1beta2.TalosConfigTemplate{}
	ok, err := utilconversion.UnmarshalData(src, restored)
	if err != nil || !ok {
		return err
	}

	// spec.template.spec.imageFactory exists only in the hub.
	dst.Spec.Template.Spec.ImageFactory = restored.Spec.Template.Spec.ImageFactory
	dst.Spec.Template.Spec.RestrictJoin = restored.Spec.Template.Spec.RestrictJoin
	dst.Spec.Template.Spec.ResetOnDelete = restored.Spec.Template.Spec.ResetOnDelete

	// spec.template.metadata has no v1alpha3 peer, so it only survives via the annotation.
	dst.Spec.Template.ObjectMeta = restored.Spec.Template.ObjectMeta

	return nil
}

// ConvertFrom converts from the Hub version (v1beta2) to this version (v1alpha3).
func (dst *TalosConfigTemplate) ConvertFrom(srcRaw conversion.Hub) error {
	src := srcRaw.(*bsv1beta2.TalosConfigTemplate)
	if err := Convert_v1beta2_TalosConfigTemplate_To_v1alpha3_TalosConfigTemplate(src, dst, nil); err != nil {
		return err
	}

	// Stash the Hub-only fields this version cannot hold, so ConvertTo can restore them.
	if err := utilconversion.MarshalData(src, dst); err != nil {
		return err
	}

	return nil
}

func (src *TalosConfigTemplateList) ConvertTo(dstRaw conversion.Hub) error {
	dst := dstRaw.(*bsv1beta2.TalosConfigTemplateList)
	return Convert_v1alpha3_TalosConfigTemplateList_To_v1beta2_TalosConfigTemplateList(src, dst, nil)
}

func (dst *TalosConfigTemplateList) ConvertFrom(srcRaw conversion.Hub) error {
	src := srcRaw.(*bsv1beta2.TalosConfigTemplateList)
	return Convert_v1beta2_TalosConfigTemplateList_To_v1alpha3_TalosConfigTemplateList(src, dst, nil)
}

func Convert_v1alpha3_TalosConfigStatus_To_v1beta2_TalosConfigStatus(in *TalosConfigStatus, out *bsv1beta2.TalosConfigStatus, s apimachineryconversion.Scope) error {
	if err := autoConvert_v1alpha3_TalosConfigStatus_To_v1beta2_TalosConfigStatus(in, out, s); err != nil {
		return err
	}

	// Reset conditions from autogenerated conversions
	// NOTE: v1beta1 contract conditions should not be automatically be converted into v1beta2 contract conditions.
	out.Conditions = nil

	// Retrieve new conditions (v1beta2) from the v1beta2 field.
	if in.V1Beta2 != nil {
		out.Conditions = in.V1Beta2.Conditions
	}

	// Legacy conditions and failure fields have no place in the hub.

	return nil
}

func Convert_v1beta2_TalosConfigStatus_To_v1alpha3_TalosConfigStatus(in *bsv1beta2.TalosConfigStatus, out *TalosConfigStatus, s apimachineryconversion.Scope) error {
	if err := autoConvert_v1beta2_TalosConfigStatus_To_v1alpha3_TalosConfigStatus(in, out, s); err != nil {
		return err
	}

	// The generated conversion derives the old-shape conditions from the v1beta2 ones; the
	// failure fields have no v1beta2 source and stay empty.

	// Do not convert an unset DataSecretName into a pointer to an empty string.
	if in.DataSecretName == "" {
		out.DataSecretName = nil
	}

	// Move initialization to old fields
	out.Ready = ptr.Deref(in.Initialization.DataSecretCreated, false)

	// Move new conditions (v1beta2) to the v1beta2 field.
	if in.Conditions == nil {
		return nil
	}
	out.V1Beta2 = &TalosConfigV1Beta2Status{}
	out.V1Beta2.Conditions = in.Conditions

	return nil
}

// Convert_v1beta2_TalosConfigTemplateResource_To_v1alpha3_TalosConfigTemplateResource converts a
// hub template resource down to v1alpha3.
//
// v1alpha3 has no template metadata, so the field is dropped here and restored from the
// conversion-data annotation by TalosConfigTemplate.ConvertTo.
func Convert_v1beta2_TalosConfigTemplateResource_To_v1alpha3_TalosConfigTemplateResource(in *bsv1beta2.TalosConfigTemplateResource, out *TalosConfigTemplateResource, s apimachineryconversion.Scope) error {
	return autoConvert_v1beta2_TalosConfigTemplateResource_To_v1alpha3_TalosConfigTemplateResource(in, out, s)
}

// Convert_v1beta2_TalosConfigSpec_To_v1alpha3_TalosConfigSpec converts the hub spec down to
// v1alpha3. spec.imageFactory and spec.resetOnDelete have no v1alpha3 counterpart and are dropped here; ConvertFrom
// stashes the hub object so ConvertTo restores it on the way back up.
func Convert_v1beta2_TalosConfigSpec_To_v1alpha3_TalosConfigSpec(in *bsv1beta2.TalosConfigSpec, out *TalosConfigSpec, s apimachineryconversion.Scope) error {
	return autoConvert_v1beta2_TalosConfigSpec_To_v1alpha3_TalosConfigSpec(in, out, s)
}

// Convert_v1alpha3_Condition_To_v1_Condition is required by conversion-gen for the status
// conditions; the hand-written status conversions decide when it is used.
func Convert_v1alpha3_Condition_To_v1_Condition(in *Condition, out *metav1.Condition, _ apimachineryconversion.Scope) error {
	*out = metav1.Condition{
		Type:               string(in.Type),
		Status:             metav1.ConditionStatus(in.Status),
		LastTransitionTime: in.LastTransitionTime,
		Reason:             in.Reason,
		Message:            in.Message,
	}

	return nil
}

// Convert_v1_Condition_To_v1alpha3_Condition derives an old-shape condition; severity has no
// v1beta2 equivalent and stays empty.
func Convert_v1_Condition_To_v1alpha3_Condition(in *metav1.Condition, out *Condition, _ apimachineryconversion.Scope) error {
	*out = Condition{
		Type:               ConditionType(in.Type),
		Status:             corev1.ConditionStatus(in.Status),
		LastTransitionTime: in.LastTransitionTime,
		Reason:             in.Reason,
		Message:            in.Message,
	}

	return nil
}
