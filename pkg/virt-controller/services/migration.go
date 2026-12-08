package services

import (
	"fmt"
	"maps"
	"strings"

	k8sv1 "k8s.io/api/core/v1"
	v1 "kubevirt.io/api/core/v1"
	"kubevirt.io/client-go/log"
)

type MigrationContext struct {
	SourceNodeLabels       map[string]string
	SourcePodNodeSelectors map[string]string
}

// PodConfigurator applies core-only preparation after rendering.
// The caller resolves external state before constructing a configurator.
type PodConfigurator func(*k8sv1.Pod) error

func PrepareMigrationCPUSelectors(vmi *v1.VirtualMachineInstance, migration *v1.VirtualMachineInstanceMigration, pod *k8sv1.Pod, source MigrationContext) error {
	if cpu := vmi.Spec.Domain.CPU; cpu != nil && cpu.Model == v1.CPUModeHostModel {
		selectors := make(map[string]string)
		if !migration.IsDecentralizedTarget() {
			for key, value := range source.SourcePodNodeSelectors {
				if strings.Contains(key, v1.CPUFeatureLabel) || strings.Contains(key, v1.SupportedHostModelMigrationCPU) {
					selectors[key] = value
				}
			}
		}
		if len(selectors) == 0 {
			var hostModel, hostModelValue string
			for key, value := range source.SourceNodeLabels {
				if model, ok := strings.CutPrefix(key, v1.HostModelCPULabel); ok {
					hostModel, hostModelValue = model, value
				}
				if feature, ok := strings.CutPrefix(key, v1.HostModelRequiredFeaturesLabel); ok {
					selectors[v1.CPUFeatureLabel+feature] = value
				}
			}
			if hostModel == "" {
				return fmt.Errorf("unable to locate host cpu model, does not contain label \"%s\" with information", v1.HostModelCPULabel)
			}
			modelSelector := v1.SupportedHostModelMigrationCPU + hostModel
			selectors[modelSelector] = hostModelValue
			log.Log.Object(pod).V(5).Infof("cpu model label selector (\"%s\") defined for migration target pod", modelSelector)
		}
		maps.Copy(pod.Spec.NodeSelector, selectors)
	}

	for key := range pod.Spec.NodeSelector {
		if strings.HasPrefix(key, v1.CPUModelVendorLabel) {
			return nil
		}
	}
	for key := range source.SourceNodeLabels {
		if strings.HasPrefix(key, v1.CPUModelVendorLabel) {
			pod.Spec.NodeSelector[key] = "true"
			break
		}
	}
	return nil
}
