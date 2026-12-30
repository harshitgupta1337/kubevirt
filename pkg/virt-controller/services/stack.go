package services

import (
	"fmt"
	"strconv"
	"strings"

	k8sv1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	v1 "kubevirt.io/api/core/v1"
	"kubevirt.io/client-go/log"

	"kubevirt.io/kubevirt/pkg/util"
	virtconfig "kubevirt.io/kubevirt/pkg/virt-config"
	"kubevirt.io/kubevirt/pkg/virt-config/featuregate"
	"kubevirt.io/kubevirt/pkg/vmitrait"
)

type stackRenderResult struct {
	compute                       k8sv1.Container
	devices                       []k8sv1.ResourceName
	overhead                      resource.Quantity
	nodeSelector                  map[string]string
	terminationGracePeriodSeconds int64
}

func (t *TemplateService) renderStack(vmi *v1.VirtualMachineInstance, role launcherPodRole, hookSidecarCount int) (stackRenderResult, error) {
	verbosity, err := t.resolveLauncherLogVerbosity(vmi)
	if err != nil {
		return stackRenderResult{}, err
	}

	selectors := NodeSelectorRenderer{podNodeSelectors: make(map[string]string)}
	for _, option := range t.stackNodeSelectorOptions(vmi) {
		option(&selectors)
	}
	selectors.applyStackSelectors()

	const gracePeriodPaddingSeconds int64 = 15
	launcherGracePeriodSeconds := gracePeriodInSeconds(vmi) + gracePeriodPaddingSeconds

	return stackRenderResult{
		compute:                       t.renderInTreeCompute(vmi, role, launcherGracePeriodSeconds, hookSidecarCount, verbosity),
		devices:                       t.inTreeStackDevices(),
		overhead:                      calculateStackMemoryOverhead(t.clusterConfig, vmi, t.launcherHypervisorResources),
		nodeSelector:                  selectors.podNodeSelectors,
		terminationGracePeriodSeconds: launcherGracePeriodSeconds + gracePeriodPaddingSeconds,
	}, nil
}

func (t *TemplateService) inTreeStackDevices() []k8sv1.ResourceName {
	if t.clusterConfig.AllowEmulation() {
		return nil
	}
	return []k8sv1.ResourceName{ConstructHypervisorResourceName(t.launcherHypervisorResources)}
}

func (t *TemplateService) renderInTreeCompute(vmi *v1.VirtualMachineInstance, role launcherPodRole, gracePeriodSeconds int64, hookSidecarCount int, verbosity uint) k8sv1.Container {
	compute := k8sv1.Container{Image: t.launcherImage}
	if role == launcherPodTemporary {
		log.DefaultLogger().Infof("RUNNING doppleganger pod for %s", vmi.Name)
		compute.Command = []string{"/bin/bash"}
		compute.Args = []string{"-c", "echo", "bound PVCs"}
	} else {
		compute.Command = []string{"/usr/bin/virt-launcher-monitor"}
		compute.Args = []string{
			"--qemu-timeout", generateQemuTimeoutWithJitter(t.launcherQemuTimeout),
			"--name", vmi.Name,
			"--uid", string(vmi.UID),
			"--namespace", vmi.Namespace,
			"--kubevirt-share-dir", t.virtShareDir,
			"--ephemeral-disk-dir", t.ephemeralDiskDir,
			"--container-disk-dir", t.containerDiskDir,
			"--grace-period-seconds", strconv.Itoa(int(gracePeriodSeconds)),
			"--hook-sidecars", strconv.Itoa(hookSidecarCount),
			"--ovmf-path", t.clusterConfig.GetOVMFPath(vmi.Spec.Architecture),
			"--disk-memory-limit", strconv.Itoa(int(t.clusterConfig.GetDiskVerification().MemoryLimit.Value())),
			"--hypervisor", t.clusterConfig.GetHypervisor().Name,
		}
		if vmitrait.IsNonRoot(vmi) {
			compute.Args = append(compute.Args, "--run-as-nonroot")
		}
		if t.clusterConfig.IsFeatureGateEnabled(featuregate.ImageVolume) {
			compute.Args = append(compute.Args, "--image-volume")
		}
		if t.clusterConfig.IsFeatureGateEnabled(featuregate.MDevVGPULiveMigration) {
			compute.Args = append(compute.Args, "--vgpu-dedicated-hook")
		}
		if t.clusterConfig.IsFeatureGateEnabled(featuregate.VMStatsCollector) {
			compute.Args = append(compute.Args, "--vm-stats-collector")
		}
		if t.clusterConfig.IsFeatureGateEnabled(featuregate.FirmwareAutoSelection) {
			compute.Args = append(compute.Args, "--firmware-auto-selection")
		}
		if t.clusterConfig.IsFeatureGateEnabled(featuregate.ARM64SecureBoot) {
			compute.Args = append(compute.Args, "--arm64-secure-boot")
		}
		if customDebugFilters, exists := vmi.Annotations[v1.CustomLibvirtLogFiltersAnnotation]; exists {
			log.Log.Object(vmi).Infof("Applying custom debug filters for vmi %s: %s", vmi.Name, customDebugFilters)
			compute.Args = append(compute.Args, "--libvirt-log-filters", customDebugFilters)
		}
	}

	if t.clusterConfig.AllowEmulation() {
		compute.Args = append(compute.Args, "--allow-emulation")
	}
	if t.useSoftwareEmulation(vmi) {
		compute.Command = append(compute.Command, "--allow-cross-arch-emulation")
	}
	if checkForKeepLauncherAfterFailure(vmi) {
		compute.Args = append(compute.Args, "--keep-after-failure")
	}
	if _, ok := vmi.Annotations[v1.FuncTestLauncherFailFastAnnotation]; ok {
		compute.Args = append(compute.Args, "--simulate-crash")
	}

	if label, exists := vmi.Labels[logVerbosity]; exists {
		compute.Env = append(compute.Env, k8sv1.EnvVar{Name: util.ENV_VAR_VIRT_LAUNCHER_LOG_VERBOSITY, Value: label})
	} else if verbosity != virtconfig.DefaultVirtLauncherLogVerbosity {
		compute.Env = append(compute.Env, k8sv1.EnvVar{Name: util.ENV_VAR_VIRT_LAUNCHER_LOG_VERBOSITY, Value: fmt.Sprint(verbosity)})
	}
	if labelValue, ok := vmi.Labels[debugLogs]; (ok && strings.EqualFold(labelValue, "true")) || verbosity > util.EXT_LOG_VERBOSITY_THRESHOLD {
		compute.Env = append(compute.Env, k8sv1.EnvVar{Name: util.ENV_VAR_LIBVIRT_DEBUG_LOGS, Value: "1"})
	}
	if labelValue, ok := vmi.Labels[virtiofsDebugLogs]; (ok && strings.EqualFold(labelValue, "true")) || verbosity > util.EXT_LOG_VERBOSITY_THRESHOLD {
		compute.Env = append(compute.Env, k8sv1.EnvVar{Name: envVarVirtiofsDebugLogs, Value: "1"})
	}
	return compute
}

func (t *TemplateService) resolveLauncherLogVerbosity(vmi *v1.VirtualMachineInstance) (uint, error) {
	if label, exists := vmi.Labels[logVerbosity]; exists {
		value, err := strconv.Atoi(label)
		if err != nil {
			return 0, fmt.Errorf("verbosity %s cannot cast to int: %v", label, err)
		}
		return uint(value), nil
	}
	return t.clusterConfig.GetVirtLauncherVerbosity(), nil
}
