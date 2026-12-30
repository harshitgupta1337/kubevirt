package services

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	k8sv1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	v1 "kubevirt.io/api/core/v1"
	"kubevirt.io/client-go/log"

	backendstorage "kubevirt.io/kubevirt/pkg/storage/backend-storage"
	"kubevirt.io/kubevirt/pkg/storage/cbt"
	"kubevirt.io/kubevirt/pkg/storage/virtiofs"
	"kubevirt.io/kubevirt/pkg/tpm"
	"kubevirt.io/kubevirt/pkg/util"
	virtconfig "kubevirt.io/kubevirt/pkg/virt-config"
	"kubevirt.io/kubevirt/pkg/virt-config/featuregate"
	"kubevirt.io/kubevirt/pkg/vmitrait"
)

type stackRenderResult struct {
	compute                       k8sv1.Container
	sidecars                      []k8sv1.Container
	devices                       []k8sv1.ResourceName
	overhead                      resource.Quantity
	nodeSelector                  map[string]string
	volumes                       stackVolumeLayout
	terminationGracePeriodSeconds int64
}

type stackVolumeLayout struct {
	volumes []k8sv1.Volume
	mounts  []k8sv1.VolumeMount
}

func (t *TemplateService) renderStack(vmi *v1.VirtualMachineInstance, role launcherPodRole, migration MigrationContext, hookSidecarCount int) (stackRenderResult, error) {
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
		migrationSelectors, err := renderInTreeMigrationCPUSelectors(vmi, migration)
		if err != nil {
			return stackRenderResult{}, err
		}
		for key, value := range migrationSelectors {
			selectors.podNodeSelectors[key] = value
		}
	}

	const gracePeriodPaddingSeconds int64 = 15
	launcherGracePeriodSeconds := gracePeriodInSeconds(vmi) + gracePeriodPaddingSeconds

	return stackRenderResult{
		compute:                       t.renderInTreeCompute(vmi, role, launcherGracePeriodSeconds, hookSidecarCount, verbosity),
		sidecars:                      generateVirtioFSContainers(vmi, t.launcherImage, t.clusterConfig),
		devices:                       t.inTreeStackDevices(),
		overhead:                      calculateStackMemoryOverhead(t.clusterConfig, vmi, t.launcherHypervisorResources),
		nodeSelector:                  selectors.podNodeSelectors,
		volumes:                       renderInTreeVolumeLayout(vmi),
		terminationGracePeriodSeconds: launcherGracePeriodSeconds + gracePeriodPaddingSeconds,
	}, nil
}

func renderInTreeMigrationCPUSelectors(vmi *v1.VirtualMachineInstance, migration MigrationContext) (map[string]string, error) {
	selectors := make(map[string]string)
	if cpu := vmi.Spec.Domain.CPU; cpu == nil || cpu.Model != v1.CPUModeHostModel {
		return selectors, nil
	}

	if migration.Migration == nil {
		return nil, fmt.Errorf("migration context is required to render host-model CPU selectors")
	}

	if !migration.Migration.IsDecentralizedTarget() {
		for key, value := range migration.SourcePodNodeSelectors {
			if strings.Contains(key, v1.CPUFeatureLabel) || strings.Contains(key, v1.SupportedHostModelMigrationCPU) {
				selectors[key] = value
			}
		}
		if len(selectors) != 0 {
			return selectors, nil
		}
	}

	hostCPUModel, hostModelLabelValue := "", ""
	for key, value := range migration.SourceNodeLabels {
		if after, ok := strings.CutPrefix(key, v1.HostModelCPULabel); ok {
			hostCPUModel = after
			hostModelLabelValue = value
		}
		if after, ok := strings.CutPrefix(key, v1.HostModelRequiredFeaturesLabel); ok {
			selectors[v1.CPUFeatureLabel+after] = value
		}
	}
	if hostCPUModel == "" {
		return nil, fmt.Errorf("unable to locate host cpu model, does not contain label %q with information", v1.HostModelCPULabel)
	}

	hostModelSelector := v1.SupportedHostModelMigrationCPU + hostCPUModel
	selectors[hostModelSelector] = hostModelLabelValue
	if migration.Migration.IsDecentralizedTarget() {
		log.Log.V(3).Infof("cpu model label selector (%q) defined for migration target pod", hostModelSelector)
	} else {
		log.Log.Object(vmi).V(5).Infof("cpu model label selector (%q) defined for migration target pod", hostModelSelector)
	}
	return selectors, nil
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

func inTreeBackendStorageLayout(vmi *v1.VirtualMachineInstance) stackVolumeLayout {
	var layout stackVolumeLayout
	if !backendstorage.IsBackendStorageNeeded(vmi) {
		return layout
	}

	if vmitrait.IsNonRoot(vmi) {
		layout.volumes = append(layout.volumes,
			emptyDirVolume("private-libvirt"),
			emptyDirVolume("private-libvirt-qemu"))
		layout.mounts = append(layout.mounts, k8sv1.VolumeMount{
			Name:      "private-libvirt",
			MountPath: filepath.Join(util.VirtPrivateDir, "libvirt"),
		}, k8sv1.VolumeMount{
			Name:      "private-libvirt-qemu",
			MountPath: filepath.Join(util.VirtPrivateDir, "libvirt", "qemu"),
		})
	}

	if util.HasDeclarativeVMState(vmi) {
		layout.mounts = append(layout.mounts, k8sv1.VolumeMount{
			Name:      backendStorageVolumeName,
			ReadOnly:  false,
			MountPath: util.VMStatePVCMountPath,
		})
		return layout
	}

	if tpm.HasPersistentDevice(&vmi.Spec) {
		layout.mounts = append(layout.mounts, k8sv1.VolumeMount{
			Name:      backendStorageVolumeName,
			ReadOnly:  false,
			MountPath: util.PathForSwtpm(vmi),
			SubPath:   "swtpm",
		}, k8sv1.VolumeMount{
			Name:      backendStorageVolumeName,
			ReadOnly:  false,
			MountPath: util.PathForSwtpmLocalca(vmi),
			SubPath:   "swtpm-localca",
		})
	}
	if backendstorage.HasPersistentEFI(&vmi.Spec) {
		layout.mounts = append(layout.mounts, k8sv1.VolumeMount{
			Name:      backendStorageVolumeName,
			ReadOnly:  false,
			MountPath: util.PathForNVram(vmi),
			SubPath:   "nvram",
		})
	}

	layout.mounts = append(layout.mounts, k8sv1.VolumeMount{
		Name:      backendStorageVolumeName,
		ReadOnly:  false,
		MountPath: cbt.PathForCBT(vmi),
		SubPath:   cbt.CBTDirName,
	})
	if cbt.HasCBTStateEnabled(vmi.Status.ChangedBlockTracking) {
		layout.mounts = append(layout.mounts, k8sv1.VolumeMount{
			Name:      backendStorageVolumeName,
			ReadOnly:  false,
			MountPath: cbt.PathForBackupNBD(vmi),
			SubPath:   cbt.BackupNBDSubPath,
		})
	}
	return layout
}

func inTreeHugepagesLayout() stackVolumeLayout {
	const hugepagesBasePath = "/dev/hugepages"
	return stackVolumeLayout{
		volumes: []k8sv1.Volume{{
			Name: "hugetblfs-dir",
			EmptyDir: &k8sv1.EmptyDirVolumeSource{
				Medium: k8sv1.StorageMediumHugePages,
			},
		}},
		mounts: []k8sv1.VolumeMount{mountPath("hugetblfs-dir", filepath.Join(hugepagesBasePath, "libvirt/qemu"))},
	}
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
