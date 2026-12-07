#!/usr/bin/env bash
set -euo pipefail

log() { echo "[$(date -u +%FT%TZ)] $*"; }
die() { log "ERROR: $*" >&2; exit 1; }

: "${AZURE_STORAGE_ACCOUNT:?AZURE_STORAGE_ACCOUNT must be set}"
: "${AZURE_STORAGE_CONTAINER:?AZURE_STORAGE_CONTAINER must be set}"
: "${VMI_NAMESPACE:?VMI_NAMESPACE must be set}"
: "${VMI_NAME:?VMI_NAME must be set}"
[[ "$AZURE_STORAGE_ACCOUNT" =~ ^[a-z0-9]{3,24}$ ]] || die "Invalid Azure storage account name"
[[ "$AZURE_STORAGE_CONTAINER" =~ ^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$ ]] || die "Invalid Azure container name"
[[ "$VMI_NAMESPACE" =~ ^[a-z0-9][a-z0-9.-]*$ && "$VMI_NAME" =~ ^[a-z0-9][a-z0-9.-]*$ ]] ||
  die "Invalid VMI namespace or name"
command -v curl >/dev/null 2>&1 || die "curl is required; check tool installation logs"

sas_file=/var/run/secrets/azure-blob/sas-token
[[ -r "$sas_file" ]] || die "Azure SAS Secret file is missing or unreadable"
sas="$(cat "$sas_file")"
sas="${sas#\?}"
sas_pattern='^[a-zA-Z0-9%&=+_.~:/-]+$'
[[ "$sas" =~ $sas_pattern && "$sas" == *"sig="* ]] || die "Invalid Azure SAS token"

run_id="$(date -u +%Y%m%dT%H%M%SZ)-$(cat /proc/sys/kernel/random/uuid)"
destination="https://${AZURE_STORAGE_ACCOUNT}.blob.core.windows.net/${AZURE_STORAGE_CONTAINER}/${VMI_NAMESPACE}/${VMI_NAME}/${run_id}"
printf '%s\n' "$destination" > /work/upload-destination
log "Uploading artifacts to $destination"

result=0
for artifact in screenshot.png guest-console.log; do
  if [[ ! -f "/work/$artifact" ]]; then
    log "ERROR: /work/$artifact is missing; skipping upload" >&2
    result=1
    continue
  fi
  case "$artifact" in
    screenshot.png) content_type=image/png ;;
    guest-console.log) content_type='text/plain; charset=utf-8' ;;
  esac

  # Feed the signed URL through stdin, not the process arguments or logs.
  if status="$(printf 'url = "%s/%s?%s"\n' "$destination" "$artifact" "$sas" |
    curl --config - --silent --proto '=https' \
      --connect-timeout 10 --max-time 180 --retry 2 \
      --request PUT --upload-file "/work/$artifact" \
      --header "x-ms-blob-type: BlockBlob" \
      --header "x-ms-version: 2021-12-02" \
      --header "Content-Type: $content_type" \
      --output /dev/null --write-out '%{http_code}')"; then
    if [[ "$status" == 201 ]]; then
      log "Uploaded $artifact"
    else
      log "ERROR: uploading $artifact returned HTTP $status; check SAS expiry, permissions, and storage networking" >&2
      result=1
    fi
  else
    log "ERROR: uploading $artifact failed before completion; check network connectivity and TLS" >&2
    result=1
  fi
done
exit "$result"
