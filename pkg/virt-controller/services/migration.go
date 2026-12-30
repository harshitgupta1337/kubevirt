package services

import v1 "kubevirt.io/api/core/v1"

// MigrationContext supplies resolved source state to a migration-target renderer.
// Renderers must not modify Migration.
type MigrationContext struct {
	Migration              *v1.VirtualMachineInstanceMigration
	SourceNodeLabels       map[string]string
	SourcePodNodeSelectors map[string]string
}
