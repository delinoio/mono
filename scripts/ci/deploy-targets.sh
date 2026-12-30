#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Deploy loops of `.github/workflows/deploy.yml`. Each deployable is uploaded
# in plan order, and the stale-plan check runs right before each upload, so a
# changeset that is withdrawn or released elsewhere while an earlier target
# deploys or this target builds stops the upload.
#
# Usage:
#   deploy-targets.sh servers        # SERVERS: plan servers JSON
#   deploy-targets.sh build-static-sites  # SITES; run without deploy secrets
#   deploy-targets.sh pack-static-sites   # SITES; packs the site outputs into
#                                         # $RUNNER_TEMP/static-sites.tar.gz
#   deploy-targets.sh unpack-static-sites # SITES; unpacks the planned outputs
#                                         # of that artifact into SITES_ROOT
#   deploy-targets.sh static-sites   # SITES: plan static sites JSON
#
# Environment:
#   SHA                  deployed revision.
#   CHANGESET_PLAN_FILE  path to the revision-bound changeset plan JSON.
#   RUNNER_TEMP          directory with the `servers/<imageName>.tar.gz` images
#                        that `build-servers` saved as `<imageName>:<SHA>`, and
#                        room for scratch files.
#   VPS_REGISTRY     container registry repository prefix for `servers`,
#                        for example `ghcr.io/<owner>/<repository>`.
#                        The job must be logged in to the registry.
#   FLY_<SERVICE>_TOKEN  app-scoped deploy token, e.g. FLY_ACCOUNTS_API_TOKEN.
#   VPS_SSH_CONFIG   SSH client configuration file for VPS services that
#                        defines the host alias `vps`.
#   VPS_DEPLOY       remote deploy script that runs on the VPS
#                        (default scripts/ci/vps-deploy.sh).
#   SERVER_ENV       command that prints the env file of one server for
#                        the Infisical folder `/<package directory>`
#                        (default scripts/ci/infisical-env.sh), with the
#                        environment that it needs.
#   GITHUB_STEP_SUMMARY  optional summary file.
#   DEPLOY_GUARD         stale-plan check command
#                        (default scripts/ci/check-pending-changesets.sh).
#   DEPLOY_PROVIDER      provider helper (default scripts/ci/deploy-provider.sh).
#   BUILD_VARIABLES      JSON object of the mapped GitHub repository
#                        variables (not the whole `vars` context, which can
#                        exceed the limit of one environment string) for
#                        `build-static-sites`. Each site gets the variables
#                        that its `deploy.buildEnv` maps.
#   SITES_ROOT           directory that holds the site outputs for
#                        `static-sites` (default: the working directory). The
#                        workflow unpacks the build artifact outside the
#                        checkout and points this at it.
#                        `unpack-static-sites` requires it and unpacks
#                        `$RUNNER_TEMP/static-sites/static-sites.tar.gz` into it.
#   Plus the environment of the stale-plan check and the provider helper.
set -euo pipefail

if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
  echo "::error::$0 needs Bash 4.4 or newer, not $BASH_VERSION." >&2
  exit 2
fi

here="$(CDPATH='' cd -- "$(dirname "$0")" && pwd)"
guard="${DEPLOY_GUARD:-$here/check-pending-changesets.sh}"
provider="${DEPLOY_PROVIDER:-$here/deploy-provider.sh}"
remote_deploy="${VPS_DEPLOY:-$here/vps-deploy.sh}"
server_env="${SERVER_ENV:-$here/infisical-env.sh}"
summary="${GITHUB_STEP_SUMMARY:-/dev/null}"

# Requires a nonempty JSON array of objects that have every given field, so
# a missing or malformed plan output cannot pass as "nothing to deploy".
require_targets() {
  local label="$1" json="$2"
  shift 2
  if ! jq -es --args 'length == 1 and (.[0] | type == "array" and length > 0 and all(.[]; type == "object" and (. as $o | $ARGS.positional | all(. as $k | $o[$k] | type == "string" and length > 0))))' "$@" <<< "$json" > /dev/null 2>&1; then
    echo "::error::$label is not a nonempty list of deployables: ${json:-<empty>}" >&2
    exit 1
  fi
}

# Prints the tab-separated rows of a validated plan, one per deployable, from
# a jq program that ends in `@tsv`. The rows are materialized before any
# deploy loop starts, so a jq failure cannot end a loop early with a zero
# status, which a process substitution (`done < <(jq ...)`) would allow
# because its exit status is lost. The row count must equal the plan length,
# so a producer that exits 0 after a truncated list also stops the run.
plan_rows() {
  local label="$1" json="$2" program="$3" expected rows count
  if ! expected="$(jq -e 'length' <<< "$json" 2> /dev/null)" || [[ ! "$expected" =~ ^[1-9][0-9]*$ ]]; then
    echo "::error::$label is not a nonempty list of deployables: ${json:-<empty>}" >&2
    return 1
  fi
  if ! rows="$(jq -r "$program" <<< "$json")"; then
    echo "::error::jq failed to list the deployables of $label; stopping before any of them is used." >&2
    return 1
  fi
  count=0
  if [[ -n "$rows" ]]; then
    count="$(printf '%s\n' "$rows" | wc -l)"
    count="${count//[[:space:]]/}"
  fi
  if (( count != expected )); then
    echo "::error::jq listed $count of $expected deployables of $label; stopping before any of them is used." >&2
    return 1
  fi
  printf '%s\n' "$rows"
}

check_plan() {
  CHANGESET_PLAN_FILE="${CHANGESET_PLAN_FILE:-}" "$guard" < /dev/null
}

# Prints the single manifest digest from Docker's push completion line and
# sends the full push output to the job log.
push_image_digest() {
  local ref="$1" output reported status=0
  local completion='^([^[:space:]]+): digest: (sha256:[0-9a-f]{64}) size: [0-9]+[[:space:]]*$'
  output="$(docker push "$ref" < /dev/null)" || status=$?
  printf '%s\n' "$output" >&2
  if (( status != 0 )); then
    echo "::error::Docker push failed for $ref." >&2
    return "$status"
  fi
  reported="$(awk '$2 == "digest:"' <<< "$output")" || return 1
  if [[ ! "$reported" =~ $completion || "${BASH_REMATCH[1]}" != "${ref##*:}" ]]; then
    echo "::error::Docker push for $ref did not report exactly one valid manifest digest." >&2
    return 1
  fi
  printf '%s\n' "${BASH_REMATCH[2]}"
}

# GHCR can report a freshly pushed manifest as missing. Until registries guarantee
# immediate visibility, retry only the lookup and discard failed attempts'
# stdout so that only a successful response reaches the digest checks.
inspect_manifest() {
  local ref="$1" delay manifest
  for delay in 0 2 4 8 16; do
    if (( delay > 0 )); then
      echo "::warning::Manifest lookup for $ref failed. Retrying in ${delay}s." >&2
      sleep "$delay" || return 1
    fi
    if manifest="$(docker buildx imagetools inspect "$ref" --format '{{json .Manifest}}' < /dev/null)"; then
      printf '%s\n' "$manifest"
      return 0
    fi
  done
  echo "::error::Could not inspect $ref after 5 attempts." >&2
  return 1
}

# Pushes each server image to the registry, reads the configuration of the
# server from Infisical and waits for the selected provider to report health.
# `vps-deploy.sh` waits for the health check on the VPS, so its exit code is
# the verdict.
#
# The env file reaches the VPS inside the SSH session and never as a process
# argument or a file on the runner disk: the remote shell reads one assignment
# of `vps_env_payload` (the base64 env file) and then the deploy script from
# standard input. The variable is not exported. The seventh argument names the
# SHA-256 digest of the env file, which `vps-deploy.sh` checks before it
# stores the snapshot. The fourth argument is the `hostnames` field of the
# plan: every host name of the server, comma-separated, the primary first.
deploy_servers() {
  require_targets SERVERS "${SERVERS:-}" target name imageName dir version service hostnames port upstreamProtocol udpPorts
  if [[ ! "${VPS_REGISTRY:-}" =~ ^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+$ ]]; then
    echo "::error::VPS_REGISTRY is not a registry repository prefix: ${VPS_REGISTRY:-<empty>}" >&2
    exit 1
  fi
  if ! jq -e 'all(.[]; .target == "vps" or
      (.target == "fly" and .udpPorts == "none" and .service == .imageName and
        (.service | test("\\A[a-z0-9][a-z0-9-]*-api\\z"))))' <<< "$SERVERS" > /dev/null; then
    echo "::error::Invalid server deployment target." >&2
    exit 1
  fi
  # The registry push precedes the last stale-plan check for either target.
  source "$here/changeset-plan.sh"
  validate_changeset_plan
  echo "## Servers" >> "$summary"
  local name image_name dir version service hostnames port protocol udp_ports ref pushed digest image origins
  local env_content env_digest env_payload rows target token_key destination repository token
  rows="$(plan_rows SERVERS "$SERVERS" '.[] | [.name, .imageName, .dir, .version, .service, .hostnames, .port, .upstreamProtocol, .udpPorts, .target] | @tsv')" || exit 1
  while IFS=$'\t' read -r -u 3 name image_name dir version service hostnames port protocol udp_ports target; do
    if [[ "$target" == fly ]]; then
      token_key="FLY_${service^^}_TOKEN"
      token_key="${token_key//-/_}"
      if [[ -z "${!token_key:-}" ]]; then
        echo "::error::The servers environment has no $token_key secret." >&2
        exit 1
      fi
    elif [[ ! -f "${VPS_SSH_CONFIG:-}" ]]; then
      echo "::error::VPS_SSH_CONFIG is not an SSH client configuration file: ${VPS_SSH_CONFIG:-<empty>}" >&2
      exit 1
    fi
  done 3<<< "$rows"

  while IFS=$'\t' read -r -u 3 name image_name dir version service hostnames port protocol udp_ports target; do
    echo "::group::Deploy $name@$version to $target service $service"
    # Read the configuration first, so that a missing or invalid secret stops
    # the run before the image push. The Infisical folder mirrors the package
    # directory, as in development.
    env_content="$("$server_env" "/$dir" < /dev/null)"
    # Command substitution removes the final line feed; every line of the env
    # file ends with one.
    env_digest="sha256:$(printf '%s\n' "$env_content" | sha256sum | cut -d ' ' -f 1)"
    docker load --quiet --input "$RUNNER_TEMP/servers/$image_name.tar.gz" < /dev/null
    if [[ "$target" == fly && "$service" == sandrun-api ]]; then
      # Fly has no legacy VPS state or compatibility probe container.
      # Require all current recovery capabilities before replacing SandRun.
      if ! docker image inspect "$image_name:$SHA" --format '{{json .Config.Labels}}' < /dev/null |
        jq -e '."io.delino.sandrun.ownsand-removal" == "rollback-guard-v1" and
          ."io.delino.sandrun.cursor-start" == "reservation-v1" and
          ."io.delino.sandrun.surplus-claims" == "recovery-v1" and
          ."io.delino.sandrun.renewal-recovery" == "durable-v1"' > /dev/null; then
        echo "::error::SandRun image lacks required Fly recovery capabilities." >&2
        exit 1
      fi
    fi
    repository="$VPS_REGISTRY/$service"
    ref="$repository:$SHA"
    docker tag "$image_name:$SHA" "$ref" < /dev/null
    pushed="$(push_image_digest "$ref")" || exit 1
    if [[ "$target" == fly ]]; then
      # A new GHCR package starts private. Publish the same build to the
      # app's Fly registry so its first Machine can start without GHCR access.
      token_key="FLY_${service^^}_TOKEN"
      token_key="${token_key//-/_}"
      token="${!token_key}"
      repository="registry.fly.io/delino-$service"
      ref="$repository:$SHA"
      # Docker's password is the token without the HTTP authorization scheme.
      docker login registry.fly.io --username x --password-stdin <<< "${token#FlyV1 }"
      docker tag "$image_name:$SHA" "$ref" < /dev/null
      pushed="$(push_image_digest "$ref")" || exit 1
    fi
    ref="$repository@$pushed"
    # Fly reports the running platform manifest. An index can also include
    # BuildKit attestations, so only a unique linux/amd64 image can match.
    digest="$(inspect_manifest "$ref" \
      | jq -rs --arg pushed "$pushed" --arg target "$target" '
          if length != 1 or .[0].digest != $pushed then
            error("expected the pushed manifest digest \($pushed)")
          else .[0] end
          | if $target == "fly" and has("manifests") then
            [.manifests[] | select(.platform.os == "linux" and .platform.architecture == "amd64")]
            | if length == 1 then .[0].digest else error("expected one linux/amd64 manifest") end
          else $pushed end')"
    if [[ ! "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
      echo "::error::The registry returned no digest for $ref: ${digest:-<empty>}" >&2
      exit 1
    fi
    image="$repository@$digest"
    check_plan
    if [[ "$target" == fly ]]; then
      printf '%s\n' "$env_content" | FLY_API_TOKEN="$token" \
        node "$here/fly-deploy.mjs" "$service" "$port" "$protocol" "$image"
      destination="Fly app \`delino-$service\`"
    else
      env_payload="$(printf '%s\n' "$env_content" | base64 -w 0)"
      # Base64 has no quote, so the single-quoted assignment holds it verbatim.
      { printf "vps_env_payload='%s'\n" "$env_payload"; cat "$remote_deploy"; } |
        ssh -F "$VPS_SSH_CONFIG" vps bash -s -- \
          "$service" "$image" "$port" "$hostnames" "$protocol" "$udp_ports" "$env_digest"
      env_payload=""
      destination="VPS service \`$service\`"
    fi
    env_content=""
    echo "::endgroup::"
    # `hostnames` is the comma-separated list of the plan, the primary first.
    origins="\`https://${hostnames//,/\`, \`https://}\`"
    echo "- $name@$version: $destination at $origins, image \`$image\`, env snapshot \`$env_digest\`" >> "$summary"
  done 3<<< "$rows"
}

# Prints the build environment of one site as NUL-terminated `NAME=value`
# entries: each `deploy.buildEnv` entry with the value of the repository
# variable that it names. Fails with one error that names every missing or
# blank variable, so a production site is never built without, for example,
# its sign-in configuration. GitHub variable names are case-insensitive. A
# blank value (empty, or only characters that JavaScript `String.prototype.trim`
# removes) counts as missing, because the consoles trim such a value and then
# treat the setting as unconfigured. The value itself is passed on unchanged.
site_build_env() {
  local name="$1" variables="$2" missing
  missing="$(jq -r --arg name "$name" --argjson vars "$variables" '
    ($vars | with_entries(.key |= ascii_upcase)) as $v
    | .[] | select(.name == $name) | (.buildEnv // {}) | to_entries[]
    | select(($v[.value | ascii_upcase] | type) != "string"
        or ($v[.value | ascii_upcase] | test("[^\t\n\u000b\f\r \u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000\ufeff]") | not)
        or ($v[.value | ascii_upcase] | contains("\u0000")))
    | "\(.key) (repository variable \(.value))"' <<< "$SITES" | paste -sd, -)"
  if [[ -n "$missing" ]]; then
    echo "::error::The build of $name needs repository variables that are not set, are blank or contain NUL: ${missing//,/, }" >&2
    return 1
  fi
  jq -j --arg name "$name" --argjson vars "$variables" '
    ($vars | with_entries(.key |= ascii_upcase)) as $v
    | .[] | select(.name == $name) | (.buildEnv // {}) | to_entries[]
    | "\(.key)=\($v[.value | ascii_upcase])\u0000"' <<< "$SITES"
}

# Builds every site in plan order. The workflow runs this in a step without
# deploy secrets, because the build runs third-party plugins.
build_static_sites() {
  require_targets SITES "${SITES:-}" name version project output
  local variables="${BUILD_VARIABLES:-}"
  [[ -n "$variables" ]] || variables='{}'
  # Slurp the input: without `-s`, jq checks every JSON value but reports only
  # the last one, so `{} {}` or `false {}` would pass and then fail later in
  # `site_build_env` once the site loop has started.
  if ! jq -e -s 'length == 1 and (.[0] | type == "object" and all(.[]; type == "string"))' <<< "$variables" > /dev/null 2>&1; then
    echo "::error::BUILD_VARIABLES is not a JSON object of strings." >&2
    exit 1
  fi
  local name version project output build_env rows
  local -a env_args
  rows="$(plan_rows SITES "$SITES" '.[] | [.name, .version, .project, .output] | @tsv')" || exit 1
  while IFS=$'\t' read -r -u 3 name version project output; do
    echo "::group::Build $name@$version"
    build_env="$RUNNER_TEMP/build-env-$project"
    site_build_env "$name" "$variables" > "$build_env"
    mapfile -d '' -t env_args < "$build_env"
    rm -f -- "$build_env"
    if (( ${#env_args[@]} > 0 )); then
      echo "Build variables: $(printf '%s\n' "${env_args[@]%%=*}" | paste -sd, -)"
    fi
    # Every name starts with `PUBLIC_` (the planner checks it), so `env`
    # never reads an entry as an option or a command.
    env "${env_args[@]}" pnpm exec turbo run build --filter="$name" < /dev/null
    if [[ ! -d "$output" ]]; then
      echo "::error::The build of $name produced no $output directory."
      exit 1
    fi
    # Reject unsupported entries here, before the artifact exists and before
    # `deploy-servers` can start: `deploy-static-sites` runs the same check on
    # the downloaded copy, but only after the servers are deployed, so a late
    # failure would leave a partial deployment. Wrangler follows symlinks, and
    # special files have no place in a site.
    local unexpected
    unexpected="$(find "$output" ! -type f ! -type d -print)"
    if [[ -n "$unexpected" ]]; then
      echo "::error::The build output of $name contains entries that are not regular files or directories: ${unexpected//$'\n'/, }"
      exit 1
    fi
    echo "::endgroup::"
  done 3<<< "$rows"
}

# Prints the planned output directory of every site, one per line. The list
# is complete or the function fails, so an archive never omits a planned site.
static_site_outputs() {
  require_targets SITES "${SITES:-}" name version project output
  plan_rows SITES "$SITES" '.[] | [.output] | @tsv'
}

# Packs the built outputs into the artifact of the build job. The list is read
# completely before `tar` starts, so a failed listing writes no archive.
pack_static_sites() {
  local rows
  local -a outputs
  rows="$(static_site_outputs)" || exit 1
  mapfile -t outputs <<< "$rows"
  tar -czf "$RUNNER_TEMP/static-sites.tar.gz" -- "${outputs[@]}"
}

# Unpacks only the planned output directories of the build artifact, outside
# the checkout, so that the artifact cannot replace a script that the deploy
# step runs with the deploy secrets.
unpack_static_sites() {
  local rows unexpected
  local sites_root="${SITES_ROOT:?SITES_ROOT is not set}"
  local -a outputs
  rows="$(static_site_outputs)" || exit 1
  mapfile -t outputs <<< "$rows"
  mkdir -p "$sites_root"
  tar -xzf "$RUNNER_TEMP/static-sites/static-sites.tar.gz" \
    -C "$sites_root" --no-same-owner --no-same-permissions -- "${outputs[@]}"
  # Accept only regular files and directories: Wrangler follows symlinks, so a
  # link could publish files from outside the build output, and special files
  # have no place in a site.
  unexpected="$(find "$sites_root" ! -type f ! -type d -print)"
  if [[ -n "$unexpected" ]]; then
    echo "::error::The build output contains entries that are not regular files or directories: ${unexpected//$'\n'/, }"
    exit 1
  fi
}

deploy_static_sites() {
  require_targets SITES "${SITES:-}" name version project output
  echo "## Static sites" >> "$summary"
  local name version project output result id rows health_status
  local sites_root="${SITES_ROOT:-.}"
  rows="$(plan_rows SITES "$SITES" '.[] | [.name, .version, .project, .output] | @tsv')" || exit 1
  while IFS=$'\t' read -r -u 3 name version project output; do
    echo "::group::Deploy $name@$version to Cloudflare Pages project $project"
    output="$sites_root/$output"
    if [[ ! -d "$output" ]]; then
      echo "::error::$output of $name was not built; run build-static-sites first."
      exit 1
    fi
    if [[ "$project" == "console" ]]; then
      if ! health_status="$(curl \
        --fail --silent --show-error \
        --connect-timeout 5 --max-time 10 \
        --write-out '%{http_code}' --output /dev/null \
        https://sandcrew.api.delino.io/healthz)" ||
        [[ ! "$health_status" =~ ^2[0-9]{2}$ ]]; then
        echo "::error::SandCrew control plane health check failed; refusing to deploy the Console."
        exit 1
      fi
    fi
    result="$RUNNER_TEMP/wrangler-$project.ndjson"
    check_plan
    WRANGLER_OUTPUT_FILE_PATH="$result" pnpm exec wrangler pages deploy "$output" \
      --project-name "$project" --branch main --commit-hash "$SHA" \
      --commit-message "$name@$version" < /dev/null
    # Wrangler exits 0 also when it cannot determine the final status; wait
    # until the deploy stage of the deployment succeeds.
    id="$("$provider" pages-id "$result")"
    DEPLOY_POLL_INTERVAL="${DEPLOY_POLL_INTERVAL:-5}" "$provider" wait-pages "$project" "$id"
    echo "::endgroup::"
    echo "- $name@$version: Cloudflare Pages project \`$project\`, deployment \`$id\`" >> "$summary"
  done 3<<< "$rows"
}

case "${1:-}" in
  servers) deploy_servers ;;
  build-static-sites) build_static_sites ;;
  pack-static-sites) pack_static_sites ;;
  unpack-static-sites) unpack_static_sites ;;
  static-sites) deploy_static_sites ;;
  *)
    echo "usage: $0 servers | build-static-sites | pack-static-sites | unpack-static-sites | static-sites" >&2
    exit 2
    ;;
esac
