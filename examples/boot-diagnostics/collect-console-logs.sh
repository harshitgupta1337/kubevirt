#!/usr/bin/env bash
set -euo pipefail

log() { echo "[$(date -u +%FT%TZ)] $*"; }
die() { log "ERROR: $*" >&2; exit 1; }

: "${VMI_NAME:?VMI_NAME must be set}"
: "${VMI_NAMESPACE:?VMI_NAMESPACE must be set}"
service_account=/var/run/secrets/kubernetes.io/serviceaccount
api=https://kubernetes.default.svc
api_get() {
  curl --fail --silent --show-error --location \
    --connect-timeout 10 --max-time 60 --retry 2 \
    --cacert "$service_account/ca.crt" \
    --header "Authorization: Bearer $(cat "$service_account/token")" "$@"
}

namespace="$(jq -nr --arg value "$VMI_NAMESPACE" '$value | @uri')"
name="$(jq -nr --arg value "$VMI_NAME" '$value | @uri')"
log "Finding virt-launcher for ${VMI_NAMESPACE}/${VMI_NAME}"
vmi="$(api_get "$api/apis/kubevirt.io/v1/namespaces/$namespace/virtualmachineinstances/$name")"
uid="$(jq -er '.metadata.uid | select(type == "string" and length > 0)' <<< "$vmi")"
node="$(jq -er '.status.nodeName | select(type == "string" and length > 0)' <<< "$vmi")"
selector="$(jq -nr --arg value "kubevirt.io=virt-launcher,kubevirt.io/created-by=$uid" '$value | @uri')"
pods="$(api_get "$api/api/v1/namespaces/$namespace/pods?labelSelector=$selector")"
candidates="$(jq -c --arg node "$node" '[.items[] | select(
  .status.phase == "Running" and .spec.nodeName == $node and .metadata.deletionTimestamp == null
)]' <<< "$pods")"
count="$(jq 'length' <<< "$candidates")"
[[ "$count" == 1 ]] || die "Expected one running virt-launcher on VMI node $node; found $count"
launcher="$(jq -r '.[0].metadata.name' <<< "$candidates")"
if ! jq -e '.[0].spec | ((.containers // []) + (.initContainers // [])) |
  any(.name == "guest-console-log")' <<< "$candidates" >/dev/null; then
  die "virt-launcher $launcher has no guest-console-log container; enable serial console logging on the VMI"
fi
launcher_path="$(jq -nr --arg value "$launcher" '$value | @uri')"

temporary="$(mktemp /work/.guest-console-log.XXXXXX)"
trap 'rm -f -- "$temporary"' EXIT
log "Collecting guest-console-log from $launcher"
api_get "$api/api/v1/namespaces/$namespace/pods/$launcher_path/log?container=guest-console-log" \
  --output "$temporary"
mv -- "$temporary" /work/guest-console.log
log "Guest console logs ready at /work/guest-console.log"
