#!/usr/bin/env bash
#
# This file is part of the KubeVirt project
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.
#
# Copyright The KubeVirt Authors.
#

set -euo pipefail

usage() {
    cat <<'EOF'
Usage: bash examples/boot-diagnostics/vnc-screenshot.sh PORT [OUTPUT.png] [TIMEOUT_SECONDS]

Capture a PNG from a localhost VNC proxy. Defaults: screenshot.png, 30 seconds.
The proxy must already be running; no keyboard or mouse events are sent.

Install the VNC client in a virtual environment:
    python3 -m venv "$HOME/.venvs/vnc-screenshot"
    source "$HOME/.venvs/vnc-screenshot/bin/activate"
    python -m pip install --upgrade pip
    python -m pip install vncdotool

In another terminal, start the proxy (keep it running):
    virtctl vnc cloudbuild00 --address=127.0.0.1 --port=5900 --proxy-only

Then capture:
    bash examples/boot-diagnostics/vnc-screenshot.sh 5900 cloudbuild00.png
EOF
}

die() {
    echo "ERROR: $*" >&2
    exit 1
}

if [[ "${1:-}" == "--help" || "${1:-}" == "-h" ]]; then
    usage
    exit 0
fi
if (( $# < 1 || $# > 3 )); then
    usage >&2
    exit 2
fi

port="$1"
output="${2:-screenshot.png}"
timeout_seconds="${3:-30}"

[[ "$port" =~ ^[0-9]{1,5}$ ]] || die "PORT must be an integer between 1 and 65535"
(( 10#$port >= 1 && 10#$port <= 65535 )) || die "PORT must be between 1 and 65535"
[[ "$timeout_seconds" =~ ^[0-9]{1,6}$ ]] || die "TIMEOUT_SECONDS must be a positive integer (at most six digits)"
(( 10#$timeout_seconds > 0 )) || die "TIMEOUT_SECONDS must be greater than zero"
[[ "$output" == *.png ]] || die "OUTPUT must have a .png extension"
[[ ! -d "$output" ]] || die "OUTPUT must be a file, not a directory"
command -v vncdotool >/dev/null 2>&1 || die "vncdotool is missing; see --help for installation instructions"

# Capture beside the destination so a failed run does not overwrite an existing image.
temporary="$(mktemp -- "$(dirname -- "$output")/.vnc-screenshot.XXXXXX.png")"
trap 'rm -f -- "$temporary"' EXIT

if vncdotool --server "127.0.0.1::$((10#$port))" \
    --timeout "$((10#$timeout_seconds))" capture "$temporary"; then
    [[ -s "$temporary" ]] || die "VNC capture produced an empty image"
    mv -- "$temporary" "$output"
    echo "Saved screenshot to $output"
else
    die "VNC capture failed; check the localhost proxy and timeout"
fi
