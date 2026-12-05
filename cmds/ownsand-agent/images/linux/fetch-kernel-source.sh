#!/usr/bin/env bash
# SPDX-License-Identifier: FSL-1.1-ALv2
#
# Fills the Linux kernel source cache of build-kernel.sh with the pinned
# source archive: linux-<version>.tar.xz in <cache-dir>, whose SHA-256 is
# <sha256>. Builds that share one cache directory (a cold cache, two builds at
# once) can run this at the same time:
#
# - A cached archive that matches the checksum is reused and nothing is
#   downloaded. A cached archive that does not match (a truncated or corrupt
#   file that an earlier build published) counts as a cache miss and is
#   replaced.
# - A download goes to a private staging directory in the cache and is
#   verified before an atomic rename publishes it. Both paths are on one
#   file system, so no build sees a partial archive. A failed download or
#   checksum mismatch leaves the published path untouched.
# - A relative cache directory may start with a hyphen; the helper treats it
#   as a directory name, not as an option.
# - A directory at the archive path stays untouched, even if it appears
#   during the download. The helper reports the conflict and exits nonzero.
#   It removes its staging directory on exit, including on INT and TERM, from
#   the moment it creates the directory.
#
# The helper needs no lock: concurrent fills each publish a verified archive
# with identical content. A lock would not help either, because flock is
# unreliable on the Docker volumes of macOS hosts.
#
# Usage: fetch-kernel-source.sh <version> <sha256> <url> <cache-dir>
set -euo pipefail

if [ "$#" -ne 4 ]; then
  echo "usage: $0 <version> <sha256> <url> <cache-dir>" >&2
  exit 2
fi
version="$1"
sha256="$2"
url="$3"
cache="$4"
# Qualify a relative cache directory so a leading dash is part of the directory
# name and never an option of mkdir, mktemp or mv. An empty value stays as is
# and fails at mkdir, as before.
case "$cache" in
  /* | "") ;;
  *) cache="./$cache" ;;
esac

archive_name="linux-$version.tar.xz"
archive="$cache/$archive_name"

# Prints nothing; the exit status says whether the file has the pinned checksum.
verify() (
  # Hash standard input so a newline in the path cannot affect verification.
  checksum="$(sha256sum < "$1")" || return 1
  shopt -s nocasematch
  [[ "${checksum%% *}" == "$sha256" ]]
) 2>/dev/null

if [ -d "$archive" ]; then
  echo "the kernel source path $archive is a directory; remove it and run the build again" >&2
  exit 1
fi
if [ -f "$archive" ] && verify "$archive"; then
  echo "using the cached kernel source $archive" >&2
  exit 0
fi
if [ -e "$archive" ]; then
  echo "the cached kernel source $archive does not match its checksum; downloading it again" >&2
fi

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

mkdir -p -- "$cache"
# Hands a private stage to the caller that started the build. A container that
# runs as root under rootful Docker without user namespace remapping creates the
# stage as a root-owned 0700 directory inside a bind mount, and the caller could
# not traverse or remove it after the wrapper force-removes a canceled build's
# container. The wrapper passes its uid and gid; without them (a direct run)
# nothing changes. The chown is best effort: Docker Desktop file sharing maps
# ownership already and may refuse it. A kill between mktemp and chown can still
# leave the stage root-owned, and then the wrapper reports the retained path.
# OWNSAND_STAGE_TAG, when set by build-kernel.sh, is part of the stage name so
# the wrapper can remove exactly the stages of its own build after it removes
# the container.
stage="$(mktemp -d "$archive.download.${OWNSAND_STAGE_TAG:+$OWNSAND_STAGE_TAG.}XXXXXX")"
if [ -n "${OWNSAND_STAGE_OWNER:-}" ]; then
  chown -- "$OWNSAND_STAGE_OWNER" "$stage" 2>/dev/null || true
fi
tmp="$stage/$archive_name"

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
if ! verify "$tmp"; then
  echo "the downloaded kernel source from $url does not match SHA-256 $sha256" >&2
  exit 1
fi
chmod 0644 "$tmp"
# Let mv append the archive basename to the cache directory. The rename then
# fails if the final archive path has become a directory.
if ! mv -f -- "$tmp" "$cache/"; then
  if [ -d "$archive" ]; then
    echo "the kernel source path $archive became a directory; remove it and run the build again" >&2
  else
    echo "could not publish the kernel source $archive" >&2
  fi
  exit 1
fi
echo "cached the kernel source $archive" >&2
