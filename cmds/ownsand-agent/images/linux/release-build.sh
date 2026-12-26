#!/usr/bin/env bash
# SPDX-License-Identifier: FSL-1.1-ALv2
#
# Run at the checkout root on an Ubuntu runner of the guest architecture.
# The output directory must be new and outside the checkout.
set -euo pipefail
arch="${1:?guest architecture required}"
out="${2:?output path required}"
[[ "$arch" == amd64 || "$arch" == arm64 ]]
[[ "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" == "linux/$arch" ]]
mkdir -- "$out"
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT
here=cmds/ownsand-agent/images/linux
export OWNSAND_KERNEL_CACHE="$work/source/kernel"
mkdir -p "$work"/{input/licenses/ownsand-guest,source/kernel,guest}
"$here/build-kernel.sh" "$arch" "$work/vmlinux"
gzip -nc "$work/vmlinux" >"$out/vmlinux.gz"
cp "$work/vmlinux.config" "$OWNSAND_KERNEL_CACHE/"
cp -a "$here" "$work/source/build-scripts"

scripts/sandflow/build-sje.sh "$arch" "$work/sje"
install -m 0755 "$work/sje/sje" "$work/input/sje"
cp -a "$work/sje/licenses" "$work/input/licenses/sje"
cp "$work/sje/source.tar" "$work/source/sje.tar"
cp scripts/sandflow/{build-sje.sh,sje-notices.py} "$work/source/"

export CGO_ENABLED=0 GOARCH="$arch" GOOS=linux
go build -trimpath -mod=readonly -buildvcs=false -o "$work/input/ownsand-guest" ./cmds/ownsand-guest
cp cmds/ownsand-guest/LICENSE "$work/input/licenses/ownsand-guest/"
cp "$(go env GOROOT)/LICENSE" "$work/input/licenses/ownsand-guest/GO-LICENSE"
# The existing notice generator discovers the amd64 dependency graph.
# Verify that it covers this target too before reusing its license bundle.
for target in amd64 "$arch"; do
  GOARCH="$target" go list -mod=readonly -deps -buildvcs=false \
    -f '{{with .Module}}{{if not .Main}}{{$.Dir}}{{end}}{{end}}' ./cmds/ownsand-guest |
    sort -u >"$work/$target.deps"
done
diff -u "$work/amd64.deps" "$work/$arch.deps"
scripts/ci/server-notices.sh ownsand-guest ./cmds/ownsand-guest \
  "$work/input/licenses/ownsand-guest/THIRD-PARTY-LICENSES.txt"
cp -a "$work/input/licenses" "$work/source/"
docker run --rm --platform "linux/$arch" \
  --mount "type=bind,src=$work/input,dst=/input,readonly" \
  --mount "type=bind,src=$work/guest,dst=/out" \
  --mount "type=bind,src=$PWD/$here,dst=/scripts,readonly" \
  debian:trixie-20261104 bash /scripts/release-userland.sh
gzip -nc "$work/guest/rootfs.ext4" >"$out/rootfs.ext4.gz"
tar -cf "$out/sources.tar" -C "$work/source" . -C "$work/guest" debian
