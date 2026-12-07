#!/usr/bin/env bash
# SPDX-License-Identifier: FSL-1.1-ALv2
#
# Builds the OwnSand Linux guest kernel in a Docker container: the pinned
# Linux long-term release with the architecture's defconfig and the
# kernel.config fragment next to this script. The output is the
# uncompressed kernel that the runtimes boot directly: the ELF vmlinux on
# amd64 (Hyper-V and Firecracker) and the arm64 Image (Virtualization.framework
# on Apple silicon). It needs Go and Docker and runs on Linux and macOS hosts of
# either architecture; a cross compiler is used when the target differs from
# the container architecture.
#
# This is a development kernel: a kernel built and signed by the OwnSand
# release process replaces it before the first release.
#
# Usage: build-kernel.sh <amd64|arm64> <output-kernel>
#
# Set OWNSAND_KERNEL_QUIET=yes to leave out the final `wrote` line. Failure
# diagnostics on standard error do not change.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <amd64|arm64> <output-kernel>" >&2
  exit 2
fi
arch="$1"
out="$2"
case "$arch" in
  amd64 | arm64) ;;
  *)
    echo "unknown architecture: $arch" >&2
    exit 2
    ;;
esac

if [ -z "${out##*/}" ]; then
  echo "kernel output path must name a file: $out" >&2
  exit 1
fi

validate_destination() {
  if [ -d "$1" ]; then
    echo "kernel output path is a directory: $1" >&2
    return 1
  fi
  if [ -e "$1" ] && [ ! -f "$1" ] && [ ! -L "$1" ]; then
    echo "kernel output path is not a regular file or symbolic link: $1" >&2
    return 1
  fi
}
# The marker keeps Bash from trimming newlines in the basename or parent.
out_name="$(basename -- "$out" && printf '.')"
out_name="${out_name%$'\n.'}"
lock_name=".ownsand-kernel-publish.lock"
if [ "$out_name" = "$lock_name" ]; then
  echo "kernel output path is reserved for the kernel publication lock: $out" >&2
  exit 1
fi
out_parent="$(dirname -- "$out" && printf '.')"
out_parent="${out_parent%$'\n.'}"
# Prefix relative parents so cd uses the caller's directory, even for "-".
case "$out_parent" in
  /*) ;;
  *) out_parent="./$out_parent" ;;
esac
out_dir="$(cd -P -- "$out_parent" && pwd -P && printf '.')"
out_dir="${out_dir%$'\n.'}"
validate_destination "$out_dir/$out_name"
validate_destination "$out_dir/$out_name.config"

version="6.18.64"
# From https://cdn.kernel.org/pub/linux/kernel/v6.x/sha256sums.asc.
sha256="020d45510c539972e6f14c5c71566878d3b7ef56fb082b3e09134f2ebaade562"
image="debian:trixie-20261104"

here="$(CDPATH= cd "$(dirname "$0")" && pwd)"
# The marker stops command substitution from stripping the trailing newlines of a checkout name.
repo="$(cd "$here/../../../.." && pwd && printf '.')"
repo="${repo%$'\n.'}"
cache="${OWNSAND_KERNEL_CACHE:-$HOME/.cache/ownsand-kernel}"
# Qualify relative paths so a leading dash is part of the directory name.
case "$cache" in
  /*) ;;
  *) cache="./$cache" ;;
esac
mkdir -p -- "$cache"
# Docker reads a bind source without a slash as the name of a named volume, so
# a bare name such as kernel-cache would hide the host archives. The absolute
# physical path names the same host directory as mkdir.
# The marker keeps command substitution from trimming newlines in the path.
cache="$(CDPATH= cd -P -- "$cache" && pwd -P && printf '.')"
cache="${cache%$'\n.'}"

# Keep the stage on the destination filesystem so each final move is a rename.
stage=
outputs=("$out_name" "$out_name.config")
publish_lock="$out_dir/$lock_name"
publishing=false
source "$here/build-worker.sh"

# The stage basename without its leading dot: unique per build and safe in a
# file name.
stage_tag() {
  local name="${stage##*/}"
  printf '%s' "${name#.}"
}

cleanup() {
  local status=$? name download_stage keep_stage=false
  trap '' HUP INT TERM
  if [ -z "$stage" ]; then
    exit "$status"
  fi
  stop_build_worker
  if ! remove_build_container; then
    echo "could not remove the kernel build container; retaining $stage" >&2
    exit "$((status == 0 ? 1 : status))"
  fi
  # The container is gone, so a canceled build can no longer remove its kernel
  # download stage in the cache. Remove the stages that carry this build's tag.
  for download_stage in "$cache"/linux-*.tar.xz.download."$(stage_tag)".*; do
    if [ -d "$download_stage" ] && ! rm -rf -- "$download_stage"; then
      echo "could not remove the kernel download stage; retaining $download_stage" >&2
      exit "$((status == 0 ? 1 : status))"
    fi
  done
  if "$publishing"; then
    for name in "${outputs[@]}"; do
      # The staged file is absent only after its final rename succeeds.
      if [ -f "$stage/out/$name" ]; then
        continue
      fi
      if [ -e "$stage/previous/$name" ] || [ -L "$stage/previous/$name" ]; then
        if mv -f -- "$stage/previous/$name" "$out_dir/"; then
          continue
        fi
      elif rm -f -- "$out_dir/$name"; then
        continue
      fi
      echo "could not restore $out_dir/$name" >&2
      keep_stage=true
    done
  fi
  if "$keep_stage"; then
    echo "kernel rollback incomplete; recovery files are in $stage" >&2
  elif ! rm -rf -- "$stage" 9>&-; then
    echo "could not remove kernel staging directory: $stage" >&2
    # Publication is complete and stays, but a leftover stage is a failure.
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
stage="$(mktemp -d "$out_dir/.ownsand-kernel-stage.XXXXXX")"
mkdir -- "$stage/out" "$stage/previous"

set_bind_mount_arg "$here" /src ro
mount_src="$bind_mount_arg"
set_bind_mount_arg "$stage/out" /out
mount_out="$bind_mount_arg"
set_bind_mount_arg "$cache" /cache
mount_cache="$bind_mount_arg"
run_build_container "${DOCKER_DEFAULT_PLATFORM:-}" \
  --mount "$mount_src" \
  --mount "$mount_out" \
  --mount "$mount_cache" \
  -e "VERSION=$version" \
  -e "SHA256=$sha256" \
  -e "TARGET=$arch" \
  -e "OUT_NAME=$out_name" \
  -e "OWNSAND_STAGE_OWNER=$(id -u):$(id -g)" \
  -e "OWNSAND_STAGE_TAG=$(stage_tag)" \
  "$image" bash -euo pipefail -c '
    host="$(dpkg --print-architecture)"
    packages="bc bison flex libelf-dev libssl-dev make gcc libc6-dev xz-utils curl ca-certificates python3 cpio kmod"
    if [ "$TARGET" != "$host" ]; then
      case "$TARGET" in
        amd64) packages="$packages gcc-x86-64-linux-gnu"; cross=x86_64-linux-gnu- ;;
        arm64) packages="$packages gcc-aarch64-linux-gnu"; cross=aarch64-linux-gnu- ;;
      esac
    else
      cross=
    fi
    apt-get update -qq >/dev/null
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends $packages >/dev/null
    # Verify the archive in a private staging directory before publishing it
    # with an atomic rename. Concurrent builds see only complete archives,
    # and a successful fill replaces a corrupted cached archive.
    bash /src/fetch-kernel-source.sh "$VERSION" "$SHA256" \
      "https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-$VERSION.tar.xz" /cache
    tarball="/cache/linux-$VERSION.tar.xz"
    mkdir -p /build
    tar -xJf "$tarball" -C /build
    cd "/build/linux-$VERSION"
    # Fixed build metadata, so that a rebuild gives the same kernel.
    export KBUILD_BUILD_TIMESTAMP="@0" KBUILD_BUILD_USER=ownsand KBUILD_BUILD_HOST=ownsand
    case "$TARGET" in
      amd64) karch=x86_64; target=vmlinux; built=vmlinux ;;
      arm64) karch=arm64; target=Image; built=arch/arm64/boot/Image ;;
    esac
    make -s ARCH="$karch" CROSS_COMPILE="$cross" defconfig
    scripts/kconfig/merge_config.sh -m .config /src/kernel.config >/dev/null
    make -s ARCH="$karch" CROSS_COMPILE="$cross" olddefconfig
    missing=0
    while IFS= read -r line; do
      case "$line" in
        CONFIG_*=y)
          if ! grep -qx "$line" .config; then
            echo "the merged configuration does not set $line" >&2
            missing=1
          fi
          ;;
      esac
    done < /src/kernel.config
    [ "$missing" = 0 ]
    make -s ARCH="$karch" CROSS_COMPILE="$cross" -j"$(nproc)" "$target"
    cp -T -- "$built" "/out/$OUT_NAME"
    cp -T -- .config "/out/$OUT_NAME.config"
  ' || {
  status=$?
  echo "kernel build failed for $out" >&2
  exit "$status"
}

for name in "${outputs[@]}"; do
  if [ ! -f "$stage/out/$name" ] || [ -L "$stage/out/$name" ]; then
    echo "kernel build did not produce a regular file for $out_dir/$name" >&2
    exit 1
  fi
done

if command -v shasum >/dev/null 2>&1; then
  checksum_tool=(shasum -a 256)
elif command -v sha256sum >/dev/null 2>&1; then
  checksum_tool=(sha256sum)
else
  echo "could not compute SHA-256 for $out: install shasum or sha256sum" >&2
  exit 1
fi

# Hash stdin so checksum output stays the same even for escaped filenames.
if ! run_build_worker group "${checksum_tool[@]}" < "$stage/out/$out_name" > "$stage/checksum" ||
  ! checksum="$(< "$stage/checksum")" ||
  ! [[ "${checksum%% *}" =~ ^[0-9a-f]{64}$ ]]; then
  echo "could not compute SHA-256 for $out with ${checksum_tool[0]}" >&2
  exit 1
fi

# Ask Go from the checkout, as the build helper does, so the module or workspace
# of the caller's directory cannot select the toolchain that answers.
host_os="$(cd "$repo" && go env GOHOSTOS)"
host_arch="$(cd "$repo" && go env GOHOSTARCH)"
run_build_worker group build_go "$host_os" "$host_arch" \
  -mod=readonly -trimpath -buildvcs=false -o "$stage/publish-lock" "$here/publishlock/main.go"

if [ ! -L "$publish_lock" ] && [ -d "$publish_lock" ]; then
  echo "legacy kernel publication lock directory: $publish_lock" >&2
  echo "Confirm no older kernel builder is active before removing the empty directory with rmdir." >&2
  exit 1
fi
if [ -L "$publish_lock" ] || { [ -e "$publish_lock" ] && [ ! -f "$publish_lock" ]; }; then
  echo "kernel publication lock path is not a regular file: $publish_lock" >&2
  exit 1
fi

# Keep the locked file description on fd 9. Destination mutations inherit it
# so they keep the lock if Bash exits. Staging-only commands close it.
exec 9<>"$publish_lock"
"$stage/publish-lock" "$publish_lock" --kernel <&9 9>&-

# Check the opened file's identity too, for example on a case-insensitive volume.
if [[ ! -L "$out_dir/$out_name" && "$out_dir/$out_name" -ef "$publish_lock" ]]; then
  echo "kernel output path is reserved for the kernel publication lock: $out" >&2
  exit 1
fi

for name in "${outputs[@]}"; do
  dest="$out_dir/$name"
  validate_destination "$dest"
  if [ -L "$dest" ] || [ -f "$dest" ]; then
    cp -pP -- "$dest" "$stage/previous/$name" 9>&-
  fi
done

publishing=true
for name in "${outputs[@]}"; do
  # Give mv the parent directory so a directory at the final path fails.
  if ! mv -f -- "$stage/out/$name" "$out_dir/"; then
    echo "could not publish kernel output: $out_dir/$name" >&2
    exit 1
  fi
done
publishing=false
# build-image.sh sets OWNSAND_KERNEL_QUIET=yes: its own summary follows the
# publication of every image file, so the staged kernel is not reported here.
if [ "${OWNSAND_KERNEL_QUIET:-}" != yes ]; then
  echo "wrote $out (${checksum%% *})"
fi
