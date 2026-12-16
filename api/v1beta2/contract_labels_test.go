// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package v1beta2_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/version"
	"sigs.k8s.io/yaml"
)

const (
	crdDir            = "../../config/crd/bases"
	crdKustomization  = "../../config/crd/kustomization.yaml"
	contractLabelBase = "cluster.x-k8s.io/v"

	// currentContract is the Cluster API contract the storage version of every CRD implements.
	currentContract = "cluster.x-k8s.io/v1beta2"
)

// kustomizationLabels reads the labels config/crd/kustomization.yaml puts on every CRD.
func kustomizationLabels(t *testing.T) map[string]string {
	t.Helper()

	data, err := os.ReadFile(crdKustomization)
	if err != nil {
		t.Fatalf("reading %s: %v", crdKustomization, err)
	}

	var kustomization struct {
		CommonLabels map[string]string `json:"commonLabels"`
		Labels       []struct {
			Pairs map[string]string `json:"pairs"`
		} `json:"labels"`
	}

	if err := yaml.Unmarshal(data, &kustomization); err != nil {
		t.Fatalf("parsing %s: %v", crdKustomization, err)
	}

	labels := map[string]string{}

	for key, value := range kustomization.CommonLabels {
		labels[key] = value
	}

	for _, entry := range kustomization.Labels {
		for key, value := range entry.Pairs {
			labels[key] = value
		}
	}

	return labels
}

// Cluster API finds the API version of a provider's object through the cluster.x-k8s.io/<contract>
// labels of its CRD, and the contract asks every version a label names to be one the CRD serves.
// A label that names another kind's version sends Cluster API to a version that does not exist.
//
// Of the versions named for its own contract Cluster API takes the newest, which has to be the one
// the controllers work with and the API server stores. And it looks the other way round too, from
// the version of an object it holds to the contract that version implements, so a served version
// that no label names is one Cluster API cannot place.
func TestContractLabelsNameServedVersions(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(crdDir, "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no CRDs in %s: %v", crdDir, err)
	}

	shared := kustomizationLabels(t)

	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("reading %s: %v", file, err)
		}

		crd := &apiextensionsv1.CustomResourceDefinition{}
		if err := yaml.Unmarshal(data, crd); err != nil {
			t.Fatalf("parsing %s: %v", file, err)
		}

		served := map[string]bool{}
		storage := ""

		for _, version := range crd.Spec.Versions {
			served[version.Name] = version.Served

			if version.Storage {
				storage = version.Name
			}
		}

		labels := map[string]string{}
		for key, value := range shared {
			labels[key] = value
		}

		for key, value := range crd.Labels {
			labels[key] = value
		}

		named := map[string]bool{}

		for key, value := range labels {
			if !strings.HasPrefix(key, contractLabelBase) {
				continue
			}

			for _, version := range strings.Split(value, "_") {
				named[version] = true

				if !served[version] {
					t.Errorf("%s: label %s names %s, which the CRD does not serve", crd.Name, key, version)
				}
			}
		}

		for version, isServed := range served {
			if isServed && !named[version] {
				t.Errorf("%s: no contract label names %s, which the CRD serves", crd.Name, version)
			}
		}

		if newest := newestVersion(strings.Split(labels[currentContract], "_")); newest != storage {
			t.Errorf("%s: label %s is %q, whose newest version is %q, want the storage version %q",
				crd.Name, currentContract, labels[currentContract], newest, storage)
		}
	}
}

// newestVersion picks a version the way Cluster API does: v1beta2 before v1beta1 before v1alpha3.
func newestVersion(versions []string) string {
	newest := ""

	for _, candidate := range versions {
		if newest == "" || version.CompareKubeAwareVersionStrings(candidate, newest) > 0 {
			newest = candidate
		}
	}

	return newest
}
