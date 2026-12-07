#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "Usage: bash examples/boot-diagnostics/install-configmaps.sh [NAMESPACE]"
  echo "Create or update the script ConfigMaps in an existing namespace (default: default)."
}

if [[ "${1:-}" == "--help" || "${1:-}" == "-h" ]]; then
  usage
  exit 0
fi
if (( $# > 1 )) || [[ "${1-default}" == "" ]]; then
  usage >&2
  exit 2
fi
command -v kubectl >/dev/null 2>&1 || { echo "ERROR: kubectl is required" >&2; exit 1; }
trap 'echo "ERROR: ConfigMap installation failed at line $LINENO; check kubectl output above." >&2' ERR

namespace="${1:-default}"
script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"

kubectl -n "$namespace" create configmap boot-diag-bootstrap \
  --from-file=run.sh="$script_dir/run.sh" \
  --from-file=collector.sh="$script_dir/collector.sh" \
  --from-file=upload-artifacts.sh="$script_dir/upload-artifacts.sh" \
  --dry-run=client -o yaml | kubectl -n "$namespace" apply -f -
kubectl -n "$namespace" create configmap boot-diag-screenshot \
  --from-file=vnc-screenshot.sh="$script_dir/vnc-screenshot.sh" \
  --dry-run=client -o yaml | kubectl -n "$namespace" apply -f -
kubectl -n "$namespace" create configmap boot-diag-console-logs \
  --from-file=collect-console-logs.sh="$script_dir/collect-console-logs.sh" \
  --dry-run=client -o yaml | kubectl -n "$namespace" apply -f -

echo "Script ConfigMaps installed in namespace $namespace. Apply vnc-screenshot-pod.yaml next."
