#!/bin/bash
# SPDX-License-Identifier: FSL-1.1-ALv2
set -euo pipefail
umask 077
version="$(jq -er '.[] | select(.name == "ownsand-agent") | .version' <<< "$BINARIES")"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1
work="$(mktemp -d "$RUNNER_TEMP/ownsand.XXXXXXXX")"
keychain="$work/install.keychain-db"
cleanup() {
  security delete-keychain "$keychain" || true
  rm -rf "$work"
}
trap cleanup EXIT
password="$(openssl rand -hex 32)"
security create-keychain -p "$password" "$keychain"
security unlock-keychain -p "$password" "$keychain"
base64 --decode > "$work/installer.p12" <<< "$APPLE_INSTALLER_P12"
security import "$work/installer.p12" -k "$keychain" -P "$APPLE_INSTALLER_PASSWORD" -T /usr/bin/pkgbuild > /dev/null
security set-key-partition-list -S apple-tool:,apple: -s -k "$password" "$keychain" > /dev/null
identity="$(security find-identity -v "$keychain" | sed -n 's/.*"\(Developer ID Installer: .*\)"$/\1/p')"
[[ -n "$identity" && "$identity" != *$'\n'* ]] || { echo "Expected one Developer ID Installer identity." >&2; exit 1; }
scripts="$work/scripts"
mkdir -p "$scripts" "$RUNNER_TEMP/packages/ownsand-agent"
pkg="$RUNNER_TEMP/packages/ownsand-agent/ownsand-agent-darwin-arm64.pkg"
install -m 755 cmds/ownsand-agent/packaging/macos/{postinstall,uninstall} "$scripts"
install -m 755 "$RUNNER_TEMP/signed/ownsand-agent/ownsand-agent-darwin-arm64" "$scripts/ownsand-agent"
install -m 644 cmds/ownsand-agent/LICENSE "$RUNNER_TEMP/release/ownsand-agent/"{GO-LICENSE,THIRD-PARTY-LICENSES.txt} "$scripts"
codesign --verify --strict -R="anchor apple generic and identifier \"io.delino.ownsand-agent\"" "$scripts/ownsand-agent"
pkgbuild --nopayload --scripts "$scripts" --identifier io.delino.ownsand-agent.service --version "$version" \
  --sign "$identity" --keychain "$keychain" --timestamp "$pkg"
pkgutil --check-signature "$pkg"
printf '%s\n' "$APPLE_NOTARY_API_KEY" > "$work/key.p8"
xcrun notarytool submit "$pkg" --key "$work/key.p8" --key-id "$APPLE_NOTARY_API_KEY_ID" \
  --issuer "$APPLE_NOTARY_API_ISSUER_ID" --wait --timeout 45m --output-format json | jq -e '.status == "Accepted"'
xcrun stapler staple "$pkg"
xcrun stapler validate "$pkg"
spctl --assess --type install "$pkg"
