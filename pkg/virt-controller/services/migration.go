package services

import (
	k8sv1 "k8s.io/api/core/v1"
	v1 "kubevirt.io/api/core/v1"
)

// MigrationContext is used only when rendering a migration target.
// Renderers must not modify Migration.
type MigrationContext struct {
	Migration              *v1.VirtualMachineInstanceMigration
	SourceNodeLabels       map[string]string
	SourcePodNodeSelectors map[string]string
}

// PodConfigurator applies core-only preparation after rendering.
// The caller resolves external state before constructing a configurator.
type PodConfigurator func(*k8sv1.Pod) error
