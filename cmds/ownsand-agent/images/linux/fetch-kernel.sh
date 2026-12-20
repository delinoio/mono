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

# Install the cleanup and signal handlers before the stage exists. A signal
# that arrives while mktemp creates the stage then runs the handlers once mktemp
# returns, and the EXIT handler removes the stage. $stage is empty until mktemp
# reports its path, and the EXIT handler skips an empty path. $download_pid is
# empty until the download is in the background. The handlers read it instead of
# $! because Bash 3.2, the system Bash on macOS, aborts under set -u when $! is
# expanded before any background job exists, even with a default value.
stage=""
download_pid=""
cleanup_stage() {
  if [ -n "$stage" ]; then
    rm -rf -- "$stage"
  fi
}
trap cleanup_stage EXIT
cancel_download() {
  trap '' INT TERM
  # Use the job table to avoid signaling a recycled PID after curl exits. The
  # table is empty, and kill fails harmlessly, before the download starts, after
  # wait reaps it, and in the short window where a signal arrives between
  # starting curl and recording $download_pid. SIGKILL also stops the child
  # before it resets Bash's signal handlers. Without a recorded PID, wait
  # reaps the sole background job.
  kill -KILL %+ 2>/dev/null || true
  wait ${download_pid:+"$download_pid"} 2>/dev/null || true
  exit "$1"
}
trap 'cancel_download 130' INT
trap 'cancel_download 143' TERM

# Keep the stage name short even when the output basename reaches NAME_MAX.
stage="$(mktemp -d "${out_dir}.ownsand-kernel-fetch.XXXXXX")"
tmp="$stage/$out_name"
# Bash can run the signal traps during wait. Record the PID of the sole
# background job right after Bash starts it, and clear it once wait returns so
# a later signal does not target a finished job.
curl -fsSL -o "$tmp" "$url" &
download_pid=$!
wait "$download_pid" || {
  status=$?
  download_pid=""
  exit "$status"
}
download_pid=""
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
