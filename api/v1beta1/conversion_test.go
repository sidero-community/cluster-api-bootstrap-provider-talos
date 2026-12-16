// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package v1beta1

import (
	"bytes"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/apitesting/fuzzer"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	runtimeserializer "k8s.io/apimachinery/pkg/runtime/serializer"
	utilconversion "sigs.k8s.io/cluster-api/util/conversion"
	"sigs.k8s.io/controller-runtime/pkg/conversion"
	"sigs.k8s.io/randfill"

	bootstrapv1beta2 "github.com/siderolabs/cluster-api-bootstrap-provider-talos/api/v1beta2"
)

var (
	_ conversion.Convertible = &TalosConfig{}
	_ conversion.Convertible = &TalosConfigList{}
	_ conversion.Convertible = &TalosConfigTemplate{}
	_ conversion.Convertible = &TalosConfigTemplateList{}
)

// Nothing is lost in either direction: an object written as v1beta1 and stored as v1beta2 reads
// back as it was written, and so does one written as v1beta2 and read as v1beta1.
func TestFuzzyConversion(t *testing.T) {
	t.Run("for TalosConfig", utilconversion.FuzzTestFunc(utilconversion.FuzzTestFuncInput{
		Hub:         &bootstrapv1beta2.TalosConfig{},
		Spoke:       &TalosConfig{},
		FuzzerFuncs: []fuzzer.FuzzerFuncs{patchFuzzFuncs},
	}))

	t.Run("for TalosConfigTemplate", utilconversion.FuzzTestFunc(utilconversion.FuzzTestFuncInput{
		Hub:         &bootstrapv1beta2.TalosConfigTemplate{},
		Spoke:       &TalosConfigTemplate{},
		FuzzerFuncs: []fuzzer.FuzzerFuncs{patchFuzzFuncs},
	}))
}

func patchFuzzFuncs(_ runtimeserializer.CodecFactory) []any {
	return []any{
		func(in *bootstrapv1beta2.ConfigPatches, c randfill.Continue) {
			c.FillNoCustom(in)

			in.Value = fuzzJSON(c)
		},
		func(in *ConfigPatches, c randfill.Continue) {
			c.FillNoCustom(in)

			in.Value = fuzzJSON(c)
		},
	}
}

// Patch values are raw JSON, so they have to be valid JSON to survive a round trip.
func fuzzJSON(c randfill.Continue) apiextensions.JSON {
	return apiextensions.JSON{Raw: []byte(strconv.Quote(c.String(0)))}
}

// The two versions are the same document under two names. The in-place update extension relies on
// it: it decodes the spec of whichever of the two Cluster API sends into the hub's type, and the
// configuration hash it compares is taken over that type's JSON.
func TestSpecAndStatusReadTheSameInBothVersions(t *testing.T) {
	filler := randfill.New().NilChance(0.2).NumElements(1, 3).Funcs(patchFuzzFuncs(runtimeserializer.CodecFactory{})...)

	strictly := func(t *testing.T, data []byte, into any) {
		t.Helper()

		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		require.NoError(t, decoder.Decode(into), "the two versions no longer have the same fields: %s", data)
	}

	for range 200 {
		spoke := &TalosConfig{}
		filler.Fill(&spoke.Spec)
		filler.Fill(&spoke.Status)
		spoke.Status.Conditions = nil

		asSpoke, err := json.Marshal(struct {
			Spec   TalosConfigSpec   `json:"spec"`
			Status TalosConfigStatus `json:"status"`
		}{spoke.Spec, spoke.Status})
		require.NoError(t, err)

		var hub struct {
			Spec   bootstrapv1beta2.TalosConfigSpec   `json:"spec"`
			Status bootstrapv1beta2.TalosConfigStatus `json:"status"`
		}

		strictly(t, asSpoke, &hub)

		asHub, err := json.Marshal(hub)
		require.NoError(t, err)
		require.JSONEq(t, string(asSpoke), string(asHub))

		// And the conversion says the same as the wire does.
		converted := &bootstrapv1beta2.TalosConfig{}
		require.NoError(t, spoke.ConvertTo(converted))

		asConverted, err := json.Marshal(struct {
			Spec   bootstrapv1beta2.TalosConfigSpec   `json:"spec"`
			Status bootstrapv1beta2.TalosConfigStatus `json:"status"`
		}{converted.Spec, converted.Status})
		require.NoError(t, err)
		require.JSONEq(t, string(asSpoke), string(asConverted))

		hash, err := bootstrapv1beta2.InPlaceConfigHash(converted.Spec, "1.35.0", "")
		require.NoError(t, err)

		fromWire, err := bootstrapv1beta2.InPlaceConfigHash(hub.Spec, "1.35.0", "")
		require.NoError(t, err)
		require.Equal(t, fromWire, hash)
	}
}

func TestConversionKeepsTheObjectsIdentity(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))
	require.NoError(t, bootstrapv1beta2.AddToScheme(scheme))

	spoke := &TalosConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "cfg", Namespace: "default", Labels: map[string]string{"a": "b"}},
		Spec:       TalosConfigSpec{GenerateType: "worker", TalosVersion: "v1.14"},
	}

	hub := &bootstrapv1beta2.TalosConfig{}
	require.NoError(t, scheme.Convert(spoke, hub, nil))
	require.Equal(t, spoke.ObjectMeta, hub.ObjectMeta)
	require.Equal(t, "worker", hub.Spec.GenerateType)
	require.Empty(t, hub.Annotations, "nothing needs to be stashed between two versions with the same fields")

	back := &TalosConfig{}
	require.NoError(t, scheme.Convert(hub, back, nil))
	require.Equal(t, spoke, back)
}
