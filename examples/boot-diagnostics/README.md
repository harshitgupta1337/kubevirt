# VNC screenshot pod

This screenshot-only prototype runs once in an Ubuntu 22.04 pod, then sleeps
indefinitely for debugging, including when setup or capture fails. It does not
collect serial logs or upload to Azure.

It installs `virtctl` from the latest stable GitHub release and `vncdotool` in a
virtual environment. It builds a kubeconfig referencing the pod's mounted
ServiceAccount token and CA, starts a localhost-only VNC proxy, and captures a PNG
with the existing [screenshot script](../../hack/vnc-screenshot.sh). No external
kubeconfig or screenshot subresource is needed.

## Deploy

Run from the repository root. In
[the manifest](vnc-screenshot-pod.yaml), set `VMI_NAME` to a running VMI with VNC
enabled. The example uses `cloudbuild00` in `default`. For another namespace,
change **all** `namespace: default` values, including the RoleBinding subject,
and use that namespace in the commands below. `VMI_NAMESPACE` automatically
matches the pod namespace.

```bash
kubectl -n default create configmap boot-diag-screenshot \
  --from-file=vnc-screenshot.sh=hack/vnc-screenshot.sh \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f examples/boot-diagnostics/vnc-screenshot-pod.yaml
kubectl -n default logs -f boot-diag
```

Wait for `Screenshot ready at /work/screenshot.png`, then:

```bash
kubectl -n default cp boot-diag:/work/screenshot.png ./cloudbuild00.png
kubectl -n default exec -it boot-diag -- bash
```

`/work/exit-code` is written after the run: `0` means success; any other value
means failure. Pod `Running`/`Ready` alone does not mean capture succeeded.
`/work/proxy.log` contains proxy errors, `/work/proxy.json` contains its listener
announcement, and `/work/virtctl-version` records the installed version.

The proxy is stopped after capture. To retry from a debug shell, run:

```bash
bash /scripts/run.sh
```

This repeats setup and capture. Check its exit status and logs; `/work/exit-code`
records only the initial automatic run. A failed recapture preserves any existing
PNG, so file existence alone does not establish that a retry succeeded.

## Requirements and limitations

- The namespace must exist. The account applying the manifest needs permission
  to create the included ServiceAccount, Role, RoleBinding, ConfigMaps, and Pod.
- The pod needs egress to Ubuntu package repositories, PyPI and its download
  hosts, GitHub's API and release download hosts, and the Kubernetes API.
- Runtime installation runs as root; this debug prototype is not suitable for a
  namespace enforcing restricted Pod Security.
- Latest `virtctl` may not match your cluster. Set `VIRTCTL_VERSION` to the
  cluster's KubeVirt version if compatibility problems arise.
- VNC collection may interrupt another VNC viewer connected to the same VMI.
- `/work` is an `emptyDir`: files survive while the pod exists, but are lost when
  it is deleted. Copy the PNG before cleanup.
- The proxy accepts one VNC client. Readiness uses its JSON listener announcement,
  not a TCP connection that would consume that session.

## Cleanup

```bash
kubectl delete -f examples/boot-diagnostics/vnc-screenshot-pod.yaml
kubectl -n default delete configmap boot-diag-screenshot
```
