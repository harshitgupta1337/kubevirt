package services

import k8sv1 "k8s.io/api/core/v1"

type stackRenderResult struct {
	devices []k8sv1.ResourceName
}

func (t *TemplateService) renderStack() stackRenderResult {
	return stackRenderResult{
		devices: t.inTreeStackDevices(),
	}
}

func (t *TemplateService) inTreeStackDevices() []k8sv1.ResourceName {
	if t.clusterConfig.AllowEmulation() {
		return nil
	}
	return []k8sv1.ResourceName{ConstructHypervisorResourceName(t.launcherHypervisorResources)}
}
