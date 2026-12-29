package services

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	k8sv1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	v1 "kubevirt.io/api/core/v1"
	"kubevirt.io/client-go/log"

	"kubevirt.io/kubevirt/pkg/storage/virtiofs"
	"kubevirt.io/kubevirt/pkg/util"
	virtconfig "kubevirt.io/kubevirt/pkg/virt-config"
	"kubevirt.io/kubevirt/pkg/virt-config/featuregate"
	"kubevirt.io/kubevirt/pkg/vmitrait"
)

type stackVolumeLayout struct {
	volumes []k8sv1.Volume
	mounts  []k8sv1.VolumeMount
}

type stackRenderResult struct {
	compute      k8sv1.Container
	sidecars     []k8sv1.Container
	volumes      stackVolumeLayout
	nodeSelector map[string]string
	overhead     resource.Quantity
	devices      []k8sv1.ResourceName
	// terminationGracePeriodSeconds is the Pod grace period. It must exceed
	// the launcher's own shutdown timeout.
	terminationGracePeriodSeconds int64
}

func (t *TemplateService) renderStack(vmi *v1.VirtualMachineInstance, role launcherPodRole, migration MigrationContext, placementSelectors map[string]string, hookSidecarCount int) (stackRenderResult, error) {
	verbosity, err := t.resolveLauncherLogVerbosity(vmi)
	if err != nil {
		return stackRenderResult{}, err
	}

	selectors := NodeSelectorRenderer{podNodeSelectors: make(map[string]string)}
	for _, option := range t.stackNodeSelectorOptions(vmi) {
		option(&selectors)
	}
	selectors.applyStackSelectors()
	if role == launcherPodMigrationTarget {
		if err := renderInTreeMigrationCPUSelectors(vmi, migration, placementSelectors, selectors.podNodeSelectors); err != nil {
			return stackRenderResult{}, err
		}
	}

	// Pad the virt-launcher grace period.
	// Ideally we want virt-handler to handle tearing down
	// the vmi without virt-launcher's termination forcing
	// the vmi down.
	const gracePeriodPaddingSeconds int64 = 15
	launcherGracePeriodSeconds := gracePeriodInSeconds(vmi) + gracePeriodPaddingSeconds

	return stackRenderResult{
		compute:                       t.renderInTreeCompute(vmi, role, launcherGracePeriodSeconds, hookSidecarCount, verbosity),
		sidecars:                      generateVirtioFSContainers(vmi, t.launcherImage, t.clusterConfig),
		volumes:                       renderInTreeVolumeLayout(vmi),
		nodeSelector:                  selectors.podNodeSelectors,
		overhead:                      calculateStackMemoryOverhead(t.clusterConfig, vmi, t.launcherHypervisorResources),
		devices:                       t.inTreeStackDevices(),
		terminationGracePeriodSeconds: launcherGracePeriodSeconds + gracePeriodPaddingSeconds,
	}, nil
}

func renderInTreeMigrationCPUSelectors(vmi *v1.VirtualMachineInstance, migration MigrationContext, placementSelectors, stackSelectors map[string]string) error {
	if cpu := vmi.Spec.Domain.CPU; cpu != nil && cpu.Model == v1.CPUModeHostModel {
		selectors := make(map[string]string)
		if !migration.Migration.IsDecentralizedTarget() {
			for key, value := range migration.SourcePodNodeSelectors {
				if strings.Contains(key, v1.CPUFeatureLabel) || strings.Contains(key, v1.SupportedHostModelMigrationCPU) {
					selectors[key] = value
				}
			}
		}
		if len(selectors) == 0 {
			var hostModel, hostModelValue string
			for key, value := range migration.SourceNodeLabels {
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
			log.Log.Object(vmi).V(5).Infof("cpu model label selector (\"%s\") defined for migration target pod", modelSelector)
		}
		maps.Copy(stackSelectors, selectors)
	}

	// Use the source vendor only when no target selector already specifies one.
	for _, selectors := range []map[string]string{placementSelectors, stackSelectors} {
		for key := range selectors {
			if strings.HasPrefix(key, v1.CPUModelVendorLabel) {
				return nil
			}
		}
	}
	for key := range migration.SourceNodeLabels {
		if strings.HasPrefix(key, v1.CPUModelVendorLabel) {
			stackSelectors[key] = "true"
			break
		}
	}
	return nil
}

func renderInTreeVolumeLayout(vmi *v1.VirtualMachineInstance) stackVolumeLayout {
	layout := stackVolumeLayout{
		volumes: []k8sv1.Volume{emptyDirVolume("libvirt-runtime")},
		mounts:  []k8sv1.VolumeMount{mountPath("libvirt-runtime", "/var/run/libvirt")},
	}
	backendStorage := inTreeBackendStorageLayout(vmi)
	layout.volumes = append(layout.volumes, backendStorage.volumes...)
	layout.mounts = append(layout.mounts, backendStorage.mounts...)
	if hasHugePages(vmi) {
		hugepages := inTreeHugepagesLayout()
		layout.volumes = append(layout.volumes, hugepages.volumes...)
		layout.mounts = append(layout.mounts, hugepages.mounts...)
	}
	if vmitrait.IsVMIVirtiofsEnabled(vmi) {
		layout.volumes = append(layout.volumes, emptyDirVolume(virtiofs.VirtioFSContainers))
		layout.mounts = append(layout.mounts, mountPath(virtiofs.VirtioFSContainers, virtiofs.VirtioFSContainersMountBaseDir))
	}
	return layout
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
