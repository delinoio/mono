#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Builds the relay image and checks it with a temporary PostgreSQL through
# compose.yaml: the relay becomes healthy, runs as a user without privileges,
# reports its version and carries its licenses. It removes its containers,
# volume and images.
#
# Usage: oss-servers/delidev/packaging/check-image.sh
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
project="delidev-relay-check-$$"
image="$project-relay"
work="$(mktemp -d)"
# A free host port, so that the check can run next to another relay.
printf 'services:\n  relay:\n    ports: !override ["127.0.0.1::8080"]\n    build:\n      args:\n        VERSION: 0.0.0-check\n' > "$work/override.yaml"
export POSTGRES_PASSWORD=check
compose() {
  docker compose --project-name "$project" -f "$root/oss-servers/delidev/packaging/compose.yaml" -f "$work/override.yaml" "$@"
}
cleanup() {
  compose down --volumes --rmi local > /dev/null 2>&1 || true
  rm -rf -- "$work"
}
trap cleanup EXIT

if ! compose up --build --detach --wait --wait-timeout 90; then
  compose logs relay >&2
  exit 1
fi
[[ "$(docker run --rm "$image" version)" == "0.0.0-check" ]]
[[ "$(docker inspect --format '{{.Config.User}}' "$image")" == "nonroot:nonroot" ]]
[[ "$(curl -fsS "http://$(compose port relay 8080)/healthz")" == "ok" ]]

container="$(docker create "$image")"
docker cp -q "$container:/usr/share/licenses/delidev-relay" "$work/licenses"
docker rm "$container" > /dev/null
cmp "$root/oss-servers/delidev/LICENSE" "$work/licenses/LICENSE"
cmp "$root/oss-servers/delidev/NOTICE" "$work/licenses/NOTICE"
grep -q "The Go Authors" "$work/licenses/GO-LICENSE"
for module in connectrpc.com/connect github.com/jackc/pgx/v5 github.com/pressly/goose/v3; do
  grep -qF "$module" "$work/licenses/THIRD-PARTY-LICENSES.txt"
done
echo "delidev_relay_image_ok"
