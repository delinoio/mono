#!/usr/bin/env bash
# SPDX-License-Identifier: FSL-1.1-ALv2
#
# Builds the minimal Linux base image root file system: an ext4 image with a
# static BusyBox userland and the guest helper as /sbin/init. It needs file,
# a statically linked busybox and mkfs.ext4 (e2fsprogs 1.43 or later for -d).
# It needs Go unless both GOARCH and GUEST_BINARY are set. It does not need
# root. build-image.sh runs it in a container for another architecture or on
# a host without these tools.
#
# Environment: GOARCH selects the guest architecture of the guest helper
# (default: the Go default); GUEST_BINARY names a prebuilt linux guest
# helper instead of building it; BUSYBOX names the busybox binary (default:
# busybox on PATH). Both executables must match the guest architecture.
# GUEST_LICENSE names the license file of the guest helper (default:
# cmds/ownsand-guest/LICENSE in the checkout). The image carries a copy of it
# at /usr/share/licenses/ownsand-guest/LICENSE, because the image contains the
# guest helper. build-image.sh sets it because the container has no checkout.
#
# Usage: build-rootfs.sh <output.ext4> [size-mib]
#
# Set OWNSAND_ROOTFS_QUIET=yes to leave out the final `wrote` line. Failure
# diagnostics on standard error do not change.
set -euo pipefail

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
  echo "usage: $0 <output.ext4> [size-mib]" >&2
  exit 2
fi
out="$1"
size_mib="${2:-256}"
# The marker stops command substitution from stripping the trailing newlines of a checkout name.
repo="$(CDPATH= cd "$(dirname "$0")/../../../.." && pwd && printf '.')"
repo="${repo%$'\n.'}"
guest_license="${GUEST_LICENSE:-$repo/cmds/ownsand-guest/LICENSE}"
arch="${GOARCH:-}"
if [ -z "$arch" ] && ! arch="$(cd "$repo" && GOOS=linux go env GOARCH)"; then
  echo "could not determine the Linux guest architecture; set GOARCH to amd64 or arm64" >&2
  exit 1
fi
case "$arch" in
  amd64) machine="x86-64" ;;
  arm64) machine="ARM aarch64" ;;
  *)
    echo "unsupported Linux guest architecture: $arch (want amd64 or arm64)" >&2
    exit 2
    ;;
esac

require_elf_architecture() {
  local description="$1" name="$2" path="$3"
  local executable="^ELF 64-bit LSB (pie )?executable, $machine, version 1 \\((SYSV|GNU/Linux)\\),"
  if ! [[ "$description" =~ $executable ]]; then
    printf '%s must be a Linux ELF executable for %s: %s (%s)\n' "$name" "$arch" "$path" "$description" >&2
    exit 1
  fi
}

# The image has no dynamic loader or shared libraries, so every executable that
# the script copies in must be statically linked. file prints "static-pie
# linked" for a static PIE executable.
is_statically_linked() {
  grep -Eq 'statically linked|static-pie linked' <<< "$1"
}

# The -- ends option parsing, so a TMPDIR that begins with a hyphen names a
# relative directory (like ./-scratch) and is not read as a mktemp option.
work="$(mktemp -d -- "${TMPDIR:-/tmp}/ownsand-rootfs.XXXXXX")"
# A relative TMPDIR makes mktemp print a relative path. The Go build below runs
# in the checkout, so resolve the scratch directory to an absolute path first;
# otherwise the helper would be written relative to the checkout and /sbin/init
# would dangle.
work="$(CDPATH= cd -P -- "$work" && pwd -P)"
# Keep staging beside the output so publication stays on one file system.
stage=""
trap 'rm -rf -- "$work"; if [ -n "$stage" ]; then rm -rf -- "$stage"; fi' EXIT
rootfs="$work/rootfs"

busybox="${BUSYBOX:-$(command -v busybox || true)}"
if [ -z "$busybox" ]; then
  echo "busybox is required" >&2
  exit 1
fi
if [ ! -f "$guest_license" ]; then
  echo "guest helper license must be a regular file: $guest_license" >&2
  exit 1
fi
mkdir -p "$rootfs"/{bin,sbin,etc,proc,sys,dev,tmp,run,root,usr/bin,usr/sbin,usr/share/licenses/ownsand-guest,var/lib/ownsand-guest}
cp -- "$guest_license" "$rootfs/usr/share/licenses/ownsand-guest/LICENSE"
chmod 0644 "$rootfs/usr/share/licenses/ownsand-guest/LICENSE"
if [ ! -f "$busybox" ]; then
  echo "busybox must be a regular file: $busybox" >&2
  exit 1
fi
# Inspect the copies that will enter the image. -b omits the path from the
# description. file prints "static-pie linked" for a static PIE executable.
cp -- "$busybox" "$rootfs/bin/busybox"
busybox_description="$(LC_ALL=C file -b -L -- "$rootfs/bin/busybox")"
if ! is_statically_linked "$busybox_description"; then
  echo "busybox must be statically linked: $busybox" >&2
  exit 1
fi
require_elf_architecture "$busybox_description" busybox "$busybox"
mkfs="$(command -v mkfs.ext4 || echo /usr/sbin/mkfs.ext4)"

if [ -n "${GUEST_BINARY:-}" ]; then
  if [ ! -f "$GUEST_BINARY" ]; then
    echo "guest helper must be a regular file: $GUEST_BINARY" >&2
    exit 1
  fi
  cp -- "$GUEST_BINARY" "$rootfs/sbin/ownsand-guest"
  guest_description="$(LC_ALL=C file -b -L -- "$rootfs/sbin/ownsand-guest")"
  require_elf_architecture "$guest_description" "guest helper" "$GUEST_BINARY"
  if ! is_statically_linked "$guest_description"; then
    echo "guest helper must be statically linked because the image has no dynamic loader or shared libraries: $GUEST_BINARY ($guest_description)" >&2
    exit 1
  fi
  chmod 0755 "$rootfs/sbin/ownsand-guest"
else
  # Go also reads TMPDIR for its own work directory and runs in the checkout,
  # so give it the absolute scratch directory instead of a relative TMPDIR.
  (cd "$repo" && TMPDIR="$work" CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false -o "$rootfs/sbin/ownsand-guest" ./cmds/ownsand-guest)
fi
ln -s ownsand-guest "$rootfs/sbin/init"
# Capture the applet list in an assignment: a failing command substitution in
# the word list of a for loop does not stop a set -e script, so a busybox
# that cannot list its applets would otherwise produce an image without them.
if ! applets="$("$rootfs/bin/busybox" --list)"; then
  echo "busybox --list failed: $busybox" >&2
  exit 1
fi
if [ -z "$applets" ]; then
  echo "busybox --list printed no applets: $busybox" >&2
  exit 1
fi
while IFS= read -r applet; do
  case "$applet" in
    busybox | init | '') ;;
    *) ln -sf busybox "$rootfs/bin/$applet" ;;
  esac
done <<< "$applets"
if [ ! -L "$rootfs/bin/sh" ]; then
  echo "busybox does not provide the sh applet: $busybox" >&2
  exit 1
fi
printf 'root:x:0:0:root:/root:/bin/sh\n' > "$rootfs/etc/passwd"
printf 'root:x:0:\n' > "$rootfs/etc/group"
printf 'sandbox\n' > "$rootfs/etc/hostname"
: > "$rootfs/etc/resolv.conf"

# Build the image beside the output and publish it with one rename, so an
# allocation or formatting failure leaves an earlier image byte for byte
# unchanged and a first build that fails leaves nothing at the output path.
if [ -d "$out" ]; then
  echo "output path is a directory: $out" >&2
  exit 1
fi
out_name="${out##*/}"
if [ -z "$out_name" ]; then
  echo "output path must name a file: $out" >&2
  exit 1
fi
out_dir=./
case "$out" in
  /*) out_dir="${out%/*}/" ;;
  */*) out_dir="./${out%/*}/" ;;
esac
# Keep the stage name short even when the output basename reaches NAME_MAX.
# Hands a private stage to the caller that started the build. A container that
# runs as root under rootful Docker without user namespace remapping creates the
# stage as a root-owned 0700 directory inside a bind mount, and the caller could
# not traverse or remove it after the wrapper force-removes a canceled build's
# container. The wrapper passes its uid and gid; without them (a direct run)
# nothing changes. The chown is best effort: Docker Desktop file sharing maps
# ownership already and may refuse it. A kill between mktemp and chown can still
# leave the stage root-owned, and then the wrapper reports the retained path.
stage="$(mktemp -d -- "${out_dir}.ownsand-rootfs-stage.XXXXXX")"
if [ -n "${OWNSAND_STAGE_OWNER:-}" ]; then
  chown -- "$OWNSAND_STAGE_OWNER" "$stage" 2>/dev/null || true
fi
staged="$stage/$out_name"
: > "$staged"
truncate -s "${size_mib}M" "$staged"
# Run the formatter as a job and wait for it, so a signal sent only to this
# script is forwarded to it. The script then reaps the formatter before the
# EXIT trap removes the scratch tree and the stage the formatter still uses,
# exits with the conventional 128+signal status and publishes nothing. The
# traps cover only this phase: elsewhere a signal keeps its default action.
mkfs_pid=""
terminate_formatter() {
  local status="$1"
  trap '' HUP INT TERM
  if [ -n "$mkfs_pid" ]; then
    kill -TERM "$mkfs_pid" 2>/dev/null || true
    wait "$mkfs_pid" 2>/dev/null || true
    mkfs_pid=""
  else
    # A signal can arrive after Bash started the formatter but before
    # mkfs_pid=$! ran, so the PID is not saved yet. The formatter is then the
    # sole background job of this script: signal and reap it through the job
    # table, which also avoids signaling a recycled PID. Both commands do
    # nothing when no job exists, before the launch and after the reap.
    kill -TERM %+ 2>/dev/null || true
    wait 2>/dev/null || true
  fi
  exit "$status"
}
trap 'terminate_formatter 129' HUP
trap 'terminate_formatter 130' INT
trap 'terminate_formatter 143' TERM
"$mkfs" -q -F -L ownsand-root -d "$rootfs" -E root_owner=0:0 "$staged" &
mkfs_pid=$!
mkfs_status=0
wait "$mkfs_pid" || mkfs_status=$?
mkfs_pid=""
trap - HUP INT TERM
if [ "$mkfs_status" -ne 0 ]; then
  exit "$mkfs_status"
fi
# Let mv append the basename, so a directory at the final filename fails.
if ! mv -f -- "$staged" "$out_dir"; then
  echo "could not publish rootfs image: $out" >&2
  exit 1
fi
# build-image.sh sets OWNSAND_ROOTFS_QUIET=yes: its own summary follows the
# publication of every image file, so the staged image is not reported here.
if [ "${OWNSAND_ROOTFS_QUIET:-}" != yes ]; then
  echo "wrote $out"
fi
