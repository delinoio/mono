#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

dir="${1:?installer directory required}"
[[ "$GET_R2_ACCOUNT_ID" =~ ^[0-9a-f]{32}$ ]]
: "${GET_R2_ACCESS_KEY_ID:?}" "${GET_R2_SECRET_ACCESS_KEY:?}"
endpoint="https://$GET_R2_ACCOUNT_ID.r2.cloudflarestorage.com/delino-get"
keys=(delino{,.ps1} byoa{,.ps1} ownsand-agent{,.ps1} delino-gateway)

# Check the entire set before replacing any public object.
for key in "${keys[@]}"; do
  [[ -f "$dir/$key" && -s "$dir/$key" && ! -L "$dir/$key" ]]
done

# Keep the bucket credentials out of process arguments.
r2_config() {
  printf 'user = "%s:%s"\n' "$GET_R2_ACCESS_KEY_ID" "$GET_R2_SECRET_ACCESS_KEY"
  printf 'aws-sigv4 = "aws:amz:auto:s3"\n'
}

for key in "${keys[@]}"; do
  echo "Publishing $key"
  status="$(curl --config <(r2_config) -fsS --retry 3 -o /dev/null -w '%{http_code}' \
    -H 'Content-Type: text/plain; charset=utf-8' -H 'Cache-Control: no-store' \
    --data-binary "@$dir/$key" -X PUT "$endpoint/$key")"
  [[ "$status" == 2[0-9][0-9] ]]
  curl -fsS --retry 3 "https://get.delino.io/$key" | cmp - "$dir/$key"
done
