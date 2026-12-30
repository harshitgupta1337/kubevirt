package services

import (
	k8sv1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	v1 "kubevirt.io/api/core/v1"
)

type stackRenderResult struct {
	devices  []k8sv1.ResourceName
	overhead resource.Quantity
}

func (t *TemplateService) renderStack(vmi *v1.VirtualMachineInstance) stackRenderResult {
	return stackRenderResult{
		devices:  t.inTreeStackDevices(),
		overhead: calculateStackMemoryOverhead(t.clusterConfig, vmi, t.launcherHypervisorResources),
	}
}

func (t *TemplateService) inTreeStackDevices() []k8sv1.ResourceName {
	if t.clusterConfig.AllowEmulation() {
		return nil
	}
	return []k8sv1.ResourceName{ConstructHypervisorResourceName(t.launcherHypervisorResources)}
}
