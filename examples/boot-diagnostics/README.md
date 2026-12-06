# VNC screenshot and guest console log pod

This boot diagnostics prototype runs once in an Ubuntu 22.04 pod, then sleeps
indefinitely for debugging, including when setup or collection fails. It captures
a VNC screenshot and the corresponding virt-launcher pod's `guest-console-log`
container logs. It does not upload to Azure.

It installs `virtctl` from the latest stable GitHub release and `vncdotool` in a
virtual environment. It builds a kubeconfig referencing the pod's mounted
ServiceAccount token and CA, starts a localhost-only VNC proxy, and captures a PNG
with the [screenshot script](vnc-screenshot.sh).
All scripts are mounted read-only from ConfigMaps at `/scripts`; the Pod manifest
contains no inline scripts. No external kubeconfig or screenshot subresource is
needed.

## Deploy

Run from the repository root. In
[the manifest](vnc-screenshot-pod.yaml), set `VMI_NAME` to a running VMI with VNC
enabled. The example uses `cloudbuild00` in `default`. For another namespace,
change **all** `namespace: default` values, including the RoleBinding subject,
and use that namespace in the commands below. `VMI_NAMESPACE` automatically
matches the pod namespace.

```bash
bash examples/boot-diagnostics/install-configmaps.sh default
kubectl apply -f examples/boot-diagnostics/vnc-screenshot-pod.yaml
kubectl -n default logs -f boot-diag
```

The [installer](install-configmaps.sh) creates or updates three ConfigMaps using
the current `kubectl` context. Its optional argument is the namespace (default:
`default`); use the same namespace as the Pod manifest. It resolves script paths
relative to itself, so it can also be invoked from outside the repository root.
It only installs ConfigMaps; it does not create the namespace or start the Pod.

- `boot-diag-bootstrap`: [setup and screenshot capture](run.sh) and
  [collector orchestration](collector.sh).
- `boot-diag-screenshot`: the [VNC screenshot script](vnc-screenshot.sh).
- `boot-diag-console-logs`: [guest console log collection](collect-console-logs.sh).

After editing scripts, rerun the installer and recreate the Pod to repeat the
automatic collection with the updated scripts.

Wait for `Screenshot and console log collection succeeded`, then:

```bash
kubectl -n default cp boot-diag:/work/screenshot.png ./cloudbuild00.png
kubectl -n default cp boot-diag:/work/guest-console.log ./cloudbuild00-console.log
kubectl -n default exec -it boot-diag -- bash
```

`/work/exit-code` is written after the run: `0` means success; any other value
means at least one collection failed. Pod `Running`/`Ready` alone does not mean
collection succeeded. Log collection is attempted even if screenshot capture
fails; either artifact may be available when the other collection fails.
`/work/proxy.log` contains proxy errors, `/work/proxy.json` contains its listener
announcement, and `/work/virtctl-version` records the installed version.

The proxy is stopped after capture. To retry from a debug shell, run:

```bash
bash /scripts/run.sh
bash /scripts/collect-console-logs.sh
```

The first command repeats setup and screenshot capture; the second refreshes the
console log snapshot. Check each exit status and logs; `/work/exit-code`
records only the initial automatic run. A failed recapture preserves any existing
PNG, so file existence alone does not establish that a retry succeeded.
Failed log collection likewise preserves any existing console log file.

Console logs are a non-following snapshot of the container's currently available
logs, not a complete boot history or logs from previous container instances.
Discovery uses the VMI UID and current node to avoid selecting another VMI or
the migration target. Missing or ambiguous launcher pods, a missing
`guest-console-log` container, and API errors fail collection explicitly.

## Requirements and limitations

- The namespace must exist. The account applying the manifest needs permission
  to create the included ServiceAccount, Role, RoleBinding, and Pod. The account
  running the installer needs permission to create and update ConfigMaps.
- The pod needs egress to Ubuntu package repositories, PyPI and its download
  hosts, GitHub's API and release download hosts, and the Kubernetes API.
- Runtime installation runs as root; this debug prototype is not suitable for a
  namespace enforcing restricted Pod Security.
- Latest `virtctl` may not match your cluster. Set `VIRTCTL_VERSION` to the
  cluster's KubeVirt version if compatibility problems arise.
- VNC collection may interrupt another VNC viewer connected to the same VMI.
- The VMI must have serial console logging enabled and a `guest-console-log`
  container. The included Role allows listing pods and reading pod logs in the
  namespace; Kubernetes RBAC cannot restrict those operations by VMI label.
- `/work` is an `emptyDir`: files survive while the pod exists, but are lost when
  it is deleted. Copy the PNG and console logs before cleanup.
- The proxy accepts one VNC client. Readiness uses its JSON listener announcement,
  not a TCP connection that would consume that session.

## Cleanup

```bash
kubectl delete -f examples/boot-diagnostics/vnc-screenshot-pod.yaml
kubectl -n default delete configmap boot-diag-bootstrap boot-diag-screenshot boot-diag-console-logs
```
