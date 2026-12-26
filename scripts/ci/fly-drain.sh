#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Runs on the VPS after staging a stopped Machine. Keep the container,
# route and snapshots for a manual, schema-compatible rollback.
set -euo pipefail
service="${1:?missing service}"
case "$service" in
  accounts-api|delidev-api|gateway-api|sandcrew-api) timeout=60 ;;
  sandrun-api) timeout=80 ;;
  *) echo "Refusing to drain $service." >&2; exit 1 ;;
esac
state="${VPS_ROOT:-/srv/delino}/state/$service"
exec 9>"$state.lock"
flock --wait 60 9
filter="label=io.delino.service=$service"
ids="$(docker ps --all --quiet --filter "$filter")"
if [[ -z "$ids" && "$service" == delidev-api && ! -e "$state.current" ]]; then
  echo "No predecessor for the first DeliDev deployment."
  exit 0
fi
if [[ ! "$ids" =~ ^[a-f0-9]+$ || ! -s "$state.current" ]]; then
  echo "Expected one recorded VPS predecessor for $service." >&2
  exit 1
fi
image="$(docker inspect --format '{{.Config.Image}}' "$ids")"
if [[ "$image" != "$(head -n 1 "$state.current")" || ! "$image" =~ @sha256:[a-f0-9]{64}$ ]]; then
  echo "Unexpected predecessor image for $service." >&2
  exit 1
fi
echo "Draining $service container $ids at $image."
docker update --restart=no "$ids" >/dev/null
docker stop --time "$timeout" "$ids" >/dev/null
remaining="$(docker ps --quiet --filter "$filter")"
[[ -z "$remaining" && "$(docker inspect --format '{{.State.Status}}' "$ids")" == exited ]]
