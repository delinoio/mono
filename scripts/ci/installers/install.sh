#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Keep the invocation last so an incomplete download cannot start installation.
install_delino_tool() (
  set -eu
  binary='@BINARY@'
  version='@VERSION@'
  fail() { printf '%s\n' "$*" >&2; exit 1; }
  if [ "$#" -ne 0 ]; then
    [ "$#" -eq 2 ] && [ "$1" = --version ] || fail 'Usage: sh -s -- [--version X.Y.Z]'
    version=$2
  fi
  case "$version" in
    *[!0-9.]*|.*|*.|*..*|*.*.*.*) fail 'Expected version X.Y.Z' ;;
    *.*.*) ;;
    *) fail 'Expected version X.Y.Z' ;;
  esac
  case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) fail 'Expected Linux or macOS' ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) fail 'Unsupported CPU architecture' ;;
  esac
  platform="$os-$arch"
  case "$platform" in
    @PLATFORMS@) ;;
    *) fail "$binary is unavailable on $platform" ;;
  esac

  download() {
    curl -fsSL --proto '=https' --proto-redir '=https' --retry 3 -o "$2" "$1"
  }
  verify() {
    if command -v sha256sum >/dev/null 2>&1; then
      digest=$(sha256sum < "$1")
    else
      digest=$(shasum -a 256 < "$1")
    fi
    [ "${digest%% *}" = "$2" ] || fail "SHA-256 mismatch for $1"
  }

  dir=${DELINO_INSTALL_DIR:-"$HOME/.local/bin"}
  case "$dir" in /*) ;; *) fail 'Use an absolute DELINO_INSTALL_DIR' ;; esac
  mkdir -p "$dir"
  tmp=$(mktemp -d "$dir/.delino-install.XXXXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 1' HUP INT TERM
  base="https://github.com/delinoio/mono/releases/download/@PACKAGE@%40$version"
  asset="$binary-$platform"
  if [ "$binary" = delino-gateway ]; then
    asset="$binary-v$version-$platform.tar.gz"
  fi
  if [ "$binary" = ownsand-agent ]; then
    download '@MANIFEST@' "$tmp/manifest"
    verify "$tmp/manifest" '@MANIFEST_HASH@'
    expected=$(awk -v key="$version/$platform" '$1 == key {print $2}' <<'DIGESTS'
@DIGESTS@
DIGESTS
    )
  else
    download "$base/SHA256SUMS" "$tmp/sums"
    expected=$(awk -v name="$asset" 'NF == 2 && $2 == name {print $1}' "$tmp/sums")
  fi
  [ "${#expected}" -eq 64 ] || fail "No unique checksum for $asset $version"
  download "$base/$asset" "$tmp/download"
  verify "$tmp/download" "$expected"
  if [ "$binary" = delino-gateway ]; then
    tar -xzOf "$tmp/download" "$binary" > "$tmp/executable"
  else
    mv "$tmp/download" "$tmp/executable"
  fi
  [ -s "$tmp/executable" ] || fail 'Empty executable'
  chmod 755 "$tmp/executable"
  [ ! -d "$dir/$binary" ] || fail "Directory exists at $dir/$binary"
  mv -f "$tmp/executable" "$dir/$binary"
  printf 'Installed %s %s at %s/%s\n' "$binary" "$version" "$dir" "$binary"
  case ":$PATH:" in *":$dir:"*) ;; *) printf 'Add %s to PATH to run %s.\n' "$dir" "$binary" ;; esac
)
install_delino_tool "$@"
