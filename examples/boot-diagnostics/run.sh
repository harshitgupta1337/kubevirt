#!/usr/bin/env bash
set -euo pipefail

log() { echo "[$(date -u +%FT%TZ)] $*"; }
die() { log "ERROR: $*" >&2; exit 1; }

proxy_pid=""
cleanup() {
  if [[ -n "$proxy_pid" ]]; then
    kill "$proxy_pid" 2>/dev/null || true
    wait "$proxy_pid" 2>/dev/null || true
  fi
}
trap cleanup EXIT
trap 'exit 143' TERM
trap 'exit 130' INT

: "${VMI_NAME:?VMI_NAME must be set}"
: "${VMI_NAMESPACE:?VMI_NAMESPACE must be set}"
mkdir -p /work
rm -f /work/exit-code

log "Installing tools"
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends curl ca-certificates jq python3 python3-venv
python3 -m venv /opt/vnc-venv
/opt/vnc-venv/bin/python -m pip install --upgrade pip
/opt/vnc-venv/bin/python -m pip install vncdotool

arch="$(dpkg --print-architecture)"
case "$arch" in
  amd64|arm64) ;;
  *) die "Unsupported architecture: $arch" ;;
esac
version="${VIRTCTL_VERSION:-}"
if [[ -z "$version" ]]; then
  log "Resolving the latest stable KubeVirt release"
  version="$(curl --fail --silent --show-error --location \
    --connect-timeout 10 --max-time 60 --retry 2 \
    https://api.github.com/repos/kubevirt/kubevirt/releases/latest \
    | jq -er '.tag_name | select(type == "string" and startswith("v"))')"
fi
log "Installing virtctl $version for $arch"
curl --fail --silent --show-error --location \
  --connect-timeout 10 --max-time 180 --retry 2 \
  "https://github.com/kubevirt/kubevirt/releases/download/${version}/virtctl-${version}-linux-${arch}" \
  --output /usr/local/bin/virtctl
chmod +x /usr/local/bin/virtctl
printf '%s\n' "$version" > /work/virtctl-version

log "Creating kubeconfig using the pod's ServiceAccount"
cat > "$KUBECONFIG" <<'EOF'
apiVersion: v1
kind: Config
clusters:
  - name: in-cluster
    cluster:
      server: https://kubernetes.default.svc
      certificate-authority: /var/run/secrets/kubernetes.io/serviceaccount/ca.crt
users:
  - name: service-account
    user:
      tokenFile: /var/run/secrets/kubernetes.io/serviceaccount/token
contexts:
  - name: in-cluster
    context:
      cluster: in-cluster
      user: service-account
current-context: in-cluster
EOF
chmod 600 "$KUBECONFIG"

log "Starting VNC proxy for ${VMI_NAMESPACE}/${VMI_NAME}"
: > /work/proxy.json
: > /work/proxy.log
virtctl vnc "$VMI_NAME" --namespace "$VMI_NAMESPACE" \
  --address=127.0.0.1 --port=5900 --proxy-only \
  > /work/proxy.json 2> /work/proxy.log &
proxy_pid=$!

# virtctl accepts one VNC client; a TCP readiness probe would consume it.
deadline=$((SECONDS + 30))
ready=false
while (( SECONDS < deadline )); do
  if ! kill -0 "$proxy_pid" 2>/dev/null; then
    cat /work/proxy.log >&2
    die "virtctl exited before the proxy was ready"
  fi
  if jq -se 'length == 1 and .[0].port == 5900' /work/proxy.json >/dev/null 2>&1; then
    ready=true
    break
  fi
  sleep 0.25
done
if [[ "$ready" != true ]]; then
  cat /work/proxy.log >&2
  die "VNC proxy did not become ready within 30 seconds"
fi

log "Capturing screenshot"
if ! bash /scripts/vnc-screenshot.sh 5900 /work/screenshot.png "$SCREENSHOT_TIMEOUT_SECONDS"; then
  cat /work/proxy.log >&2
  die "Screenshot capture failed"
fi
log "Screenshot ready at /work/screenshot.png"
