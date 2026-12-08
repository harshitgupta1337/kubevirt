package services

import (
	"fmt"
	"strconv"
	"strings"

	k8sv1 "k8s.io/api/core/v1"
	v1 "kubevirt.io/api/core/v1"
	"kubevirt.io/client-go/log"

	"kubevirt.io/kubevirt/pkg/storage/virtiofs"
	"kubevirt.io/kubevirt/pkg/util"
	virtconfig "kubevirt.io/kubevirt/pkg/virt-config"
	"kubevirt.io/kubevirt/pkg/virt-config/featuregate"
	"kubevirt.io/kubevirt/pkg/vmitrait"
)

type inTreeSidecarRenderResult struct {
	containers    []k8sv1.Container
	volumes       []k8sv1.Volume
	computeMounts []k8sv1.VolumeMount
}

func (t *TemplateService) renderInTreeSidecars(vmi *v1.VirtualMachineInstance) inTreeSidecarRenderResult {
	result := inTreeSidecarRenderResult{
		containers: generateVirtioFSContainers(vmi, t.launcherImage, t.clusterConfig),
	}
	if vmitrait.IsVMIVirtiofsEnabled(vmi) {
		result.volumes = []k8sv1.Volume{emptyDirVolume(virtiofs.VirtioFSContainers)}
		result.computeMounts = []k8sv1.VolumeMount{
			mountPath(virtiofs.VirtioFSContainers, virtiofs.VirtioFSContainersMountBaseDir),
		}
	}
	return result
}

func (t *TemplateService) renderInTreeCompute(vmi *v1.VirtualMachineInstance, role launcherPodRole, gracePeriodSeconds int64, hookSidecarCount int) (k8sv1.Container, uint, error) {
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

	virtLauncherLogVerbosity := t.clusterConfig.GetVirtLauncherVerbosity()
	if verbosity, isSet := vmi.Labels[logVerbosity]; isSet || virtLauncherLogVerbosity != virtconfig.DefaultVirtLauncherLogVerbosity {
		verbosityStr := fmt.Sprint(virtLauncherLogVerbosity)
		if isSet {
			verbosityStr = verbosity
			verbosityInt, err := strconv.Atoi(verbosity)
			if err != nil {
				return k8sv1.Container{}, 0, fmt.Errorf("verbosity %s cannot cast to int: %v", verbosity, err)
			}
			virtLauncherLogVerbosity = uint(verbosityInt)
		}
		compute.Env = append(compute.Env, k8sv1.EnvVar{Name: util.ENV_VAR_VIRT_LAUNCHER_LOG_VERBOSITY, Value: verbosityStr})
	}
	if labelValue, ok := vmi.Labels[debugLogs]; (ok && strings.EqualFold(labelValue, "true")) || virtLauncherLogVerbosity > util.EXT_LOG_VERBOSITY_THRESHOLD {
		compute.Env = append(compute.Env, k8sv1.EnvVar{Name: util.ENV_VAR_LIBVIRT_DEBUG_LOGS, Value: "1"})
	}
	if labelValue, ok := vmi.Labels[virtiofsDebugLogs]; (ok && strings.EqualFold(labelValue, "true")) || virtLauncherLogVerbosity > util.EXT_LOG_VERBOSITY_THRESHOLD {
		compute.Env = append(compute.Env, k8sv1.EnvVar{Name: envVarVirtiofsDebugLogs, Value: "1"})
	}
	return compute, virtLauncherLogVerbosity, nil
}
