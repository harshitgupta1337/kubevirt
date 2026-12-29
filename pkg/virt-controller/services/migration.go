package services

import k8sv1 "k8s.io/api/core/v1"

type MigrationContext struct {
	SourceNodeLabels       map[string]string
	SourcePodNodeSelectors map[string]string

	addedNodeSelector   map[string]string
	decentralizedTarget bool
}

// PodConfigurator applies core-only preparation after rendering.
// The caller resolves external state before constructing a configurator.
type PodConfigurator func(*k8sv1.Pod) error
