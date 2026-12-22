#!/usr/bin/env bash
# SPDX-License-Identifier: FSL-1.1-ALv2
#
# Builds the development Linux base image of one guest architecture with
# Docker: the guest kernel (build-kernel.sh) and the root file system
# (build-rootfs.sh, run in a container of the guest architecture with a
# static BusyBox and e2fsprogs). It needs Go and Docker and runs on Linux and
# macOS hosts; a container of the other architecture needs emulation (Docker
# Desktop provides it).
#
# The output directory gets `vmlinux`, `vmlinux.config`, and `rootfs.ext4`.
#
# Usage: build-image.sh <amd64|arm64> <output-dir> [rootfs-size-mib]
set -euo pipefail

if [ "$#" -lt 2 ] || [ "$#" -gt 3 ]; then
  echo "usage: $0 <amd64|arm64> <output-dir> [rootfs-size-mib]" >&2
  exit 2
fi
arch="$1"
out_dir="$2"
size_mib="${3:-256}"
case "$arch" in
  amd64 | arm64) ;;
  *)
    echo "unknown architecture: $arch" >&2
    exit 2
    ;;
esac
here="$(CDPATH= cd "$(dirname "$0")" && pwd)"
# The marker stops command substitution from stripping the trailing newlines of a checkout name.
repo="$(cd "$here/../../../.." && pwd && printf '.')"
repo="${repo%$'\n.'}"
image="debian:trixie-20261104"
# Qualify relative paths so a leading dash is part of the directory name.
case "$out_dir" in
  /* | "") ;;
  *) out_dir="./$out_dir" ;;
esac
mkdir -p -- "$out_dir"
# The marker stops command substitution from stripping newlines in the path.
out_dir="$(CDPATH= cd -P -- "$out_dir" && pwd -P && printf '.')"
out_dir="${out_dir%$'\n.'}"

# Keep staging on the destination file system so publication uses renames.
# Docker Desktop already needs access to the output directory.
stage=
outputs=(vmlinux vmlinux.config rootfs.ext4)
# Share the final-directory lock with build-kernel.sh. The nested kernel build
# publishes into its own private destination inside the image stage.
publish_lock="$out_dir/.ownsand-kernel-publish.lock"
publishing=false
source "$here/build-worker.sh"

cleanup() {
  local status=$? name nested_stage keep_stage=false
  trap '' HUP INT TERM
  if [ -z "$stage" ]; then
    exit "$status"
  fi
  stop_build_worker
  if ! remove_build_container; then
    echo "could not remove the root file system build container; retaining $stage" >&2
    exit "$((status == 0 ? 1 : status))"
  fi
  for nested_stage in "$stage/out"/.ownsand-kernel-stage.*; do
    if [ -d "$nested_stage" ]; then
      echo "kernel staging cleanup incomplete; retaining $stage" >&2
      exit "$((status == 0 ? 1 : status))"
    fi
  done
  if "$publishing"; then
    for name in "${outputs[@]}"; do
      # Each staged file disappears only when its rename completes.
      if [ -e "$stage/out/$name" ]; then
        continue
      fi
      if [ -e "$stage/previous/$name" ] || [ -L "$stage/previous/$name" ]; then
        if ! mv -f -- "$stage/previous/$name" "$out_dir/"; then
          echo "could not restore $out_dir/$name" >&2
          keep_stage=true
        fi
      elif ! rm -f -- "$out_dir/$name"; then
        keep_stage=true
      fi
    done
  fi
  if "$keep_stage"; then
    echo "image rollback incomplete; recovery files are in $stage" >&2
  elif ! rm -rf -- "$stage" 9>&-; then
    echo "could not remove the image staging directory; retaining $stage" >&2
    if [ "$status" -eq 0 ]; then
      status=1
    fi
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'handle_build_signal 129' HUP
trap 'handle_build_signal 130' INT
trap 'handle_build_signal 143' TERM

stage="$(mktemp -d "$out_dir/.ownsand-image-stage.XXXXXX")"
mkdir -- "$stage/guest" "$stage/out" "$stage/previous"
run_build_worker group build_go linux "$arch" -trimpath -buildvcs=false -o "$stage/guest/ownsand-guest" ./cmds/ownsand-guest
# The container has no checkout, so stage the license of the guest helper
# beside the helper. build-rootfs.sh installs it into the image.
cp -- "$repo/cmds/ownsand-guest/LICENSE" "$stage/guest/LICENSE"

set_bind_mount_arg "$repo/cmds/ownsand-agent/images/linux" /scripts ro
mount_scripts="$bind_mount_arg"
set_bind_mount_arg "$stage/guest" /stage ro
mount_stage="$bind_mount_arg"
set_bind_mount_arg "$stage/out" /out
mount_out="$bind_mount_arg"
run_build_container "linux/$arch" \
  --mount "$mount_scripts" \
  --mount "$mount_stage" \
  --mount "$mount_out" \
  -e "GOARCH=$arch" \
  -e "SIZE_MIB=$size_mib" \
  -e "OWNSAND_STAGE_OWNER=$(id -u):$(id -g)" \
  -e OWNSAND_ROOTFS_QUIET=yes \
  "$image" bash -euo pipefail -c '
    apt-get update -qq >/dev/null
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends busybox-static e2fsprogs file >/dev/null
    mkdir -p /work/cmds/ownsand-agent/images/linux
    cp /scripts/build-rootfs.sh /work/cmds/ownsand-agent/images/linux/
    GUEST_BINARY=/stage/ownsand-guest GUEST_LICENSE=/stage/LICENSE BUSYBOX=/bin/busybox \
      /work/cmds/ownsand-agent/images/linux/build-rootfs.sh /out/rootfs.ext4 "$SIZE_MIB"
  '
# The root file system and the kernel are only staged here, so their success
# lines would be wrong if a later step fails. The summary below reports the
# published files.
OWNSAND_KERNEL_QUIET=yes run_build_worker wrapper "$here/build-kernel.sh" "$arch" "$stage/out/vmlinux"
for name in "${outputs[@]}"; do
  if [ ! -f "$stage/out/$name" ] || [ -L "$stage/out/$name" ]; then
    echo "build did not produce a regular file: $name" >&2
    exit 1
  fi
done

# Ask Go from the checkout, as the build helper does, so the module or workspace
# of the caller's directory cannot select the toolchain that answers.
host_os="$(cd "$repo" && go env GOHOSTOS)"
host_arch="$(cd "$repo" && go env GOHOSTARCH)"
run_build_worker group build_go "$host_os" "$host_arch" \
  -mod=readonly -trimpath -buildvcs=false -o "$stage/publish-lock" "$here/publishlock/main.go"

if [ ! -L "$publish_lock" ] && [ -d "$publish_lock" ]; then
  echo "legacy image publication lock directory: $publish_lock" >&2
  echo "Confirm no older builder is active before removing the empty directory with rmdir." >&2
  exit 1
fi
if [ -L "$publish_lock" ] || { [ -e "$publish_lock" ] && [ ! -f "$publish_lock" ]; }; then
  echo "image publication lock path is not a regular file: $publish_lock" >&2
  exit 1
fi

# The helper locks the same open file description that Bash retains on fd 9.
# Destination renames and removals inherit it so they stay locked if Bash exits
# while they run. Backup copies and staging cleanup close it.
exec 9<>"$publish_lock"
"$stage/publish-lock" "$publish_lock" <&9 9>&-

for name in "${outputs[@]}"; do
  dest="$out_dir/$name"
  if [ -d "$dest" ]; then
    echo "output path is a directory: $dest" >&2
    exit 1
  fi
  if [ -L "$dest" ] || [ -f "$dest" ]; then
    cp -pP -- "$dest" "$stage/previous/$name" 9>&-
  elif [ -e "$dest" ]; then
    echo "output path is not a regular file or symbolic link: $dest" >&2
    exit 1
  fi
done

publishing=true
for name in "${outputs[@]}"; do
  # Let mv append the basename, so a directory at the final filename fails.
  mv -f -- "$stage/out/$name" "$out_dir/"
done
publishing=false
echo "wrote $out_dir/vmlinux, $out_dir/vmlinux.config and $out_dir/rootfs.ext4"
