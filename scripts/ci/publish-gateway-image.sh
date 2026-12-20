#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Publish the two tested images only after their GitHub Release exists.
set -euo pipefail

archive="${1:?missing Gateway image archive}"
version="v${VERSION:?}"
image="ghcr.io/${GITHUB_REPOSITORY,,}/delino-gateway"
if [[ ! -s "$archive" || ! -f "$archive" || -L "$archive" ]]; then
  echo "::error::Missing or invalid Gateway image archive." >&2
  exit 1
fi

docker load --input "$archive"
for arch in amd64 arm64; do
  tag="delino-gateway:$version-$arch"
  if ! docker image inspect "$tag" | jq -e --arg arch "$arch" --arg version "$version" --arg sha "${SHA:?}" '
    length == 1 and (.[0] | .Os == "linux" and .Architecture == $arch and
      .Config.Labels["org.opencontainers.image.version"] == $version and
      .Config.Labels["org.opencontainers.image.revision"] == $sha)
  ' > /dev/null; then
    echo "::error::Gateway image $tag does not match the planned release." >&2
    exit 1
  fi
done

docker login ghcr.io --username "$GITHUB_ACTOR" --password-stdin <<< "${REGISTRY_TOKEN:?}"
for arch in amd64 arm64; do
  docker tag "delino-gateway:$version-$arch" "$image:$version-$arch"
  docker push "$image:$version-$arch"
done
docker buildx imagetools create --tag "$image:$version" "$image:$version-amd64" "$image:$version-arm64"
echo "- Gateway image: \`$image:$version\` (linux/amd64, linux/arm64)" >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
