#!/usr/bin/env bash
# SPDX-License-Identifier: FSL-1.1-ALv2
#
# Downloads the Linux guest kernel of the Firecracker runtime and checks its
# pinned SHA-256: the 6.1 guest kernel that the Firecracker project
# publishes with its CI artifacts (uncompressed vmlinux, x86_64). The
# project publishes no checksum for it; the hash below was recorded when the
# kernel was first downloaded. A kernel built and signed by the OwnSand
# release process replaces it before the first release.
#
# Each fetch stages its download in a unique directory next to <output-vmlinux>.
# It verifies the download before publishing it with an atomic rename on the
# same file system. A failed download or checksum mismatch leaves an existing
# kernel untouched. A directory at the output path stays untouched even if it
# appears during the fetch. The script removes its staging directory on exit.
#
# Usage: fetch-kernel.sh <output-vmlinux>
set -euo pipefail

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <output-vmlinux>" >&2
  exit 2
fi
url="https://s3.amazonaws.com/spec.ccfc.min/firecracker-ci/v1.15/x86_64/vmlinux-6.1.155"
sha256="e20e46d0c36c55c0d1014eb20576171b3f3d922260d9f792017aeff53af3d4f2"
if [ "$(uname -m)" != "x86_64" ]; then
  echo "only the x86_64 kernel is pinned" >&2
  exit 1
fi

out="$1"
reject_directory() {
  if [ -d "$out" ]; then
    echo "kernel output path is a directory: $out" >&2
    exit 1
  fi
}
reject_directory

out_name="${out##*/}"
if [ -z "$out_name" ]; then
  echo "kernel output path must name a file: $out" >&2
  exit 1
fi
out_dir=./
case "$out" in
  /*) out_dir="${out%/*}/" ;;
  */*) out_dir="./${out%/*}/" ;;
esac

# Keep the stage name short even when the output basename reaches NAME_MAX.
stage="$(mktemp -d "${out_dir}.ownsand-kernel-fetch.XXXXXX")"
trap 'rm -rf -- "$stage"' EXIT
cancel_download() {
  trap '' INT TERM
  local pid="${!:-}"
  if [ -n "$pid" ]; then
    # Use the job table to avoid signaling a recycled PID after curl exits.
    # SIGKILL also stops the child before it resets Bash's signal handlers.
    kill -KILL %+ 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  exit "$1"
}
trap 'cancel_download 130' INT
trap 'cancel_download 143' TERM
tmp="$stage/$out_name"
# Bash can run the signal traps during wait. The sole background job is
# available through $! as soon as Bash starts it.
curl -fsSL -o "$tmp" "$url" &
wait "$!"
# Hash standard input so a newline in the path cannot affect verification.
if ! checksum="$(sha256sum < "$tmp")" || [ "${checksum%% *}" != "$sha256" ]; then
  echo "could not verify the downloaded kernel against SHA-256 $sha256" >&2
  exit 1
fi
chmod 0644 "$tmp"

# Let mv append the basename to the parent directory. The rename then fails
# if the final filename has become a directory.
if ! mv -f -- "$tmp" "$out_dir"; then
  reject_directory
  echo "could not publish the kernel at $out" >&2
  exit 1
fi
echo "wrote $out"
