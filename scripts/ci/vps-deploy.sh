#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Replaces the container of one server on the shared VPS.
# `deploy-targets.sh servers` runs this script on the VPS as the `deploy`
# user over SSH, with the script on standard input:
#
#   { printf "vps_env_payload='%s'\n" <base64 env file>; cat vps-deploy.sh; } |
#     ssh <vps> bash -s -- <service> <image> <port> <hostnames> \
#       <upstream-protocol> <udp-ports> <env>
#
# A maintainer rolls a service back without the payload line:
#
#   ssh <vps> bash -s -- <service> <image> <port> <hostnames> \
#     <upstream-protocol> <udp-ports> [<env>] < vps-deploy.sh
#
# with the image (first line) and the env snapshot (second line, when there
# is one) of the previous deployment (`/srv/delino/state/<service>.previous`)
# and the other values from the `deploy` field of the server's package.json
# at the revision that built that image, not at the current checkout (see
# docs/repository-workflow-contract.md).
#
# Env snapshots: the configuration of every deployment from the workflow is an
# env snapshot, `env/<service>/<hex>.env`, named after the SHA-256 digest
# (`sha256:<hex>`) of its content. The workflow reads it from Infisical and
# sends it as the base64 value of `vps_env_payload`, an unexported shell
# variable that the line before the script assigns. The script decodes it under
# the service lock, checks the digest of the seventh argument and the format
# (`NAME=value` lines, no `ADDR`), and stores the snapshot with mode 0600.
# Without a payload, the snapshot of the seventh argument must exist already,
# as for a rollback. The state files record the image and the env snapshot
# together, and after the route switch the script deletes every snapshot of
# the service that neither `<service>.current` nor `<service>.previous` names.
# Without the seventh argument, the script uses the env file
# `env/<service>.env` that a maintainer keeps by hand.
#
# A lock file `state/<service>.lock` (`flock`) serializes deployments and
# rollbacks of one service: a second run waits until the first one ends.
# A second lock file `state/.proxy.lock` serializes the route change and the
# proxy reload of every service: a reload applies the whole shared Caddyfile,
# so two runs that interleave could restore a route that another run replaced.
#
# Steps: read a fresh deployment identifier, pull the image by digest, start a
# new container next to the running one under its own unique network alias (it
# does not join the alias of the running one), wait until `GET /healthz`
# returns a success status, then take the proxy lock and check readiness
# again before writing the reverse proxy route and reloading the proxy.
# Stop the old container after the reload. The proxy route selects it until the
# reload succeeds, so a container that is starting or unhealthy never receives
# a request. A failure before the proxy reload removes the new container, so
# the old one keeps serving. After the reload the replacement is the deployed
# image: the script records it in the state files first, and then stops and
# removes the old containers and the images that they ran (a different image
# than the replacement). A failed stop or removal makes the script exit
# non-zero and name the container, but the state files already name the
# replacement. A failed image removal is only logged. The exit code is the deployment verdict.
#
# A service that publishes UDP host ports cannot run next to its replacement,
# because only one container can publish a host port. For such a service the
# script creates the replacement, stops the running containers to free the
# ports, and only then starts the replacement and waits for its health check.
# The service does not answer between the stop and the route switch. When the
# replacement fails to start, fails its health check or Caddy rejects the
# route, the script removes it and restarts the containers stopped for UDP.
# An unresolved route switch keeps the replacement running and the prior
# containers stopped, so only the replacement can hold the UDP ports.
#
# On `SIGTERM`, `SIGINT` or `SIGHUP`, the script cleans up an HTTP-only
# replacement from launch through the readiness check under the proxy lock.
# For UDP, cleanup starts at creation. The previous containers keep serving
# during creation. Once the stop phase begins, the handler also restarts the
# previous containers. The handler holds the service lock and exits with
# 128 plus the signal number. Bash runs the trap after the foreground command
# returns. A Docker stop, `curl` or `flock` can wait
# up to its configured timeout. `SIGKILL` cannot be caught and can leave
# the UDP containers stopped. For both HTTP-only and UDP deployments,
# the script defers these signals during the route switch and image-state
# publication. When the reload succeeds, the script records the state and
# exits with the signal status before cleanup. When Caddy rejects the route,
# the script restores the route file, removes the replacement and restarts
# the containers it stopped for UDP. An unresolved switch retains the
# installed route and backup and exits without publishing state or cleanup.
# A write to closed SSH output raises `SIGPIPE`. The script redirects both
# output streams to /dev/null. If it detects the disconnect before the Caddy
# load request, it restores any staged route and runs pre-switch recovery.
# After the request starts, it defers the signal until it handles the result.
# During outgoing cleanup it finishes the cleanup before returning 141.
#
# Every deployment reads a fresh identifier under the service lock, before it
# runs any `docker` command: a UUID that the kernel generates for each read
# (`/proc/sys/kernel/random/uuid`), without its hyphens (32 lowercase hex
# characters). The container name is `<service>-<UTC timestamp>-<last 12 digest
# characters>-<identifier>` and the network alias is the first 30 characters of
# the service name (without a trailing hyphen), a hyphen and the identifier, so
# the alias is a DNS label of at most 63 characters. The clock second and the
# digest do not make a name unique: a retry of the same image within the same
# second would otherwise get the name of the serving container, and so would
# a service with the same long name prefix on the shared network. When the
# identifier cannot be read or is not 32 hex characters, the script fails before
# it changes a container, the route or the state files. As a second guard, it
# fails the same way when a container with the new name already exists, so that
# the cleanup of a failed start, which removes a container by name, can only
# ever remove a container that this run created. For HTTP-only deployments,
# it also fails before startup when the new alias is already in use.
#
# Arguments:
#   service   VPS service name: container name prefix, label value and
#             env file name. A deployment by an earlier version of this
#             script also used it as the network alias of the reverse proxy
#             upstream; the first deployment with this version switches the
#             route away from that alias.
#   image     image reference pinned by digest (`<repository>@sha256:<hex>`).
#   port      port that the server listens on inside the container. The
#             script sets `ADDR=:<port>`.
#   hostnames public host names that the reverse proxy routes to the
#             service, comma-separated, the primary host name first. One
#             site of the proxy lists them all. A single host name is a
#             valid list.
#   upstream-protocol
#             protocol from the reverse proxy to the container: `http1`
#             (HTTP/1.1) or `h2c` (HTTP/2 without TLS, for bidirectional
#             streams).
#   udp-ports UDP ports that the VPS publishes on the same host ports, as
#             a comma-separated list, or `none`.
#   env       optional SHA-256 digest of the env snapshot (`sha256:<hex>`).
#             Without it, the script uses `env/<service>.env`.
#
# Environment (defaults match `scripts/vps/provision.sh`):
#   VPS_ROOT            state directory (default /srv/delino).
#   VPS_NETWORK         Docker network of the proxy and the servers
#                           (default delino).
#   VPS_PROXY           reverse proxy container name (default caddy).
#   VPS_ID_SOURCE       file that yields a fresh UUID on every read (default
#                           /proc/sys/kernel/random/uuid). Tests replace it.
#   VPS_HEALTH_TIMEOUT  whole decimal seconds to wait for the health check,
#                           from 0 to 9223372036 (unset or empty: 120).
#                           Inspections, probes and retries share this deadline.
#                           The check under the proxy lock has one attempt and
#                           a separate deadline capped at five seconds.
#   VPS_STOP_TIMEOUT    seconds between SIGTERM and SIGKILL. Accounts API
#                           and Ownsand API default to 60 and SandRun API
#                           defaults to 80 for outgoing containers and failed
#                           replacements.
#                           Overrides for these services accept whole decimal
#                           seconds from the service default to 9223372036.
#                           Other services default to 30 for outgoing containers.
#   VPS_LOCK_TIMEOUT    seconds to wait for a running deployment of the
#                           same service to finish before the script gives up
#                           without a change (default 600).
#   VPS_PROXY_LOCK_TIMEOUT
#                           seconds to wait for another service to finish its
#                           route change and proxy reload before the script
#                           gives up without changing the route (default: the
#                           value of VPS_LOCK_TIMEOUT).
set -euo pipefail

# The whole script is one function that the last line calls with standard
# input from /dev/null. `bash -s` reads the script from standard input while
# it runs, so a command that read standard input would consume the rest of
# the script.
main() {
  if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
    echo "::error::vps-deploy.sh needs Bash 4.4 or newer, not $BASH_VERSION." >&2
    exit 2
  fi
  if ! command -v flock > /dev/null; then
    echo "::error::vps-deploy.sh needs flock (util-linux) for the deployment lock." >&2
    exit 2
  fi
  if (( $# != 6 && $# != 7 )); then
    echo "usage: vps-deploy.sh <service> <image> <port> <hostnames> <upstream-protocol> <udp-ports> [<env>]" >&2
    exit 2
  fi
  local service="$1" image="$2" port="$3" hostnames="$4" protocol="$5" udp_ports="$6" env_ref="${7:-}"
  # Keep the payload out of every child process, also in case a caller
  # exported it.
  local env_payload="${vps_env_payload:-}"
  unset vps_env_payload
  # The planner already checks these values; check them again, because they
  # become file names, container names and proxy configuration here.
  # A DNS label has at most 63 characters, as in the planner's host check.
  local label='[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?'
  if [[ ! "$service" =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]]; then
    fail "the service name ${service@Q} is not valid."
  fi
  if [[ ! "$image" =~ ^[a-z0-9][a-z0-9._:/-]*@sha256:[0-9a-f]{64}$ ]]; then
    fail "the image ${image@Q} is not a reference pinned by digest."
  fi
  if [[ ! "$port" =~ ^[1-9][0-9]{3,4}$ ]] || (( port < 1024 || port > 65535 )); then
    fail "the port ${port@Q} is not a number from 1024 to 65535."
  fi
  # A comma-separated list of host names, the primary one first. A leading,
  # trailing or doubled comma is an empty host name. Check the whole argument
  # before `read` splits it, because `read` stops at the first line feed.
  if [[ -z "$hostnames" || "$hostnames" == ,* || "$hostnames" == *, || "$hostnames" == *,,* ]]; then
    fail "the host names ${hostnames@Q} contain an empty host name."
  fi
  if [[ ! "$hostnames" =~ ^[a-z0-9.,-]+$ ]]; then
    fail "the host names ${hostnames@Q} are not a comma-separated list of host names."
  fi
  local hostname
  local -a hostname_list
  local -A seen_hostname=()
  IFS=, read -r -a hostname_list <<< "$hostnames"
  for hostname in "${hostname_list[@]}"; do
    if [[ ! "$hostname" =~ ^$label(\.$label)+$ ]] || (( ${#hostname} > 253 )); then
      fail "the host name ${hostname@Q} is not valid."
    fi
    if [[ -n "${seen_hostname[$hostname]:-}" ]]; then
      fail "the host name $hostname is listed twice."
    fi
    seen_hostname[$hostname]=1
  done
  # The public origins of the service, for log lines.
  local origins="https://${hostnames//,/, https://}"
  if [[ "$protocol" != http1 && "$protocol" != h2c ]]; then
    fail "the upstream protocol ${protocol@Q} is not http1 or h2c."
  fi
  if (( $# == 7 )) && [[ ! "$env_ref" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    fail "the env snapshot ${env_ref@Q} is not a SHA-256 digest (sha256:<hex>)."
  fi
  if [[ -z "$env_ref" && -n "$env_payload" ]]; then
    fail "an env payload needs the SHA-256 digest of the env snapshot as the seventh argument."
  fi
  # Each UDP port is published on the same host port: `--publish <p>:<p>/udp`.
  local -a publish=()
  if [[ "$udp_ports" != none ]]; then
    if [[ ! "$udp_ports" =~ ^[0-9]+(,[0-9]+)*$ ]]; then
      fail "the UDP ports ${udp_ports@Q} are not a comma-separated list of ports or none."
    fi
    local -A seen=()
    local udp_port
    local -a udp_list
    IFS=, read -r -a udp_list <<< "$udp_ports"
    for udp_port in "${udp_list[@]}"; do
      if [[ ! "$udp_port" =~ ^[1-9][0-9]{3,4}$ ]] || (( udp_port < 1024 || udp_port > 65535 )); then
        fail "the UDP port ${udp_port@Q} is not a number from 1024 to 65535."
      fi
      if [[ -n "${seen[$udp_port]:-}" ]]; then
        fail "the UDP port $udp_port is listed twice."
      fi
      seen[$udp_port]=1
      publish+=(--publish "$udp_port:$udp_port/udp")
    done
  fi

  local root="${VPS_ROOT:-/srv/delino}"
  local network="${VPS_NETWORK:-delino}"
  local proxy="${VPS_PROXY:-caddy}"
  local health_timeout="${VPS_HEALTH_TIMEOUT:-120}"
  # Limit the capture before arithmetic and discard leading zeros so Bash
  # always reads the timeout as decimal.
  if [[ ! "$health_timeout" =~ ^0*([1-9][0-9]{0,9}|0)$ ]] ||
    (( BASH_REMATCH[1] > 9223372036 )); then
    fail "VPS_HEALTH_TIMEOUT must be a whole number of seconds from 0 to 9223372036."
  fi
  health_timeout="${BASH_REMATCH[1]}"
  local stop_timeout="${VPS_STOP_TIMEOUT:-30}"
  local replacement_stop_timeout=""
  local minimum_stop_timeout=""
  case "$service" in
    accounts-api) minimum_stop_timeout=60 ;;
    # Ownsand API shutdown runs in sequence: a 10 s worker flush, a 10 s HTTP
    # drain, a 10 s usage drain and flush and 5 s of telemetry shutdown. That
    # is about 35 s plus lease release, so 60 s leaves margin over Docker's 30 s.
    ownsand-api) minimum_stop_timeout=60 ;;
    sandrun-api) minimum_stop_timeout=80 ;;
  esac
  if [[ -n "$minimum_stop_timeout" ]]; then
    stop_timeout="${VPS_STOP_TIMEOUT-$minimum_stop_timeout}"
    # Capture decimal digits without leading zeros for Bash and Docker. The
    # upper bound keeps Docker's conversion to a nanosecond duration in range.
    if [[ ! "$stop_timeout" =~ ^0*([1-9][0-9]{0,9})$ ]] ||
      (( BASH_REMATCH[1] < minimum_stop_timeout || BASH_REMATCH[1] > 9223372036 )); then
      fail "VPS_STOP_TIMEOUT for $service must be a whole number of seconds from $minimum_stop_timeout to 9223372036."
    fi
    stop_timeout="${BASH_REMATCH[1]}"
    replacement_stop_timeout="$stop_timeout"
  fi
  if ! command -v timeout > /dev/null || [[ ! -r /proc/uptime ]]; then
    fail "vps-deploy.sh needs GNU coreutils timeout and /proc/uptime for the health-check deadline."
  fi
  if ! command -v python3 > /dev/null; then
    fail "vps-deploy.sh needs python3 to read the active proxy configuration."
  fi
  local lock_timeout="${VPS_LOCK_TIMEOUT:-600}"
  local proxy_lock_timeout="${VPS_PROXY_LOCK_TIMEOUT:-$lock_timeout}"
  local id_source="${VPS_ID_SOURCE:-/proc/sys/kernel/random/uuid}"
  local env_file="$root/env/$service.env"
  local snapshots="$root/env/$service"
  local site="$root/caddy/sites/$service.caddy"
  local state="$root/state/$service"

  if [[ -n "$env_ref" ]]; then
    env_file="$snapshots/${env_ref#sha256:}.env"
    if ! command -v sha256sum > /dev/null || ! command -v base64 > /dev/null; then
      fail "vps-deploy.sh needs sha256sum and base64 (GNU coreutils) for the env snapshot."
    fi
  else
    if [[ ! -f "$env_file" ]]; then
      fail "$env_file does not exist. Create it with the service configuration before the first deployment, or deploy with an env snapshot."
    fi
    # The script owns the listen address, so that the proxy route and the
    # process agree on the port.
    if grep -Eq '^[[:space:]]*ADDR=' "$env_file"; then
      fail "$env_file sets ADDR. Remove it; the deployment sets ADDR=:$port."
    fi
  fi

  # One deployment of a service at a time. A deployment from the workflow and
  # a rollback that a maintainer runs by hand both run this script on the
  # VPS, so they take the same lock. Without it, one run could stop and
  # remove the container that the route of the other run names, and both runs
  # would write the same route staging and backup files. The lock belongs to
  # the open file description of the file descriptor below and the kernel
  # releases it when the script exits, however it ends.
  mkdir -p "$root/state" || fail "could not create the state directory $root/state."
  local lock_fd
  { exec {lock_fd}> "$state.lock"; } 2> /dev/null || fail "could not open the lock file $state.lock."
  if ! flock --wait "$lock_timeout" "$lock_fd"; then
    fail "another deployment of $service held $state.lock for $lock_timeout seconds; nothing was changed. Run the deployment again when it has finished."
  fi

  # The deployment identifier makes the container name and the network alias
  # unique. Read it before the first `docker` command, so that a failure
  # changes nothing. The redirect error of a missing file is silenced because
  # the message below names the file.
  local deployment_id=""
  # `read` returns non-zero for a last line without a newline but still sets
  # the variable, so a non-empty value counts as read.
  { [[ -r "$id_source" ]] && { IFS= read -r deployment_id < "$id_source" || [[ -n "$deployment_id" ]]; }; } 2> /dev/null ||
    fail "could not read the deployment identifier from $id_source; nothing was changed."
  deployment_id="${deployment_id//-/}"
  deployment_id="${deployment_id,,}"
  if [[ ! "$deployment_id" =~ ^[0-9a-f]{32}$ ]]; then
    fail "$id_source did not yield a UUID; nothing was changed."
  fi
  if [[ -n "$env_ref" ]]; then
    store_env_snapshot "$snapshots" "${env_ref#sha256:}" "$env_payload" "$deployment_id" "$port"
    env_payload=""
  fi

  echo "Pull $image"
  docker pull --quiet "$image"

  # Read the list into a variable first: a failure inside a process
  # substitution would not stop the script, and the deployment would then
  # leave the previous containers running next to the new one.
  local old_ids
  old_ids="$(docker ps --all --quiet --filter "label=io.delino.service=$service")" ||
    fail "could not list the existing containers of $service; no replacement was started."
  local -a old=()
  local old_id
  while IFS= read -r old_id; do
    if [[ -n "$old_id" ]]; then
      old+=("$old_id")
    fi
  done <<< "$old_ids"
  local new upstream
  new="$service-$(date -u +%Y%m%d%H%M%S)-${image: -12}-$deployment_id"
  upstream="$(upstream_alias "$service" "$deployment_id")"
  # The identifier makes a duplicate name practically impossible, but a failed
  # `docker run` or `docker create` is followed by a removal by name. Refuse
  # to start when the name is taken (a frozen identifier source, or a
  # container that was created by hand), so that the removal can only ever
  # name a container of this run. The caller holds the service lock, so no
  # other deployment of the service creates a container meanwhile.
  local taken
  taken="$(docker ps --all --quiet --filter "name=^/$new\$")" ||
    fail "could not check whether a container named $new exists; nothing was changed."
  if [[ -n "$taken" ]]; then
    fail "a container named $new already exists; nothing was changed."
  fi
  # Reject an occupied alias for HTTP-only and UDP deployments alike, before
  # any `docker create`, `docker run` or `docker stop`: a UDP deployment
  # stops the serving containers to free the host ports, so a rejection after
  # that point would leave the service without a server.
  check_network_inventory alias "$network" "$upstream" "${old[@]}"
  local sandrun_kind="" sandrun_status="" sandrun_cancel=""
  local -a sandrun_probes=()
  if [[ "$service" == sandrun-api ]]; then
    (( ${#publish[@]} == 0 )) || fail "SandRun rollback requires an HTTP-only deployment."
    local sandrun_kind_status=0
    sandrun_kind="$(sandrun_image_kind "$state.removal-images" "$image")" || sandrun_kind_status=$?
    if (( sandrun_kind_status == 2 )); then
      fail "SandRun target $image ignores Cursor start reservations (it lacks io.delino.sandrun.cursor-start=reservation-v1), so a lease handoff could start a second program for the same claim; the route was not changed."
    elif (( sandrun_kind_status != 0 )); then
      fail "SandRun target $image has no verified OwnSand removal capability; the route was not changed."
    fi
    # A target without durable Cursor start reservations or surplus claim
    # recovery would lose state that the database retains. Name the probes it
    # needs before anything starts, because a legacy image cannot run them.
    local sandrun_probe_list
    sandrun_probe_list="$(sandrun_pending_probes "$image")" ||
      fail "could not read the SandRun capability labels of $image; the route was not changed."
    local sandrun_probe_name
    while IFS= read -r sandrun_probe_name; do
      if [[ -n "$sandrun_probe_name" ]]; then
        sandrun_probes+=("$sandrun_probe_name")
      fi
    done <<< "$sandrun_probe_list"
  fi
  local previous_serving="the previous container keeps serving"
  # Use the same inventory for the OwnSand preflight and UDP recovery.
  local -a running=()
  if (( ${#publish[@]} > 0 )) || [[ "$service" == ownsand-api ]]; then
    local running_ids running_id
    running_ids="$(docker ps --quiet --filter "label=io.delino.service=$service")" ||
      fail "could not list the running containers of $service; no replacement was started."
    while IFS= read -r running_id; do
      if [[ -n "$running_id" ]]; then
        running+=("$running_id")
      fi
    done <<< "$running_ids"
  fi
  if [[ "$service" == ownsand-api ]]; then
    ownsand_unlink_preflight "$state" "$image" "${running[@]}"
  fi
  # The replacement takes no `--network-alias "$service"`. The running
  # container keeps that alias (and the route still names it), and Docker DNS
  # would hand out the replacement address with the shared alias while the
  # replacement still starts or fails its health check. The route switches to
  # the unique alias only after the health check passed.
  local -a create=(--name "$new"
    --network "$network" --network-alias "$upstream"
    --label "io.delino.service=$service" --label "io.delino.image=$image"
    --label "io.delino.env-snapshot=${env_ref:-none}"
    --restart unless-stopped
    --env-file "$env_file" --env "ADDR=:$port"
    "${publish[@]}"
    "$image")
  # The name check passed. The trap expands the restart list when it runs.
  # Keep the list empty through creation so cleanup touches only the
  # replacement. For UDP, fill the list when the stop phase begins.
  local -a stopped=()
  local proxy_lock_fd="" udp_route_unestablished="" udp_replacement_retained=""
  trap 'interrupted TERM "$new" "$replacement_stop_timeout" "${stopped[@]}"' TERM
  trap 'interrupted INT "$new" "$replacement_stop_timeout" "${stopped[@]}"' INT
  trap 'interrupted HUP "$new" "$replacement_stop_timeout" "${stopped[@]}"' HUP
  trap 'silence_output; interrupted PIPE "$new" "$replacement_stop_timeout" "${stopped[@]}"' PIPE
  if (( ${#publish[@]} == 0 )); then
    if (( ${#sandrun_probes[@]} > 0 )); then
      # The target lacks a capability that retained database state may need.
      # Create it without starting it, so that its database settings can be
      # compared with a running guard-capable container, which then probes the
      # state. A rejected target never runs.
      echo "Create $new as $upstream"
      if ! docker create "${create[@]}" > /dev/null; then
        discard_replacement "$new" "$replacement_stop_timeout"
        fail "$new was not created; $previous_serving."
      fi
      local pending_driver="" pending_probe pending_result pending_failure=""
      if ! pending_driver="$(sandrun_rollback_driver "$sandrun_kind" "$new" "${old[@]}")"; then
        discard_replacement "$new" "$replacement_stop_timeout"
        fail "could not verify a running SandRun rollback guard, matching database settings and, for a pre-lease image, disabled legacy recovery; $previous_serving."
      fi
      for pending_probe in "${sandrun_probes[@]}"; do
        pending_result=""
        pending_result="$(sandrun_guard "$pending_driver" "$pending_probe")" || true
        if [[ "$pending_result" != clear ]]; then
          pending_failure="$(sandrun_pending_failure "$pending_probe" "$image" "$pending_result")"
          break
        fi
      done
      if [[ -n "$pending_failure" ]]; then
        discard_replacement "$new" "$replacement_stop_timeout"
        fail "$pending_failure. The route was not changed and $previous_serving."
      fi
      echo "Start $new"
      if ! docker start "$new" > /dev/null; then
        discard_replacement "$new" "$replacement_stop_timeout"
        fail "$new did not start; $previous_serving."
      fi
    else
      echo "Start $new as $upstream"
      # A failed `docker run` can leave a created container that did not start
      # (for example an OCI runtime or entrypoint error). `set -e` would end the
      # script before any cleanup, so the call is an `if` operand.
      if ! docker run --detach "${create[@]}" > /dev/null; then
        discard_replacement "$new" "$replacement_stop_timeout"
        fail "$new did not start; $previous_serving."
      fi
    fi
    if ! wait_healthy "$new" "$network" "$port" "$health_timeout"; then
      discard_replacement "$new" "$replacement_stop_timeout"
      fail "$new did not pass the health check; $previous_serving."
    fi
  else
    echo "Create $new as $upstream with the UDP ports $udp_ports"
    # No container is stopped yet, so the previous containers keep serving.
    if ! docker create "${create[@]}" > /dev/null; then
      discard_replacement "$new" "$replacement_stop_timeout"
      fail "$new was not created; the previous containers keep serving."
    fi
    # A previous unresolved switch can leave the container that the live route
    # names stopped while a later replacement runs. A definitive failure must
    # restore that container, because it is the one the route still serves.
    local routed_stopped=""
    if (( ${#old[@]} > ${#running[@]} )); then
      if routed_stopped="$(resolve_routed_container "$proxy" "$network" "$service" "$hostnames" "${old[@]}")"; then
        for running_id in "${running[@]}"; do
          if [[ "$running_id" == "$routed_stopped" ]]; then routed_stopped=""; fi
        done
      else
        routed_stopped=""
        udp_route_unestablished=yes
        echo "::warning::could not establish which previous container of $service the live route names." >&2
      fi
    fi
    # A stopped routed OwnSand predecessor was not part of the preflight, which
    # checks only running containers. A failed replacement may already have
    # written NULL-account pending unlinks, so an unverified predecessor stays
    # stopped: the documented recovery has no automatic fallback for it.
    if [[ -n "$routed_stopped" && "$service" == ownsand-api ]]; then
      local routed_reference routed_status=0
      ownsand_unlink_container_check "$state.pending-unlink-compatible-images" "$routed_stopped" routed_reference || routed_status=$?
      if (( routed_status != 0 )); then
        echo "::warning::the stopped container $routed_stopped that the live route of $service names has no verified nullable pending unlink support (status $routed_status); a failed deployment does not start it." >&2
        routed_stopped=""
      fi
    fi
    stopped=("${running[@]}")
    if [[ -n "$routed_stopped" ]]; then
      echo "The live route of $service names the stopped container $routed_stopped; a failed deployment restores it."
      stopped=("$routed_stopped" "${running[@]}")
    fi
    for running_id in "${running[@]}"; do
      echo "Stop the previous container $running_id to free the UDP ports"
      if ! docker stop --time "$stop_timeout" "$running_id" > /dev/null; then
        local replaced="the replacement was removed and the previous containers were started again."
        if ! docker rm --force "$new" > /dev/null; then
          echo "::error::docker rm failed for the replacement $new; it was not removed." >&2
          udp_replacement_retained="$new"
          replaced="the replacement $new could not be removed and remains; the previous containers were started again."
        fi
        fail_udp_deployment "docker stop failed for the previous container $running_id" \
          "$replaced" "${stopped[@]}"
      fi
    done
    # Every container that held the UDP ports is stopped now, and a restarted
    # one would take them from the routed container again.
    if [[ -n "$routed_stopped" ]]; then stopped=("$routed_stopped"); fi
    echo "Start $new"
    if ! docker start "$new" > /dev/null || ! wait_healthy "$new" "$network" "$port" "$health_timeout"; then
      discard_replacement "$new" "$replacement_stop_timeout"
      fail_udp_deployment "$new did not start or did not pass the health check" \
        "the previous containers were started again." "${stopped[@]}"
    fi
  fi

  if [[ -n "$sandrun_kind" ]]; then
    local guard="$new" action=status
    local -a guard_args=()
    if [[ "$sandrun_kind" != guard ]]; then
      if ! guard="$(sandrun_rollback_driver "$sandrun_kind" "$new" "${old[@]}")"; then
        discard_replacement "$new" "$replacement_stop_timeout"
        fail "could not verify a running SandRun rollback guard, matching database settings and, for a pre-lease image, disabled legacy recovery; $previous_serving."
      fi
    fi
    if [[ "$sandrun_kind" == pre-lease ]]; then
      action=fence
      guard_args=("$deployment_id")
      # Arm cleanup before the database call: a lost reply can hide a commit.
      # Use a literal trap because errexit may unwind main before EXIT runs.
      printf -v sandrun_cancel 'sandrun_cancel_fence %q %q' "$guard" "$deployment_id"
      trap "$sandrun_cancel" EXIT
    fi
    if ! sandrun_status="$(sandrun_guard "$guard" "$action" "${guard_args[@]}")" ||
      [[ "$sandrun_kind" == pre-lease && "$sandrun_status" != ready ]] ||
      [[ "$sandrun_kind" == lease && "$sandrun_status" != open ]] ||
      [[ "$sandrun_kind" == guard && "$sandrun_status" != open && "$sandrun_status" != fenced ]]; then
      # These outcomes are reported only after the fence transaction aborts.
      if [[ "$sandrun_status" == tokens-remain || "$sandrun_status" == drain-incomplete ]]; then trap - EXIT; fi
      sandrun_guard_failure "$sandrun_status"
      discard_replacement "$new" "$replacement_stop_timeout"
      fail "the route of $service was not switched; $previous_serving."
    fi
  fi

  # Deployments and provisioning share the proxy lock because each switch
  # applies the whole Caddyfile. Take it after the service lock. The startup
  # result can go stale while waiting for this lock, so check once more while
  # the pre-switch traps and the SandRun fence cancellation are still active.
  local live_deployment=""
  local output_closed="" route_load_started=""
  local pending_signal="" route_result=1 failure="the route of $service was not switched"
  if acquire_proxy_lock "$root/state/.proxy.lock" "$proxy_lock_timeout" "$service" proxy_lock_fd; then
    local recheck_timeout=$((health_timeout < 5 ? health_timeout : 5))
    if wait_healthy "$new" "$network" "$port" "$recheck_timeout" once; then
      trap 'pending_signal=TERM' TERM
      trap 'pending_signal=INT' INT
      trap 'pending_signal=HUP' HUP
      trap 'silence_output; output_closed=yes; pending_signal=PIPE' PIPE
      route_result=0
      # From the first possible route write, retain the fence unless Caddy's
      # result proves that the replacement did not take over.
      if [[ -n "$sandrun_cancel" ]]; then trap - EXIT; fi
      write_route "$site" "$service" "$upstream" "$port" "$hostnames" "$proxy" "$protocol" "$deployment_id" \
        "$network" "$snapshots" "$root/env/$service.env" live_deployment "$new" "$recheck_timeout" "${old[@]}" ||
        route_result=$?
      if [[ -n "$sandrun_cancel" && "$route_result" == 1 ]]; then trap "$sandrun_cancel" EXIT; fi
    else
      failure="$new did not pass the health check before the route switch"
    fi
    exec {proxy_lock_fd}>&-
    proxy_lock_fd=""
  fi
  if (( route_result != 0 && route_result != 1 )); then
    fail "the route switch for $service is unresolved. Retained $new and the previous containers, the installed route and its backups. Image state and container cleanup were skipped. Retry the deployment or rollback after Caddy's admin API is available."
  fi
  if (( route_result == 1 )); then
    if [[ -n "$output_closed" && -z "$route_load_started" ]]; then
      interrupted PIPE "$new" "$replacement_stop_timeout" "${stopped[@]}"
    fi
    discard_replacement "$new" "$replacement_stop_timeout"
    # An unverified route with no container to restart still means that
    # nothing is confirmed to serve.
    if (( ${#stopped[@]} > 0 )) || [[ -n "$udp_route_unestablished" ]]; then
      fail_udp_deployment "$failure" "the previous containers were started again." "${stopped[@]}"
    fi
    fail "$failure; $previous_serving."
  fi

  # The proxy routes to the replacement now, so it is the deployed image.
  # Record it before the cleanup: a failed cleanup must not leave the state
  # files naming the image that the route no longer serves.
  record_state "$state" "$image" "$env_ref" "$live_deployment" || fail "the route of $service now serves $image, but the state files $state.current and $state.previous were not updated."
  prune_env_snapshots "$snapshots" "$state"
  trap - TERM INT HUP
  trap 'silence_output; output_closed=yes' PIPE
  if [[ -n "$pending_signal" ]]; then
    local previous_status="any running previous containers keep running"
    if (( ${#publish[@]} > 0 )); then
      previous_status="the previous containers stay stopped"
    fi
    echo "::error::received SIG$pending_signal during the route switch or image-state publication. The route of $service serves $new, $previous_status, and cleanup was skipped. Deploy the same image again to finish the cleanup." >&2 || true
    exit $((128 + $(signal_number "$pending_signal")))
  fi

  local -a failed=()
  # Image references of the removed old containers, and of the old containers
  # that are still there because their stop or removal failed.
  # An empty reference (an unreadable image) is never recorded; it is not a
  # valid array key.
  local -a superseded=()
  local -A in_use=() seen_image=()
  local id old_image
  for id in "${old[@]}"; do
    # Read the image before the removal. The reference is what the container
    # was created from (a digest reference for every deployment of this
    # script). A failed read only skips the image cleanup of this container.
    if ! old_image="$(docker inspect --format '{{.Config.Image}}' "$id")"; then
      echo "Could not read the image of the previous container $id; its image stays." >&2 || true
      old_image=""
    fi
    echo "Stop the previous container $id" || true
    if ! docker stop --time "$stop_timeout" "$id" > /dev/null; then
      echo "::error::docker stop failed for the previous container $id." >&2 || true
      failed+=("docker stop $id")
      if [[ -n "$old_image" ]]; then in_use[$old_image]=1; fi
      continue
    fi
    if ! docker rm "$id" > /dev/null; then
      echo "::error::docker rm failed for the previous container $id." >&2 || true
      failed+=("docker rm $id")
      if [[ -n "$old_image" ]]; then in_use[$old_image]=1; fi
      continue
    fi
    if [[ -n "$old_image" && -z "${seen_image[$old_image]:-}" ]]; then
      seen_image[$old_image]=1
      superseded+=("$old_image")
    fi
  done
  # Removes the image of every removed old container, once per reference and
  # only when no old container that is still there uses it, and not when it is
  # the image of the replacement (a retry of the same image). The prune below
  # does not remove them: an image that was pulled by digest has no tag, and
  # the containerd image store (the default of a fresh Docker Engine 29) does
  # not count it as dangling. A failed removal is only logged: the replacement
  # already serves and the state files name it.
  for old_image in "${superseded[@]}"; do
    if [[ "$old_image" == "$image" || -n "${in_use[$old_image]:-}" ]]; then
      continue
    fi
    echo "Remove the previous image $old_image" || true
    if ! docker image rm "$old_image" > /dev/null; then
      echo "docker image rm failed for the previous image $old_image; it stays on the VPS." >&2 || true
    fi
  done
  # Removes images that no container uses any more and that are dangling. A
  # rollback pulls the previous image from the registry again.
  docker image prune --force > /dev/null || true
  if (( ${#failed[@]} > 0 )); then
    fail "the replacement $new already serves $service as $image, but the cleanup of the previous containers failed (${failed[*]}). Remove them by hand, or deploy the same image again to retry."
  fi
  if [[ "$sandrun_kind" == guard && "$sandrun_status" == fenced ]]; then
    if ! sandrun_guard "$new" resume > /dev/null; then
      fail "SandRun switched to $image, but could not reopen OwnSand teardown admission. Deploy the same image again."
    fi
  fi
  echo "$service runs $image behind $origins" || true
  if [[ -n "$output_closed" ]]; then
    exit $((128 + $(signal_number PIPE)))
  fi
}

fail() {
  echo "::error::$1" >&2 || true
  exit 1
}

# Verify the pulled immutable reference (or an existing container's image
# ID). Builds before the label require a reviewed digest and capability.
sandrun_guard_image() {
  docker image inspect --format '{{index .Config.Labels "io.delino.sandrun.ownsand-removal"}}' "$1" 2>/dev/null
}

# The second immutable label proves that the build recovers a pending Cursor
# program start (the saved exec ID) on lease handoff. A guard build without it
# would start a second program for the same claim, so reject it. Return 2 so
# the caller can report that cause.
sandrun_cursor_start_image() {
  docker image inspect --format '{{index .Config.Labels "io.delino.sandrun.cursor-start"}}' "$1" 2>/dev/null
}

# The third immutable label proves that the build recovers a retained GitHub
# surplus claim (migration 00016) instead of deleting the check that holds it.
sandrun_surplus_claims_image() {
  docker image inspect --format '{{index .Config.Labels "io.delino.sandrun.surplus-claims"}}' "$1" 2>/dev/null
}

# The fourth immutable label proves that the build keeps a pending vendor
# renewal marker (pending_agent_claims.renewal, migration 00022) durable and
# settles it through lease recovery. An older guard build reconciles only its
# in-memory admission map, so it cannot settle a persisted marker.
sandrun_renewal_recovery_image() {
  docker image inspect --format '{{index .Config.Labels "io.delino.sandrun.renewal-recovery"}}' "$1" 2>/dev/null
}

# Print the rollback guard probes that a target needs, one per line: one for
# each retained database state that the target cannot recover. A build without
# durable Cursor start reservations ignores a saved exec ID, a build without
# surplus claim recovery deletes a check that retains a claim, and a build
# without durable renewal recovery cannot settle a persisted vendor renewal
# marker. Every pre-guard (allowlisted) build lacks all three labels. The
# probes run through a running guard-capable container, because the target
# cannot run them.
sandrun_pending_probes() {
  local image="$1" cursor_start surplus_claims renewal_recovery
  cursor_start="$(sandrun_cursor_start_image "$image")" || return 1
  surplus_claims="$(sandrun_surplus_claims_image "$image")" || return 1
  renewal_recovery="$(sandrun_renewal_recovery_image "$image")" || return 1
  if [[ "$cursor_start" != reservation-v1 ]]; then echo pending-cursor-start; fi
  if [[ "$surplus_claims" != recovery-v1 ]]; then echo pending-surplus-claims; fi
  if [[ "$renewal_recovery" != durable-v1 ]]; then echo pending-renewal-recovery; fi
}

# Describe a failed probe on stdout. "pending" proves retained state. Any other
# result leaves the state unverified, which also rejects the target.
sandrun_pending_failure() {
  local probe="$1" image="$2" result="$3" state label
  case "$probe" in
    pending-cursor-start)
      state="a pending Cursor program start" label="io.delino.sandrun.cursor-start=reservation-v1" ;;
    pending-renewal-recovery)
      state="a persisted vendor renewal marker" label="io.delino.sandrun.renewal-recovery=durable-v1" ;;
    *)
      state="a retained GitHub surplus claim" label="io.delino.sandrun.surplus-claims=recovery-v1" ;;
  esac
  if [[ "$result" == pending ]]; then
    echo "SandRun target $image cannot recover $state (it lacks $label), and the database still holds one"
  else
    echo "SandRun could not verify in the target database whether $state exists, and $image lacks $label"
  fi
}

sandrun_image_kind() {
  local allowlist="$1" image="$2" capability cursor_start
  capability="$(sandrun_guard_image "$image")" || return 1
  if [[ "$capability" == rollback-guard-v1 ]]; then
    cursor_start="$(sandrun_cursor_start_image "$image")" || return 1
    [[ "$cursor_start" == reservation-v1 ]] || return 2
    echo guard
  elif [[ -z "$capability" && -f "$allowlist" ]]; then
    local pre_lease=0 lease=0
    if grep -Fxq -- "pre-lease $image" "$allowlist"; then pre_lease=1; fi
    if grep -Fxq -- "lease $image" "$allowlist"; then lease=1; fi
    case "$pre_lease:$lease" in
      1:0) echo pre-lease ;;
      0:1) echo lease ;;
      *) return 1 ;;
    esac
  else
    return 1
  fi
}

# Old binaries cannot run the guard. Use a running guard-capable container
# only after comparing its effective database settings with the target and
# every other running SandRun container. Keep settings inside the pipeline.
sandrun_rollback_driver() {
  local kind="$1" replacement="$2" id info status image_id capability driver=""
  shift 2
  local -a containers=("$replacement")
  for id in "$@"; do
    info="$(docker inspect --format '{{.State.Status}} {{.Image}}' "$id" 2>/dev/null)" || return 1
    read -r status image_id <<< "$info"
    case "$status" in
      exited|created|dead) continue ;;
      running) ;;
      *) return 1 ;;
    esac
    containers+=("$id")
    [[ "$image_id" =~ ^sha256:[0-9a-f]{64}$ ]] || return 1
    capability="$(sandrun_guard_image "$image_id")" || return 1
    if [[ "$capability" == rollback-guard-v1 ]]; then driver="$id"; fi
  done
  [[ -n "$driver" ]] || return 1
  docker inspect --format '{{json .Config.Env}}' "${containers[@]}" 2>/dev/null |
    python3 -c '
import json
import sys

kind, count = sys.argv[1], int(sys.argv[2])
def database_settings(line):
    settings = {}
    legacy_key = "RECLAIM_LEGACY_OWNSAND_REMOVALS"
    for entry in json.loads(line):
        key, sep, value = entry.partition("=")
        if key in ("DATABASE_URL", "DIRECT_DATABASE_URL", legacy_key) or key.startswith("PG"):
            if not sep or key in settings:
                raise ValueError
            settings[key] = value
    if not settings.get("DATABASE_URL", "").strip():
        raise ValueError
    legacy = settings.pop(legacy_key, "").strip()
    if kind == "pre-lease" and legacy not in ("", "0", "f", "F", "false", "False", "FALSE"):
        raise ValueError
    return settings

try:
    configs = [database_settings(line) for line in sys.stdin]
    same_database = len(configs) == count and all(config == configs[0] for config in configs)
except (TypeError, ValueError, AttributeError):
    same_database = False
sys.exit(0 if same_database else 1)
' "$kind" "${#containers[@]}" ||
    return 1
  echo "$driver"
}

sandrun_guard() {
  local container="$1"
  shift
  timeout --signal=KILL 25s docker exec "$container" /usr/local/bin/sandrun-api ownsand-rollback "$@" 2>/dev/null
}

sandrun_cancel_fence() {
  if ! sandrun_guard "$1" cancel "$2" > /dev/null; then
    echo "::error::could not confirm that SandRun teardown admission was restored. Deploy a guard-capable image to recover." >&2
  fi
}

sandrun_guard_failure() {
  case "$1" in
    tokens-remain)
      echo "::error::SandRun rollback blocked by an unfinished OwnSand removal (live or expired). Retry removal on a lease-aware image." >&2 ;;
    drain-incomplete)
      echo "::error::SandRun rollback could not drain in-flight OwnSand removal claim writers." >&2 ;;
    fenced)
      echo "::error::SandRun teardown admission is fenced. Deploy a guard-capable image to reopen it." >&2 ;;
    *)
      echo "::error::SandRun could not verify OwnSand removal state in the target database." >&2 ;;
  esac
}

# An unlabelled build needs an exact registry digest reviewed by an operator.
# For a running container, bind that digest to the actual image ID before
# trusting it. A container's configured image reference alone is insufficient.
ownsand_unlink_image() {
  local allowlist="$1" reference="$2" image="$3" capability reviewed_id
  capability="$(docker image inspect --format '{{index .Config.Labels "io.delino.ownsand.pending-unlinks"}}' "$image")" ||
    return 1
  if [[ "$capability" == nullable-account-v1 ]]; then
    return 0
  fi
  [[ -z "$capability" && "$reference" =~ ^[a-z0-9][a-z0-9._:/-]*@sha256:[0-9a-f]{64}$ && -f "$allowlist" ]] &&
    grep -Fxq -- "$reference" "$allowlist" || return 1
  if [[ "$reference" != "$image" ]]; then
    reviewed_id="$(docker image inspect --format '{{.Id}}' "$reference")" || return 1
    [[ "$reviewed_id" == "$image" ]] || return 1
  fi
}

# Checks one existing OwnSand container. Returns 0 when its image supports
# nullable pending unlinks, 1 when it does not and 2 when Docker cannot inspect
# it. The third argument names the variable that receives its image reference.
ownsand_unlink_container_check() {
  local allowlist="$1" id="$2"
  local -n container_reference="$3"
  local details image_id
  details="$(docker inspect --format '{{.Config.Image}} {{.Image}}' "$id")" || return 2
  read -r container_reference image_id <<< "$details"
  [[ "$image_id" =~ ^sha256:[0-9a-f]{64}$ ]] || return 1
  ownsand_unlink_image "$allowlist" "$container_reference" "$image_id" || return 1
}

# Even a failed replacement can apply migration 0012 and write NULL account
# IDs. Check the target and every running fallback before creating a
# replacement or stopping a container. A readiness check cannot detect an
# older worker that repeatedly selects rows it cannot scan.
ownsand_unlink_preflight() {
  local state="$1" target="$2"
  shift 2
  local allowlist="$state.pending-unlink-compatible-images"
  local id reference status
  ownsand_unlink_image "$allowlist" "$target" "$target" ||
    fail "OwnSand target $target has no verified nullable pending unlink support; no replacement was started."
  for id in "$@"; do
    status=0
    ownsand_unlink_container_check "$allowlist" "$id" reference || status=$?
    case "$status" in
      0) ;;
      2) fail "could not inspect OwnSand fallback container $id; no replacement was started." ;;
      *) fail "OwnSand fallback container $id ($reference) has no verified nullable pending unlink support; no replacement was started." ;;
    esac
  done
}

# Prints the ID, from the listed IDs, of the container that the live Caddy
# route of the deployment names. The route is the one site whose host matcher
# lists any of the comma-separated host names, so a retry that changes the
# primary host name and keeps the old one as an alias still finds the route
# that the earlier deployment installed. It prints nothing when no route serves
# any of the host names. It fails when more than one route serves them, or when
# the route, the container or its service label cannot be verified. Arguments:
# proxy, network, service, host names, IDs.
resolve_routed_container() {
  local proxy="$1" network="$2" service="$3" hostnames="$4"
  shift 4
  local live
  live="$(proxy_admin "$proxy" no --fail)" || return 1
  local inspected
  inspected="$(timeout --signal=KILL 25s docker inspect --type container "$@")" || return 1
  printf '%s\0%s' "$live" "$inspected" | python3 -c '
import json
import sys

network, service, hostnames, *ids = sys.argv[1:]
live, inspected = sys.stdin.read().split("\0")
try:
    routes = []
    for server in json.loads(live)["apps"]["http"]["servers"].values():
        routes.extend(server.get("routes", []))
    wanted = set(hostnames.split(","))
    sites = [route for route in routes if wanted & set(route["match"][0]["host"])]
    if not sites:
        sys.exit(0)
    [site] = sites
    [subroute] = site["handle"]
    [route] = subroute["routes"]
    [proxy] = route["handle"]
    [upstream] = proxy["upstreams"]
    host = upstream["dial"].rsplit(":", 1)[0].lower()
    matches = []
    for container in json.loads(inspected):
        endpoint = container["NetworkSettings"]["Networks"].get(network) or {}
        names = [container["Name"].removeprefix("/"), *(endpoint.get("Aliases") or []), *(endpoint.get("DNSNames") or [])]
        if host in {name.lower() for name in names}:
            matches.append(container)
    [container] = matches
    if (container["Config"]["Labels"] or {}).get("io.delino.service") != service:
        raise ValueError
    [selected] = [i for i in ids if container["Id"].startswith(i) or i.startswith(container["Id"])]
except (KeyError, TypeError, ValueError, AttributeError, IndexError):
    sys.exit(1)
print(selected)
' "$network" "$service" "$hostnames" "$@"
}

# Starts the previous containers again after a failed replacement of a
# service with UDP ports. It attempts every restart and returns failure
# with the IDs of any containers Docker could not start.
restart_previous() {
  local -n restart_failures="$1"
  shift
  local id
  for id in "$@"; do
    echo "Start the previous container $id again"
    if ! docker start "$id" > /dev/null; then
      echo "::error::docker start failed for the previous container $id; $id does not serve until it is started by hand." >&2
      restart_failures+=("$id")
    fi
  done
  (( ${#restart_failures[@]} == 0 ))
}

fail_udp_deployment() {
  local reason="$1" restored="$2"
  shift 2
  local -a failed_restarts=()
  restart_previous failed_restarts "$@" || true
  local incomplete
  incomplete="$(udp_incomplete_detail "${failed_restarts[@]}")"
  if [[ -z "$incomplete" ]]; then
    fail "$reason; $restored"
  fi
  if (( $# == 0 )) && [[ -n "${udp_route_unestablished:-}" ]]; then
    incomplete+=" No previous container was started, so no container of the service is confirmed to serve."
  fi
  # `udp_replacement_retained` belongs to main: it names a replacement that a
  # failed removal left behind. The caller's restored text covers it when the
  # recovery completed.
  if [[ -n "${udp_replacement_retained:-}" ]]; then
    incomplete+=" The replacement $udp_replacement_retained could not be removed and remains; remove it by hand."
  fi
  fail "$reason; UDP recovery incomplete. $incomplete"
}

# Prints what a UDP recovery could not restore, or nothing when it finished.
# `udp_route_unestablished` belongs to main: it is set when the container that
# the live route names could not be established.
udp_incomplete_detail() {
  local detail=""
  if (( $# > 0 )); then
    detail="Failed to start previous containers: $*."
  fi
  if [[ -n "${udp_route_unestablished:-}" ]]; then
    detail+="${detail:+ }Could not establish the routed container of the service; check which previous container the live route names and start it by hand."
  fi
  printf '%s' "$detail"
}

# Prints the number of a signal name that the deploy script traps.
signal_number() {
  case "$1" in
    HUP) echo 1 ;;
    INT) echo 2 ;;
    PIPE) echo 13 ;;
    *) echo 15 ;;
  esac
}

# Subsequent recovery commands must be able to write even when SSH is gone.
# The failed log write still returns nonzero after this trap, so logs during
# recovery, state publication and outgoing cleanup cannot control errexit.
silence_output() {
  exec > /dev/null 2>&1
}

# Handles signals before the route switch. The arguments are the signal name,
# the replacement, its stop timeout and, after the UDP stop phase begins,
# the containers that were running. The handler releases the proxy lock if
# held. It ignores further signals while it discards the replacement and
# restarts any previous containers passed by the caller.
# Starting a container that already runs is a no-op, so recovery also works
# partway through the UDP stop loop. The handler exits with 128 plus the
# signal number.
interrupted() {
  local name="$1" replacement="$2" stop_timeout="$3"
  shift 3
  trap '' TERM INT HUP
  trap silence_output PIPE
  if [[ -n "$proxy_lock_fd" ]]; then exec {proxy_lock_fd}>&-; fi
  echo "::error::received SIG$name before the route of the service switched; cleaning up the replacement $replacement." >&2 || true
  discard_replacement "$replacement" "$stop_timeout"
  local -a failed_restarts=()
  restart_previous failed_restarts "$@" || true
  local incomplete
  incomplete="$(udp_incomplete_detail "${failed_restarts[@]}")"
  if [[ -n "$incomplete" ]]; then
    echo "::error::UDP recovery incomplete. $incomplete" >&2 || true
  fi
  exit $((128 + $(signal_number "$name")))
}

# Publish the former live deployment before any container or snapshot cleanup.
# With no live predecessor, or when retrying the live image and snapshot, keep
# a distinct recorded current deployment as the rollback target.
#
# The sidecar `<state>.transition` closes one gap of that rule. The predecessor
# is published before the new current deployment, so a failed current write
# leaves `<state>.previous` naming the real predecessor (B) while
# `<state>.current` still names an older deployment (A). The retry then finds
# the route serving the deployed image, so its live predecessor is the
# deployment itself, and the fallback would replace B with A. Before it writes
# either state file, an attempt with a live predecessor records the deployment
# and that predecessor in the sidecar. A retry of the same deployment takes the
# predecessor from the sidecar, and a completed write removes it. A retry
# without a sidecar (the route switch happened but this function never ran)
# still falls back to the recorded current deployment. The sidecar is never
# read for another deployment, and the next attempt with a live predecessor
# replaces it.
record_state() {
  local state="$1" image="$2" env_ref="$3" predecessor="$4" deployed="$2"
  local transition="$state.transition" recorded prefix
  if [[ -n "$env_ref" ]]; then
    deployed+=$'\n'"$env_ref"
  fi
  prefix="deployed"$'\n'"$deployed"$'\n'"predecessor"$'\n'
  if [[ -z "$predecessor" || "$predecessor" == "$deployed" ]]; then
    predecessor=""
    if [[ -f "$transition" ]]; then
      recorded="$(< "$transition")" || return 1
      if [[ "$recorded" == "$prefix"* ]]; then
        predecessor="${recorded#"$prefix"}"
      fi
    fi
    if [[ -z "$predecessor" && -f "$state.current" ]]; then
      predecessor="$(< "$state.current")" || return 1
    fi
  else
    printf '%s%s\n' "$prefix" "$predecessor" > "$transition.new" || return 1
    mv -fT -- "$transition.new" "$transition" || return 1
  fi
  if [[ -n "$predecessor" && "$predecessor" != "$deployed" ]]; then
    printf '%s\n' "$predecessor" > "$state.previous.new" || return 1
    mv -fT -- "$state.previous.new" "$state.previous" || return 1
  fi
  printf '%s\n' "$deployed" > "$state.current.new" || return 1
  mv -fT -- "$state.current.new" "$state.current" || return 1
  rm -f -- "$transition" ||
    echo "Could not remove $transition; the next deployment replaces it." >&2 || true
}

# Stores the env snapshot `<dir>/<hex>.env` of a deployment and checks it, or
# only checks it when no payload came with the deployment (a rollback). The
# file name is the SHA-256 digest of the content, so the same configuration
# always has the same snapshot and a changed or truncated file never passes. A
# payload is decoded to a staging file and becomes the snapshot only after the
# checks pass. The caller holds the service lock, so no other run of the
# service writes or deletes a snapshot meanwhile. Fails before any `docker`
# command.
store_env_snapshot() {
  local dir="$1" digest="$2" payload="$3" deployment_id="$4" port="$5"
  local snapshot="$1/$2.env" staged="$1/.$4.env.new" problem
  if [[ ! -d "$dir" ]] && ! (umask 077 && mkdir -- "$dir"); then
    fail "could not create the env snapshot directory $dir; nothing was changed."
  fi
  # A directory that already exists can have a wider mode than a new one.
  chmod 0700 -- "$dir" || fail "could not restrict the access to $dir; nothing was changed."
  if [[ -n "$payload" ]]; then
    if ! (umask 077 && printf '%s' "$payload" | base64 --decode > "$staged"); then
      rm -f -- "$staged"
      fail "the env payload is not valid base64; nothing was changed."
    fi
    if ! problem="$(env_file_problem "$staged" "$digest" "$port")"; then
      rm -f -- "$staged"
      fail "the env payload $problem; nothing was changed."
    fi
    if ! mv -fT -- "$staged" "$snapshot"; then
      rm -f -- "$staged"
      fail "could not store the env snapshot $snapshot; nothing was changed."
    fi
  elif [[ ! -f "$snapshot" ]]; then
    fail "the env snapshot $snapshot does not exist; nothing was changed. Deploy from the workflow, or roll back to a deployment that $dir still holds."
  elif ! problem="$(env_file_problem "$snapshot" "$digest" "$port")"; then
    fail "the env snapshot $snapshot $problem; nothing was changed."
  fi
  chmod 0600 -- "$snapshot" || fail "could not restrict the access to $snapshot; nothing was changed."
}

# Prints the problem of an env snapshot file and returns 1, or returns 0 when
# the file has the SHA-256 digest `$2`, no NUL byte and only `NAME=value` lines. Docker keeps
# the value of such a line as written. A line with only a name would copy the
# variable from the environment of the Docker CLI, so a snapshot allows none,
# and no comment or empty line either. The deployment sets `ADDR`.
env_file_problem() {
  local file="$1" digest="$2" port="$3" actual line number=0
  actual="$(sha256sum < "$file" | cut -d ' ' -f 1)" || actual=""
  if [[ "$actual" != "$digest" ]]; then
    echo "does not match the digest sha256:$digest"
    return 1
  fi
  # `read` drops a NUL byte without notice, so the line checks below cannot see
  # it, while Docker would read the file with it. The message names no value.
  if ! LC_ALL=C tr -d '\0' < "$file" | cmp -s - "$file"; then
    echo "contains a NUL byte"
    return 1
  fi
  while IFS= read -r line || [[ -n "$line" ]]; do
    number=$((number + 1))
    if [[ ! "$line" =~ ^[A-Za-z_][A-Za-z0-9_]*= || "$line" == *$'\r'* ]]; then
      echo "has a line $number that is not a NAME=value line"
      return 1
    fi
    if [[ "$line" == ADDR=* ]]; then
      echo "sets ADDR (the deployment sets ADDR=:$port)"
      return 1
    fi
  done < "$file"
  if (( number == 0 )); then
    echo "is empty"
    return 1
  fi
}

# Deletes the env snapshots that neither `<state>.current` nor
# `<state>.previous` names, and staging files that an interrupted run left, so
# replaced secrets do not stay on the VPS. A running container keeps the
# configuration that Docker copied at creation, so the deletion does not change
# it. A failure is only logged: the replacement already serves. When a state
# file cannot be read, nothing is deleted, so a rollback never loses its
# snapshot.
prune_env_snapshots() {
  local dir="$1" state="$2" file name
  local -a lines
  local -A keep=()
  [[ -d "$dir" ]] || return 0
  for file in "$state.current" "$state.previous"; do
    if [[ -e "$file" ]]; then
      if ! { mapfile -t lines < "$file"; } 2> /dev/null; then
        echo "Could not read $file; the env snapshots of $dir stay." >&2 || true
        return 0
      fi
      for name in "${lines[@]}"; do
        if [[ "$name" =~ ^sha256:([0-9a-f]{64})$ ]]; then
          keep[${BASH_REMATCH[1]}.env]=1
        fi
      done
    fi
  done
  for file in "$dir"/*.env "$dir"/.*.env.new; do
    [[ -e "$file" ]] || continue
    name="${file##*/}"
    if [[ -z "${keep[$name]:-}" ]]; then
      rm -f -- "$file" || echo "Could not remove the unused env snapshot $file." >&2 || true
    fi
  done
}

# Prints the unique network alias of a replacement container. The alias is a
# DNS label, which has at most 63 characters, but a service name can use all of
# them. The alias keeps the first 30 characters of the service name (without a
# trailing hyphen) and appends a hyphen and the 32-character deployment
# identifier, so it is at most 63 characters long and differs in every
# deployment, also between services with the same name prefix.
upstream_alias() {
  local prefix="${1:0:30}" id="$2"
  while [[ "$prefix" == *- ]]; do
    prefix="${prefix%-}"
  done
  echo "$prefix-$id"
}

# Prints the log tail of a replacement that failed, then removes it. A failed
# log read or removal must not hide the deployment failure that the caller
# reports. Return zero explicitly on early returns because a trap can call
# this function after a negated command and inherit its nonzero status.
discard_replacement() {
  local replacement="$1" stop_timeout="$2"
  echo "Last log lines of $replacement:" || true
  docker logs --tail 200 "$replacement" 2>&1 || true
  if [[ -z "$stop_timeout" ]]; then
    docker rm --force "$replacement" > /dev/null || true
    return 0
  fi
  # Accounts and SandRun can start background workers before they serve
  # traffic. If graceful stop fails, leave the container for cleanup.
  if ! docker stop --time "$stop_timeout" "$replacement" > /dev/null; then
    echo "::error::docker stop failed for the replacement $replacement; it was not removed." >&2 || true
    return 0
  fi
  if ! docker rm "$replacement" > /dev/null; then
    echo "::error::docker rm failed for the replacement $replacement." >&2 || true
  fi
}

# Linux reports uptime in hundredths of a second, independent of wall-clock
# changes. Read the same clock for the deadline and every remaining budget.
health_clock() {
  local uptime
  IFS=' ' read -r uptime _ < /proc/uptime || return 1
  printf '%d\n' "$((10#${uptime%.*} * 100 + 10#${uptime#*.}))"
}

# Updates the remaining time in the caller's wait_healthy frame.
health_budget() {
  local now
  now="$(health_clock)" || return 1
  remaining=$((deadline - now))
  (( remaining > 0 ))
}

run_with_health_limit() {
  local duration
  printf -v duration '%d.%02ds' "$(($1 / 100))" "$(($1 % 100))"
  shift
  # Kill the command's process group at the deadline, even if it ignores TERM.
  LC_ALL=C timeout --signal=KILL "$duration" "$@"
}

# Waits for a 2xx response to GET /healthz before one shared deadline.
# The probe connects directly to the bridge address and bypasses host proxies.
# Inspections and retry pauses also use the remaining time. The startup wait
# retries redirects, other non-2xx responses and transport failures. With
# `once`, a failed attempt ends the check. A container that is no longer
# running fails immediately in either case.
wait_healthy() {
  local container="$1" network="$2" port="$3" timeout="$4" mode="${5:-startup}"
  local deadline remaining status address code probe_budget
  deadline="$(health_clock)" || return 1
  deadline=$((deadline + timeout * 100))
  while health_budget; do
    status="$(run_with_health_limit "$remaining" docker inspect --format '{{.State.Status}}' "$container")" ||
      status="unavailable"
    health_budget || break
    if [[ "$status" != running ]]; then
      echo "::error::$container is $status, not running." >&2
      return 1
    fi
    address="$(run_with_health_limit "$remaining" docker inspect --format "{{with index .NetworkSettings.Networks \"$network\"}}{{.IPAddress}}{{end}}" "$container")" ||
      address=""
    health_budget || break
    if [[ -n "$address" ]]; then
      probe_budget=$((remaining < 500 ? remaining : 500))
      if code="$(run_with_health_limit "$probe_budget" curl --disable --silent --show-error --noproxy '*' --output /dev/null \
        --write-out '%{http_code}' --max-time 5 "http://$address:$port/healthz" 2> /dev/null)" &&
        health_budget && [[ "$code" =~ ^2[0-9]{2}$ ]]; then
        echo "$container passed the health check."
        return 0
      fi
    fi
    [[ "$mode" == startup ]] || break
    health_budget || break
    # A deadline kill makes Bash print `Killed` for this pause, so its stderr is
    # discarded. The redirection must apply to a subshell: on the function call,
    # Bash keeps it while it runs a trap that a signal deferred during the sleep,
    # and the diagnostics of `interrupted` are lost.
    ( run_with_health_limit "$remaining" sleep 2 ) 2> /dev/null || break
  done
  echo "::error::$container did not pass the health check within $timeout seconds." >&2
  return 1
}

# Takes the lock that serializes the route changes and proxy reloads of all
# services (see the call in `main`). `$1` is the lock file, `$2` the timeout in
# seconds, `$3` the service name for the message and `$4` the name of the
# variable that receives the file descriptor, which the caller closes to
# release the lock. The kernel also releases it when the script exits. The
# caller evaluates this function as an `if` condition, so every step checks
# its own status. Changes no route file.
acquire_proxy_lock() {
  local lock_file="$1" timeout="$2" service="$3"
  # Give the pre-switch signal handler access to the descriptor during flock.
  local -n fd="$4"
  if ! { exec {fd}> "$lock_file"; } 2> /dev/null; then
    echo "::error::could not open the proxy lock file $lock_file." >&2
    return 1
  fi
  if ! flock --wait "$timeout" "$fd"; then
    echo "::error::another deployment held the proxy lock $lock_file for $timeout seconds; the route of $service was not changed. Run the deployment again when it has finished." >&2
    exec {fd}>&-
    fd=""
    return 1
  fi
}

# Caddy's loopback API is available inside the pinned proxy container. Bound
# both the Docker command and the HTTP request. A timed-out write is ambiguous.
proxy_admin() {
  local proxy="$1" interactive="$2"
  shift 2
  local -a exec_args=()
  if [[ "$interactive" == yes ]]; then exec_args=(-i); fi
  timeout --signal=KILL 25s docker exec "${exec_args[@]}" "$proxy" curl --disable \
    --silent --show-error --noproxy '*' --max-time 20 "$@" http://127.0.0.1:2019/config/
}

# With two configs, check the candidate route and compare the targets outside
# this deployment's hostnames. With one, verify the active route after a lost
# load. Both forms require the route of this deployment to select `dial` with
# the upstream `protocol` (`h2c` or `http`), and the two-config form compares
# the dial and the effective protocol of every other hostname. The two-config
# form prints the live upstream for the incoming hostnames, if present.
# `hostnames` lists the primary host name first.
check_proxy_routes() {
  local hostnames="$1" dial="$2" protocol="$3"
  shift 3
  # The deployment argument names plain HTTP `http1`; Caddy's effective
  # protocol for it is `http`.
  if [[ "$protocol" == http1 ]]; then protocol=http; fi
  # JSON cannot contain a literal NUL. Pass the configs on stdin so they do
  # not count against the OS command argument size limit.
  printf '%s\0' "$@" | python3 -c '
import json
import re
import sys

def site_routes(config):
    servers = config.get("apps", {}).get("http", {}).get("servers", {})
    routes = []
    for server in servers.values():
        server_routes = server.get("routes", [])
        if not isinstance(server_routes, list):
            raise ValueError("expected a list of server routes")
        routes.extend(server_routes)
    return routes

def upstream_protocol(proxy):
    # An omitted transport and an explicit HTTP transport without h2c select
    # the same protocol. Reject every other shape, so that an unknown
    # transport cannot hide a protocol change.
    transport = proxy.get("transport", {"protocol": "http"})
    if (
        not isinstance(transport, dict)
        or transport.get("protocol") != "http"
        or transport.keys() - {"protocol", "versions"}
    ):
        raise ValueError("unrecognized upstream transport")
    versions = transport.get("versions", [])
    if not isinstance(versions, list) or any(
        version not in ("1.1", "2", "h2c") for version in versions
    ):
        raise ValueError("unrecognized upstream transport")
    # For plaintext upstreams, Caddy uses HTTP/1.1 unless h2c is enabled.
    return "h2c" if "h2c" in versions else "http"

def single_upstream(site):
    [subroute] = site["handle"]
    [route] = subroute["routes"]
    [proxy] = route["handle"]
    [upstream] = proxy["upstreams"]
    dial = upstream["dial"]
    if (
        subroute["handler"] != "subroute"
        or route.get("match")
        or proxy["handler"] != "reverse_proxy"
        or proxy.get("dynamic_upstreams")
        or not isinstance(dial, str)
        or not dial
    ):
        raise ValueError("expected a single reverse-proxy upstream")
    return proxy, dial

def upstream_dial(site):
    # The live route of this service can carry a transport that the previous
    # deployment wrote, and this load replaces it, so only its dial matters.
    return single_upstream(site)[1]

def upstream_target(site):
    proxy, dial = single_upstream(site)
    return dial, upstream_protocol(proxy)

def route_hosts(site):
    # Caddy keeps the address order of a site in its host matcher.
    [matcher] = site["match"]
    hosts = matcher["host"]
    if (
        not isinstance(hosts, list)
        or not hosts
        or matcher != {"host": hosts}
        or not all(isinstance(host, str) and host for host in hosts)
        or len(set(hosts)) != len(hosts)
    ):
        raise ValueError("expected a route for one or more hostnames")
    return hosts

def previously_owned(routes, primary):
    # The shared Caddyfile imports one generated site per service, and that
    # site lists every hostname of the service. The live route that lists the
    # primary hostname is therefore the previous site of this service, and
    # its hostnames are the ones that the service owned before this
    # invocation. A service can remove an additional hostname of its own.
    # The caller verifies that the route belongs to the service: the load
    # needs the live upstream of that route to resolve to a container of the
    # service.
    owned = set()
    for site in routes:
        hosts = route_hosts(site)
        if primary in hosts:
            owned.update(hosts)
    return owned

def other_targets(routes, hostnames, excluded):
    # Map each hostname outside `excluded` (the hostnames of this invocation plus
    # the previously owned ones) to its upstream dial and effective protocol.
    # Reject other shapes because they can overlap a managed hostname. Also
    # count the routes that serve
    # one of `hostnames`: more than one means that another route serves one
    # of them.
    targets = {}
    seen = set()
    own_dials = []
    for site in routes:
        hosts = route_hosts(site)
        if not hostnames.isdisjoint(hosts):
            own_dials.append(upstream_dial(site))
        others = [host for host in hosts if host not in excluded]
        dial = upstream_target(site) if others else None
        for host in hosts:
            if host in seen:
                raise ValueError(f"duplicate route for {host!r}")
            seen.add(host)
        for host in others:
            targets[host] = dial
    return targets, own_dials

hostname_list = sys.argv[1].split(",")
hostnames = set(hostname_list)
dial = sys.argv[2]
protocol = sys.argv[3]
listed = ", ".join(hostname_list)
candidate, *active = sys.stdin.read().removesuffix("\0").split("\0")
try:
    routes = site_routes(json.loads(candidate))
    [site] = [route for route in routes if route.get("match") == [{"host": hostname_list}]]
    serves = upstream_target(site) == (dial, protocol)
except (KeyError, TypeError, ValueError, AttributeError):
    serves = False

if not serves:
    if active:
        print(f"::error::the adapted Caddy configuration does not select {dial} ({protocol}) for {listed}.", file=sys.stderr)
    sys.exit(1)
if not active:
    sys.exit(0)

try:
    active_routes = site_routes(json.loads(active[0]))
    excluded = hostnames | previously_owned(active_routes, hostname_list[0])
    candidate_targets, _ = other_targets(routes, hostnames, excluded)
    active_targets, active_dials = other_targets(active_routes, hostnames, excluded)
except (KeyError, TypeError, ValueError, AttributeError):
    sys.exit("::error::could not compare managed hostname targets in the adapted and live Caddy configurations.")
if len(active_dials) > 1:
    sys.exit(
        f"::error::the live Caddy configuration serves the hostnames {listed} from more than one route. "
        "Another service serves one of them; remove it from that service first."
    )

changed = [
    host
    for host in sorted(candidate_targets.keys() | active_targets.keys())
    if candidate_targets.get(host) != active_targets.get(host)
]
for host in changed:
    print(
        f"::error::the adapted Caddy configuration changes the route for {host!r}. "
        "Retry that service deployment or rollback before retrying this switch.",
        file=sys.stderr,
    )
if changed:
    sys.exit(1)
if active_dials:
    # The deployer writes one Docker name or alias and one TCP port.
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*:[0-9]{1,5}", active_dials[0]):
        sys.exit("::error::the live Caddy route has an unsupported upstream address.")
    print(active_dials[0])
' "$hostnames" "$dial" "$protocol"
}

# Check a replacement alias or resolve the live route using the Docker network.
check_network_inventory() {
  python3 -c '
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys

mode, network, *args = sys.argv[1:]

def docker(*args):
    return subprocess.check_output(
        ["docker", *args], stderr=subprocess.DEVNULL, timeout=25
    )

def network_ids():
    return docker(
        "network", "inspect", "--format",
        "{{range $id, $_ := .Containers}}{{println $id}}{{end}}", network
    ).decode().split()

def inspect_network(attached, old_ids, template=None):
    # The route check also needs stopped service containers: Docker keeps
    # their configured aliases but omits their endpoints from network inspect.
    explicit_ids = old_ids if template is None else []
    flags = [] if template is None else ["--format", template]
    for attempt in range(2):
        ids = list(dict.fromkeys([*explicit_ids, *attached]))
        if not ids:
            return "[]" if template is None else ""
        result = subprocess.run(
            ["docker", "inspect", "--type", "container", *flags, *ids],
            capture_output=True, text=True, timeout=25
        )
        if result.returncode == 0:
            return result.stdout
        if attempt or result.returncode != 1:
            result.check_returncode()

        # Another service can remove its outgoing container after releasing the
        # proxy lock. Retry only if every Docker error names an unrelated
        # attachment that the fresh listing confirms has gone.
        missing = set()
        for line in result.stderr.splitlines():
            match = re.fullmatch(r"(?:Error response from daemon|Error): No such (?:container|object): (.+)", line)
            if match is None:
                result.check_returncode()
            container_id = match[1]
            if container_id not in attached or any(container_id.startswith(old_id) for old_id in old_ids):
                result.check_returncode()
            missing.add(container_id)
        if not missing:
            result.check_returncode()
        attached = network_ids()
        if missing.intersection(attached):
            result.check_returncode()

if mode == "alias":
    upstream, *old_ids = args
    try:
        attached = network_ids()
    except (OSError, UnicodeError, subprocess.SubprocessError):
        sys.exit(f"::error::could not list containers on network {network} to check alias {upstream}; no replacement was started.")
    # Docker resolves container names, network aliases and the DNS names of an
    # endpoint (for example a custom hostname) on the network. `{{json .}}`
    # prints one JSON document per container and works on a Docker version
    # whose endpoint has no DNSNames field, unlike a template that names it.
    template = "{{json .}}"
    try:
        inspected = inspect_network(attached, old_ids, template)
    except (OSError, UnicodeError, subprocess.SubprocessError):
        sys.exit(f"::error::could not inspect containers on network {network} to check alias {upstream}; no replacement was started.")
    try:
        containers = [json.loads(line) for line in inspected.splitlines() if line.strip()]
        names = []
        for container in containers:
            endpoint = ((container.get("NetworkSettings") or {}).get("Networks") or {}).get(network) or {}
            names += [
                str(container.get("Name") or "").removeprefix("/"),
                *(endpoint.get("Aliases") or []),
                *(endpoint.get("DNSNames") or []),
            ]
    except (AttributeError, TypeError, ValueError):
        sys.exit(f"::error::could not inspect containers on network {network} to check alias {upstream}; no replacement was started.")
    if any(name.lower() == upstream for name in names):
        sys.exit(f"::error::network alias {upstream} is already in use on {network}; no replacement was started. Retry with a fresh deployment UUID.")
    sys.exit(0)

service, dial, snapshots, manual_env, *old_ids = args
host, port = dial.rsplit(":", 1)
image_pattern = r"[a-z0-9][a-z0-9._:/-]*@sha256:[0-9a-f]{64}"
digest_pattern = r"sha256:[0-9a-f]{64}"

def environment(entries):
    values = {}
    for entry in entries:
        name, separator, value = entry.partition("=")
        if not separator or not name:
            raise ValueError
        values[name] = value
    return values

def snapshot_env(path, digest):
    data = path.read_bytes()
    if hashlib.sha256(data).hexdigest() != digest or not data or b"\0" in data:
        raise ValueError
    lines = data.decode().removesuffix("\n").split("\n")
    if any(not re.match(r"[A-Za-z_][A-Za-z0-9_]*=", line) or "\r" in line for line in lines):
        raise ValueError
    values = environment(lines)
    if "ADDR" in values:
        raise ValueError
    return values

def legacy_snapshot(container):
    # Docker stores the merged environment. Compare it with the image
    # defaults plus each snapshot, without printing any configuration values.
    defaults = json.loads(docker("image", "inspect", "--format", "{{json .Config.Env}}", container["Image"]))
    actual = environment(container["Config"]["Env"])
    base = environment(defaults or []) | {"ADDR": f":{port}"}
    matches = []
    try:
        saved = list(Path(snapshots).iterdir())
    except FileNotFoundError:
        saved = []
    damaged = []
    for path in saved:
        if path.suffix != ".env" or not re.fullmatch(r"[0-9a-f]{64}", path.stem):
            continue
        # A damaged snapshot (hash mismatch, unreadable or malformed content)
        # is ineligible: it can never establish the identity of the live
        # container, and it must not hide one intact matching snapshot.
        try:
            values = snapshot_env(path, path.stem)
        except (OSError, ValueError):
            damaged.append(path.stem)
            continue
        if (base | values) == actual:
            matches.append(f"sha256:{path.stem}")
    if damaged:
        # Only the digest-derived file names are reported, never any value.
        names = ", ".join(f"{name}.env" for name in sorted(damaged))
        print(f"::warning::ignored {len(damaged)} damaged env snapshot(s) of {service} that cannot identify a deployment: {names}", file=sys.stderr)
    if len(matches) == 1:
        return matches[0]
    if not matches:
        # Legacy manual files can include comments and blank lines. A bare
        # variable name depends on the Docker client environment of that run.
        lines = Path(manual_env).read_text().split("\n")
        lines = [line.lstrip() for line in lines if line.strip() and not line.lstrip().startswith("#")]
        if (base | environment(lines)) == actual:
            return "none"
    raise ValueError

try:
    matches = {}
    containers = json.loads(inspect_network(network_ids(), old_ids))
    for container in containers:
        endpoint = container["NetworkSettings"]["Networks"].get(network)
        if endpoint is None:
            continue
        names = [
            container["Name"].removeprefix("/"),
            *(endpoint.get("Aliases") or []),
            *(endpoint.get("DNSNames") or []),
        ]
        if host.lower() in {name.lower() for name in names}:
            matches[container["Id"]] = container
    container, = matches.values()
    if not any(container["Id"].startswith(old_id) for old_id in old_ids):
        raise ValueError
    config = container["Config"]
    labels = config["Labels"] or {}
    image = config["Image"]
    if labels.get("io.delino.service") != service or not re.fullmatch(image_pattern, image):
        raise ValueError
    digest = labels.get("io.delino.env-snapshot")
    if digest is None:
        digest = legacy_snapshot(container)
    elif digest != "none":
        if not re.fullmatch(digest_pattern, digest):
            raise ValueError
        snapshot_env(Path(snapshots) / f"{digest[7:]}.env", digest[7:])
except (AttributeError, KeyError, OSError, TypeError, ValueError, subprocess.SubprocessError):
    sys.exit(f"::error::could not verify the live deployment of {service} at {dial}; check its container and env snapshot before retrying.")

print(image)
if digest != "none":
    print(digest)
' "$@"
}

# Switches the route under the proxy lock. Status 0 confirms the replacement,
# 1 permits cleanup of a rejected replacement, and 2 retains it for recovery.
# The caller uses this function in a conditional, so check each operation.
# Route preparation (adapt, live read and the route and network checks) can
# take up to a minute, so one more single-attempt readiness check of the
# replacement runs immediately before the load request. Its failure is a
# definitive rejection, as is a closed SSH output detected during route
# preparation. `output_closed` and `route_load_started` belong to main.
# `$13` is the replacement container and `$14` the capped timeout in seconds
# of the final check.
write_route() {
  local site="$1" service="$2" upstream="$3" port="$4" hostnames="$5" proxy="$6" protocol="$7" deployment_id="$8"
  local network="$9" snapshots="${10}" manual_env="${11}"
  local -n outgoing="${12}"
  local replacement="${13}" final_timeout="${14}"
  shift 14
  local route origins="https://${hostnames//,/, https://}"
  # `lb_try_duration` retries a failed connection for 10 seconds, so a request
  # that reaches the old container while it stops is sent to the new one.
  # `versions h2c` proxies HTTP/2 without TLS to the container, so that
  # bidirectional streams stay HTTP/2 from end to end. The route sets no
  # stream timeout, and a reload keeps the streams of the previous
  # configuration open. The server-wide 1-minute `read_body_idle` and
  # `write_idle` defaults of Caddy still apply (see the VPS section of
  # docs/repository-workflow-contract.md).
  # One site serves every host name of the service: its address line lists
  # them, separated by a comma and a space, in the order of `hostnames`.
  local -a transport=()
  if [[ "$protocol" == h2c ]]; then
    transport=("		transport http {" "			versions h2c" "		}")
  fi
  route="$(printf '%s\n' \
    "# Written by scripts/ci/vps-deploy.sh for $service. Do not edit." \
    "${hostnames//,/, } {" \
    "	reverse_proxy $upstream:$port {" \
    "		lb_try_duration 10s" \
    "${transport[@]}" \
    "	}" \
    "}")"
  # The proxy imports `sites/*.caddy`; the suffixes below keep the backup and
  # the temporary file out of that glob.
  local backup="" pending="$site.new"
  if ! mkdir -p "$(dirname "$site")"; then
    echo "::error::could not create the directory of the route file $site." >&2
    return 1
  fi
  if [[ -f "$site" ]]; then
    backup="$site.previous.$deployment_id"
    if ! cp "$site" "$backup"; then
      echo "::error::could not back up the route file $site to $backup." >&2
      # A failed copy can leave a partial file. The route is unchanged.
      rm -f -- "$backup"
      return 1
    fi
  fi
  if ! printf '%s\n' "$route" > "$pending"; then
    echo "::error::could not write the new route to $pending." >&2
    # The route is unchanged, so this attempt needs no backup.
    rm -f -- "$pending" ${backup:+"$backup"}
    return 1
  fi
  if ! mv -fT -- "$pending" "$site"; then
    echo "::error::could not install the new route as $site." >&2
    # The route is unchanged, so this attempt needs no backup.
    rm -f -- "$pending" ${backup:+"$backup"}
    return 1
  fi
  local candidate response http_status="" active snapshot etag outgoing_dial etag_pattern='^"/config/ [0-9a-f]+"$'
  # Adapt while the proxy lock is held and pass the resulting JSON by value.
  # A delayed Docker exec must not read a later deployment's route files.
  if ! candidate="$(timeout --signal=KILL 25s docker exec "$proxy" caddy adapt --config /etc/caddy/Caddyfile --adapter caddyfile)"; then
    echo "::error::could not adapt the Caddy configuration for $service." >&2
  # Read the body and tag together so the conditional POST can only apply to
  # the configuration whose other routes we checked. The tag is on the last
  # line, including when the JSON body spans several lines.
  elif ! snapshot="$(proxy_admin "$proxy" no --fail --write-out '\n%header{etag}')" ||
    [[ "$snapshot" != *$'\n'* || ! "${snapshot##*$'\n'}" =~ $etag_pattern ]]; then
    echo "::error::could not read the live Caddy configuration and tag for $service." >&2
  elif outgoing_dial="$(check_proxy_routes "$hostnames" "$upstream:$port" "$protocol" "$candidate" "${snapshot%$'\n'*}")" &&
    { [[ -z "$outgoing_dial" ]] ||
      outgoing="$(check_network_inventory route "$network" "$service" "$outgoing_dial" "$snapshots" "$manual_env" "$@")"; } &&
    { wait_healthy "$replacement" "$network" "$port" "$final_timeout" once ||
      { echo "::error::$replacement did not pass the final health check before the route load; no load request was sent for $service." >&2; false; }; } &&
    [[ -z "$output_closed" ]]; then
    etag="${snapshot##*$'\n'}"
    # Each successful switch uses a unique alias, which changes the tag and
    # prevents a delayed load from bringing back a removed upstream.
    # Capture the body and status together. Docker can lose the HTTP status
    # if it tries to forward the body to SSH's closed stderr first.
    route_load_started=yes
    if response="$(proxy_admin "$proxy" yes --header "If-Match: $etag" \
      --header 'Content-Type: application/json' \
      --header 'Caddy-Config-Source-File: /etc/caddy/Caddyfile' \
      --header 'Caddy-Config-Source-Adapter: caddyfile' \
      --data-binary @- --write-out '\n%{http_code}' <<< "$candidate")" &&
      [[ "$response" == *$'\n'* ]]; then
      http_status="${response##*$'\n'}"
      printf '%s' "${response%$'\n'*}" >&2 || true
    fi
    case "$http_status" in
      200)
        echo "Reloaded the reverse proxy with the route $origins -> $upstream:$port"
        ;;
      400|412|500)
        # An explicit error response from the loopback API completes this load.
        ;;
      *)
        if ! active="$(proxy_admin "$proxy" no --fail)" ||
          ! check_proxy_routes "$hostnames" "$upstream:$port" "$protocol" "$active"; then
          # The previous upstream could still be visible before the POST applies.
          # Preserve both deployments until a later conditional switch succeeds.
          return 2
        fi
        echo "Confirmed the active reverse proxy route $origins -> $upstream:$port"
        http_status=200
        ;;
    esac
    if [[ "$http_status" == 200 ]]; then
      rm -f -- "$site".previous.* || echo "Could not remove prior route backups for $service." >&2
      return 0
    fi
  fi

  echo "::error::the reverse proxy rejected the route of $service; restoring the previous route." >&2
  if [[ -n "$backup" ]]; then
    if ! mv -f "$backup" "$site"; then
      echo "::error::could not restore the previous route from $backup to $site." >&2
      return 2
    fi
  elif ! rm -f "$site"; then
    echo "::error::could not remove the rejected route $site." >&2
    return 2
  fi
  return 1
}

main "$@" < /dev/null
