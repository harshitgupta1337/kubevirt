/*
 * This file is part of the KubeVirt project
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 *
 * Copyright The KubeVirt Authors.
 *
 */

package services

import (
	"fmt"
	"maps"
	"strings"

	k8sv1 "k8s.io/api/core/v1"
	v1 "kubevirt.io/api/core/v1"
	"kubevirt.io/client-go/log"
)

// PodConfigurator applies caller-specific, in-memory manifest preparation.
// Callers must resolve external state before constructing a configurator.
type PodConfigurator func(*k8sv1.Pod) error

// MigrationContext keeps source capabilities separate from the scheduling
// requirements already established on the running source Pod.
type MigrationContext struct {
	SourceNodeLabels       map[string]string
	SourcePodNodeSelectors map[string]string
}

func prepareMigrationCPUSelectors(vmi *v1.VirtualMachineInstance, migration *v1.VirtualMachineInstanceMigration, pod *k8sv1.Pod, migrationContext *MigrationContext) error {
	if cpu := vmi.Spec.Domain.CPU; cpu != nil && cpu.Model == v1.CPUModeHostModel {
		var selectors map[string]string
		var err error
		if migration.IsDecentralizedTarget() {
			var modelSelector string
			selectors, modelSelector, err = getHostCPUModelSelectors(migrationContext.SourceNodeLabels)
			if err == nil {
				log.Log.V(3).Infof("cpu model label selector (\"%s\") defined for migration target pod", modelSelector)
			}
		} else {
			selectors, err = prepareHostCPUModelSelectors(pod, migrationContext)
		}
		if err != nil {
			return err
		}
		maps.Copy(pod.Spec.NodeSelector, selectors)
	}

	if cpuVendorLabel(pod.Spec.NodeSelector) == "" {
		if vendor := cpuVendorLabel(migrationContext.SourceNodeLabels); vendor != "" {
			pod.Spec.NodeSelector[vendor] = "true"
		}
	}
	return nil
}

func prepareHostCPUModelSelectors(pod *k8sv1.Pod, migrationContext *MigrationContext) (map[string]string, error) {
	selectors := make(map[string]string)
	migratedAtLeastOnce := false
	for key, value := range migrationContext.SourcePodNodeSelectors {
		if strings.Contains(key, v1.CPUFeatureLabel) || strings.Contains(key, v1.SupportedHostModelMigrationCPU) {
			selectors[key] = value
			migratedAtLeastOnce = true
		}
	}

	if !migratedAtLeastOnce {
		// Do not accumulate features from a new host after the guest has migrated.
		hostModelSelectors, modelSelector, err := getHostCPUModelSelectors(migrationContext.SourceNodeLabels)
		if err != nil {
			return nil, err
		}
		maps.Copy(selectors, hostModelSelectors)
		log.Log.Object(pod).V(5).Infof("cpu model label selector (\"%s\") defined for migration target pod", modelSelector)
	}
	return selectors, nil
}

func getHostCPUModelSelectors(sourceLabels map[string]string) (map[string]string, string, error) {
	selectors := make(map[string]string)
	var hostModel, hostModelValue string
	for key, value := range sourceLabels {
		if model, ok := strings.CutPrefix(key, v1.HostModelCPULabel); ok {
			hostModel = model
			hostModelValue = value
		}
		if feature, ok := strings.CutPrefix(key, v1.HostModelRequiredFeaturesLabel); ok {
			selectors[v1.CPUFeatureLabel+feature] = value
		}
	}
	if hostModel == "" {
		return nil, "", fmt.Errorf("unable to locate host cpu model, does not contain label \"%s\" with information", v1.HostModelCPULabel)
	}
	modelSelector := v1.SupportedHostModelMigrationCPU + hostModel
	selectors[modelSelector] = hostModelValue
	return selectors, modelSelector, nil
}

func cpuVendorLabel(labels map[string]string) string {
	for key := range labels {
		if strings.HasPrefix(key, v1.CPUModelVendorLabel) {
			return key
		}
	}
	return ""
}
