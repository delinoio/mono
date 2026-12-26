#!/usr/bin/env bash
# SPDX-License-Identifier: FSL-1.1-ALv2
# Build the setup executable from the same release bytes as the updater.
set -euo pipefail
release="$1"
output="$2"
version="$3"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1
mkdir -p "$output"
dir=cmds/ownsand-agent/packaging/windows
overlay="$(mktemp)"
trap 'rm -f "$overlay"' EXIT
for arch in amd64 arm64; do
  jq -n --arg source "$PWD/$dir" --arg release "$release" --arg arch "$arch" --arg license "$PWD/cmds/ownsand-agent/LICENSE" \
    '{Replace: {
      ($source + "/agent.exe"): ($release + "/ownsand-agent-windows-" + $arch + ".exe"),
      ($source + "/LICENSE"): $license,
      ($source + "/GO-LICENSE"): ($release + "/GO-LICENSE"),
      ($source + "/THIRD-PARTY-LICENSES.txt"): ($release + "/THIRD-PARTY-LICENSES.txt")
    }}' > "$overlay"
  GOOS=windows GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -buildvcs=false -tags ownsand_setup \
    -overlay "$overlay" -ldflags "-s -w -H=windowsgui -X github.com/delinoio/mono/cmds/ownsand-agent/internal/version.Version=$version" \
    -o "$output/ownsand-agent-windows-$arch-setup.exe" "./$dir"
done
