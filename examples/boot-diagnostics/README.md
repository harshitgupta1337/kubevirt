# VNC screenshot and guest console log pod

This boot diagnostics prototype runs once in an Ubuntu 22.04 pod, then sleeps
indefinitely for debugging, including when setup or collection fails. It captures
a VNC screenshot and the corresponding virt-launcher pod's `guest-console-log`
container logs, then uploads both artifacts to a private Azure Blob container
using a container SAS mounted from a Kubernetes Secret.

It installs `virtctl` from the latest stable GitHub release and `vncdotool` in a
virtual environment. It builds a kubeconfig referencing the pod's mounted
ServiceAccount token and CA, starts a localhost-only VNC proxy, and captures a PNG
with the [screenshot script](vnc-screenshot.sh).
All scripts are mounted read-only from ConfigMaps at `/scripts`; the Pod manifest
contains no inline scripts. No external kubeconfig or screenshot subresource is
needed. Uploads use `curl`; no Azure CLI or SDK is installed in the Pod.

## Azure setup

Use an existing general-purpose v2 storage account and a private container, or
create them using Azure CLI on your workstation (not inside the Pod). The example
below targets Azure public cloud. Replace the account name with a globally unique
3-24 character lowercase alphanumeric name:

```bash
az login
az account set --subscription '<subscription-id>'
RESOURCE_GROUP=boot-diagnostics
LOCATION=eastus
ACCOUNT='<unique-storage-account-name>'
CONTAINER=boot-diagnostics

az group create --name "$RESOURCE_GROUP" --location "$LOCATION"
az storage account create --name "$ACCOUNT" --resource-group "$RESOURCE_GROUP" \
  --location "$LOCATION" --kind StorageV2 --sku Standard_LRS \
  --https-only true --min-tls-version TLS1_2 --allow-blob-public-access false \
  --allow-shared-key-access false
```

Keep storage account key access disabled. The user delegation SAS used below is
authorized through Microsoft Entra ID and works when Shared Key access is
disabled. Account SAS and service SAS tokens signed with account keys do not;
use `--auth-mode login --as-user` when generating the token.

The identity generating the SAS needs **Storage Blob Data Contributor** at the
storage-account scope (not just Azure's management-plane Contributor role).
An administrator with role-assignment permission can grant it to your signed-in
user; allow time for RBAC propagation before creating the container:

```bash
ACCOUNT_ID="$(az storage account show --name "$ACCOUNT" \
  --resource-group "$RESOURCE_GROUP" --query id -o tsv)"
PRINCIPAL_ID="$(az ad signed-in-user show --query id -o tsv)"
az role assignment create --assignee-object-id "$PRINCIPAL_ID" \
  --assignee-principal-type User --role 'Storage Blob Data Contributor' \
  --scope "$ACCOUNT_ID"

az storage container create --account-name "$ACCOUNT" --name "$CONTAINER" \
  --auth-mode login --public-access off
```

Create a short-lived, HTTPS-only **user delegation container SAS**, granting only
create/write (`cw`), and install it as a Secret in the VMI/collector namespace.
No storage account key, read permission, or list permission is needed by the Pod.
The SAS grants create/write throughout this container, not just one VMI prefix;
use a dedicated diagnostics container.
Run this Bash block without shell tracing (`set -x`); it keeps the token out of
command arguments and terminal output:

```bash
(
  set -euo pipefail
  umask 077
  SAS_FILE="$(mktemp)"
  trap 'rm -f -- "$SAS_FILE"' EXIT
  az storage container generate-sas --account-name "$ACCOUNT" --name "$CONTAINER" \
    --auth-mode login --as-user --permissions cw --https-only \
    --expiry "$(date -u -d '+1 hour' +%Y-%m-%dT%H:%MZ)" -o tsv > "$SAS_FILE"
  kubectl -n default create secret generic boot-diag-azure \
    --from-file=sas-token="$SAS_FILE" --dry-run=client -o yaml | kubectl apply -f -
)
```

Use the same namespace as the Pod. Generate the SAS shortly before collecting;
repeat this step to rotate an expired token. User delegation SAS validity is at
most seven days; one hour is used here. Do not commit the Secret or token, print
signed URLs, or enable shell tracing in the uploader. Restrict access to
Kubernetes Secrets and enable encryption at rest for them.

The Pod needs DNS and outbound HTTPS access to
`<account>.blob.core.windows.net`. Storage firewall rules must permit the
cluster's egress IP, or configure a private endpoint with working cluster DNS and
routing. A SAS does not bypass storage firewall rules. Keep anonymous blob access
disabled. Artifacts may contain sensitive guest data; set retention/lifecycle
policies appropriate for your environment. No Azure resources are created by the
ConfigMap installer or the Pod.

## Deploy

Run from the repository root. In
[the manifest](vnc-screenshot-pod.yaml), set `VMI_NAME` to a running VMI with VNC
enabled, and set `AZURE_STORAGE_ACCOUNT` and `AZURE_STORAGE_CONTAINER` to the
account/container prepared above. Create the `boot-diag-azure` Secret first;
without it the Pod cannot start. The example uses `cloudbuild00` in `default`. For another namespace,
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

- `boot-diag-bootstrap`: [setup and screenshot capture](run.sh),
  [collector orchestration](collector.sh), and [Azure uploads](upload-artifacts.sh).
- `boot-diag-screenshot`: the [VNC screenshot script](vnc-screenshot.sh).
- `boot-diag-console-logs`: [guest console log collection](collect-console-logs.sh).

After editing scripts, rerun the installer and recreate the Pod to repeat the
automatic collection with the updated scripts.

Wait for `Screenshot and console log collection and upload succeeded`. The blobs
are stored under
`<container>/<namespace>/<vmi>/<UTC-timestamp>-<UUID>/screenshot.png` and
`guest-console.log`. Each upload invocation uses a new prefix; the unsigned
destination is recorded in `/work/upload-destination` and collector logs.
View/download the blobs using an identity with read permission, such as your
workstation's signed-in user; the Pod's SAS intentionally cannot read them.

To copy local artifacts or inspect the Pod:

```bash
kubectl -n default cp boot-diag:/work/screenshot.png ./cloudbuild00.png
kubectl -n default cp boot-diag:/work/guest-console.log ./cloudbuild00-console.log
kubectl -n default exec -it boot-diag -- bash
```

`/work/exit-code` is written after the run: `0` means success; any other value
means at least one collection or upload failed. Pod `Running`/`Ready` alone does
not mean success. Log collection is attempted even if screenshot capture fails,
and upload is attempted for each existing artifact even when the other is
missing or fails to upload. Local artifacts remain available after upload failure.
An empty console log is valid and is uploaded.
`/work/proxy.log` contains proxy errors, `/work/proxy.json` contains its listener
announcement, and `/work/virtctl-version` records the installed version.

The proxy is stopped after capture. To retry from a debug shell, run:

```bash
bash /scripts/run.sh
bash /scripts/collect-console-logs.sh
bash /scripts/upload-artifacts.sh
```

The first command repeats setup and screenshot capture; the second refreshes the
console log snapshot. The third uploads existing artifacts to a fresh blob prefix.
Check each exit status and logs; `/work/exit-code`
records only the initial automatic run. A failed recapture preserves any existing
PNG, so file existence alone does not establish that a retry succeeded.
Failed log collection likewise preserves any existing console log file.
Consequently, a manual upload after a failed recollection can upload an older
artifact; verify both collection commands succeeded before uploading a retry.

Console logs are a non-following snapshot of the container's currently available
logs, not a complete boot history or logs from previous container instances.
Discovery uses the VMI UID and current node to avoid selecting another VMI or
the migration target. Missing or ambiguous launcher pods, a missing
`guest-console-log` container, and API errors fail collection explicitly.

## Requirements and limitations

- The namespace must exist. The account applying the manifest needs permission
  to create the included ServiceAccount, Role, RoleBinding, and Pod. The account
  running the installer needs permission to create and update ConfigMaps.
  Provisioning the SAS Secret also requires Secret create/update permissions.
- The pod needs egress to Ubuntu package repositories, PyPI and its download
  hosts, GitHub's API and release download hosts, the Kubernetes API, and the
  Azure Blob endpoint.
- Runtime installation runs as root; this debug prototype is not suitable for a
  namespace enforcing restricted Pod Security.
- Latest `virtctl` may not match your cluster. Set `VIRTCTL_VERSION` to the
  cluster's KubeVirt version if compatibility problems arise.
- VNC collection may interrupt another VNC viewer connected to the same VMI.
- The VMI must have serial console logging enabled and a `guest-console-log`
  container. The included Role allows listing pods and reading pod logs in the
  namespace; Kubernetes RBAC cannot restrict those operations by VMI label.
- `/work` is an `emptyDir`: files survive while the pod exists, but are lost when
  it is deleted. Confirm the uploads succeeded or copy the artifacts before cleanup.
- The proxy accepts one VNC client. Readiness uses its JSON listener announcement,
  not a TCP connection that would consume that session.

## Cleanup

```bash
kubectl delete -f examples/boot-diagnostics/vnc-screenshot-pod.yaml
kubectl -n default delete configmap boot-diag-bootstrap boot-diag-screenshot boot-diag-console-logs
kubectl -n default delete secret boot-diag-azure
```

This does not delete uploaded blobs or Azure resources. Delete them separately
when no longer needed. Deleting the Kubernetes Secret does not revoke the SAS;
it remains valid until expiry or Azure-side revocation.

References: [user delegation SAS with Azure CLI](https://learn.microsoft.com/azure/storage/blobs/storage-blob-user-delegation-sas-create-cli)
and [Put Blob REST API](https://learn.microsoft.com/rest/api/storageservices/put-blob).
