package services

import (
	"strings"

	k8sv1 "k8s.io/api/core/v1"
	v1 "kubevirt.io/api/core/v1"
)

// MigrationContext supplies resolved source state to a migration-target renderer.
// Renderers must not modify Migration.
type MigrationContext struct {
	Migration              *v1.VirtualMachineInstanceMigration
	SourceNodeLabels       map[string]string
	SourcePodNodeSelectors map[string]string
}

// PodConfigurator applies core-only preparation after rendering.
type PodConfigurator func(*k8sv1.Pod) error

func applyMigrationCPUVendorSelector(nodeSelector, sourceNodeLabels map[string]string) {
	for key := range nodeSelector {
		if strings.HasPrefix(key, v1.CPUModelVendorLabel) {
			return
		}
	}
	for key := range sourceNodeLabels {
		if strings.HasPrefix(key, v1.CPUModelVendorLabel) {
			nodeSelector[key] = "true"
			return
		}
	}
}
