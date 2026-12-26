#!/usr/bin/env bash
# SPDX-License-Identifier: FSL-1.1-ALv2
#
# Publish the signed image only after all objects it names are available.
set -euo pipefail
arch="${1:?architecture required}"
dir="${2:?asset directory required}"
[[ "$arch" == amd64 || "$arch" == arm64 ]]
[[ "$RELEASES_R2_ACCOUNT_ID" =~ ^[0-9a-f]{32}$ ]]
[[ "$RELEASES_R2_BUCKET" =~ ^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$ ]]
: "${RELEASES_R2_ACCESS_KEY_ID:?}" "${RELEASES_R2_SECRET_ACCESS_KEY:?}"
prefix="https://$RELEASES_R2_ACCOUNT_ID.r2.cloudflarestorage.com/$RELEASES_R2_BUCKET/ownsand-agent/images/linux/v1/$arch"
payload="$(jq -er '.payload' "$dir/manifest.json" | base64 -d)"
jq -e --arg arch "$arch" '.arch==$arch and .format=="ownsand-linux-image-v1"' <<<"$payload" >/dev/null

# As in the agent binary release, keep credentials out of command arguments.
r2_config() {
  printf 'user = "%s:%s"\n' "$RELEASES_R2_ACCESS_KEY_ID" "$RELEASES_R2_SECRET_ACCESS_KEY"
  printf 'aws-sigv4 = "aws:amz:auto:s3"\n'
}

upload() {
  local path="$1" object="$2" type="$3" digest code
  digest="$(sha256sum <"$path")"
  code="$(curl --config <(r2_config) -fsS --retry 3 -o /dev/null -w '%{http_code}' \
    -H "Content-Type: $type" -H "Cache-Control: no-cache" \
    -H "x-amz-content-sha256: ${digest%% *}" --upload-file "$path" "$prefix/$object" </dev/null)"
  [[ "$code" == 2[0-9][0-9] ]]
}

asset() {
  local field="$1" file="$2" ext="$3" digest
  digest="$(jq -er --arg field "$field" '.[$field].sha256' <<<"$payload")"
  [[ "$digest" =~ ^[0-9a-f]{64}$ ]]
  upload "$dir/$file" "$digest.$ext" application/octet-stream
}

asset sources sources.tar tar
asset kernel vmlinux.gz gz
asset rootfs rootfs.ext4.gz gz
upload "$dir/manifest.json" manifest.json application/json
