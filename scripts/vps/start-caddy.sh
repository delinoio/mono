#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Brings the `caddy` reverse proxy container of the shared VPS to the
# running state with the pinned image. `provision.sh` runs it
# as root after it writes the Caddyfile; it can run again at any time:
#
#   start-caddy.sh <image> <provisioning-root> <network>
#   start-caddy.sh --check-routes-before-restart <provisioning-root>
#
# Arguments:
#   image   Caddy image reference pinned by digest.
#   root    provisioning root; `<root>/caddy` is mounted as /etc/caddy.
#   network Docker network that the container joins.
#
# With --check-routes-before-restart, check a running container against the
# Caddyfile that it would read on restart: compare the service routes, then run
# `caddy validate` with the image of the running container, in the same
# temporary container as a replacement check. The caller holds the proxy lock.
#
# Create Caddy with the pinned image and the `local` log driver. Recreate
# an existing container if its image or log driver differs. Recreation
# preserves the certificates in the `caddy-data` volume and can interrupt
# open connections. Obtain the image before removing the old container.
# Keep a running container if the target image would change a live service
# route, the route comparison fails, or the target image cannot validate the
# Caddyfile (`caddy validate` in a temporary container without network,
# bounded to 25 seconds). The replacement `caddy adapt` check uses the same
# limit. Each temporary check container has a unique name; the script force-
# removes that name (never the proxy) after a failed or timed-out check and on
# exit, because killing the Docker client does not stop the container. The exit
# cleanup tries the same name again when a removal fails. Keep any existing
# container if its settings cannot be read or the pull fails.
# When both settings match, start a stopped container or reload a running
# one. A container reads the current Caddyfile when it starts.
# Before completing a create or start, or reloading a running container,
# the script waits for Caddy to answer its admin API. Docker can report the
# container running before Caddy finishes starting. The probe
# runs `wget` inside the container against http://127.0.0.1:2019/config/ (the
# loopback admin endpoint in the container's network namespace, so no port is
# published) and discards the body. Each attempt first reads the container
# state; a container that is exited, dead or restarting fails the script at
# once. The state reads, probes and retry delays share one 30-second
# deadline. On timeout the failure message reports the last known state
# and points to the Caddy logs. For a running container, the caller holds
# the proxy lock through the readiness wait, route check and conditional load
# of a reload, or through the route check and replacement.
#
# Environment (optional, for tests and slow hosts):
#   START_CADDY_READY_TIMEOUT   whole decimal seconds to wait for the admin API; default 30.
#                               Leading zeros are accepted. The maximum is
#                               90000000000000000, so that the deadline in
#                               hundredths of a second fits a signed 64-bit integer.
#   START_CADDY_READY_INTERVAL  seconds between attempts; default 1.
#
# A failing `docker pull`, `docker run` or `docker start` fails the script
# with the Docker diagnostic on standard error.
set -euo pipefail

if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
  echo "error: start-caddy.sh needs Bash 4.4 or newer, not $BASH_VERSION." >&2
  exit 2
fi
check_before_restart=false
if [[ "${1:-}" == --check-routes-before-restart ]] && (( $# == 2 )); then
  check_before_restart=true
  root="$2"
elif (( $# == 3 )) && [[ "$1" != --check-routes-before-restart ]]; then
  caddy_image="$1"
  root="$2"
  network="$3"
else
  echo "usage: start-caddy.sh <image> <provisioning-root> <network> or start-caddy.sh --check-routes-before-restart <provisioning-root>" >&2
  exit 2
fi

# The network and bind mounts belong to the VPS's system daemon.
unset DOCKER_CONTEXT
docker_command=(docker --host unix:///var/run/docker.sock)
logs_command="DOCKER_CONTEXT= ${docker_command[*]} logs caddy"
ready_timeout="${START_CADDY_READY_TIMEOUT:-30}"
ready_interval="${START_CADDY_READY_INTERVAL:-1}"
if [[ "$check_before_restart" == false ]] &&
  { [[ ! "$ready_timeout" =~ ^[0-9]+$ ]] || [[ ! "$ready_interval" =~ ^[0-9]+(\.[0-9]+)?$ ]]; }; then
  echo "error: START_CADDY_READY_TIMEOUT and START_CADDY_READY_INTERVAL must be numbers of seconds." >&2
  exit 2
fi
# The deadline is the clock plus the timeout in hundredths of a second, in
# 64-bit shell arithmetic. Compare the digits without leading zeros before any
# arithmetic, so a huge value cannot wrap into a negative deadline.
max_ready_timeout=90000000000000000
if [[ "$check_before_restart" == false ]]; then
  ready_timeout_digits="${ready_timeout#"${ready_timeout%%[!0]*}"}"
  if (( ${#ready_timeout_digits} > ${#max_ready_timeout} )) ||
    { (( ${#ready_timeout_digits} == ${#max_ready_timeout} )) && [[ "$ready_timeout_digits" > "$max_ready_timeout" ]]; }; then
    echo "error: START_CADDY_READY_TIMEOUT must not exceed $max_ready_timeout seconds." >&2
    exit 2
  fi
fi

# Linux exposes elapsed time in hundredths of a second, independent of
# wall-clock adjustments.
readiness_clock() {
  local uptime
  IFS=' ' read -r uptime _ < /proc/uptime
  printf '%d\n' "$((10#${uptime%.*} * 100 + 10#${uptime#*.}))"
}

readiness_budget() {
  remaining=$((deadline - $(readiness_clock)))
  (( remaining > 0 ))
}

run_with_readiness_limit() {
  local duration
  printf -v duration '%d.%02ds' "$(($1 / 100))" "$(($1 % 100))"
  shift
  # Kill the process group at the limit so a client that ignores TERM
  # cannot keep provisioning blocked past the deadline.
  LC_ALL=C timeout --signal=KILL "$duration" "$@"
}

# Replaces control characters with spaces, trims the text and keeps at most
# 300 characters so a probe diagnostic cannot flood or garble the terminal.
sanitize_diagnostic() {
  local text="$1"
  text="$(LC_ALL=C; text="${text//[[:cntrl:]]/ }"; text="${text:0:300}"; printf '%s' "$text")"
  text="${text#"${text%%[![:space:]]*}"}"
  printf '%s' "${text%"${text##*[![:space:]]}"}"
}

# Waits until the selected Caddy container answers its admin API.
wait_ready() {
  local proxy="$1"
  local deadline=$(( $(readiness_clock) + 10#$ready_timeout * 100 ))
  local remaining probe_budget state last_state=unavailable attempts=0
  # Latest non-empty probe stderr, sanitized and bounded, so a Docker exec
  # setup error (for example an OCI runtime error) reaches the final error.
  local probe_output last_probe_error=
  while readiness_budget; do
    if state="$(run_with_readiness_limit "$remaining" "${docker_command[@]}" inspect --format '{{.State.Status}}' "$proxy" 2>&1)"; then
      last_state="$state"
    elif readiness_budget; then
      echo "error: cannot read the state of the caddy container: $state" >&2
      echo "Run \`$logs_command\` and \`DOCKER_CONTEXT= ${docker_command[*]} ps --all\` for details." >&2
      return 1
    else
      break
    fi

    readiness_budget || break
    case "$state" in
      running)
        attempts=$((attempts + 1))
        probe_budget=$((remaining < 1000 ? remaining : 1000))
        if probe_output="$({ run_with_readiness_limit "$probe_budget" "${docker_command[@]}" exec "$proxy" wget -q -T 2 -O /dev/null http://127.0.0.1:2019/config/; } 2>&1 > /dev/null)" &&
          readiness_budget; then
          return 0
        fi
        probe_output="$(sanitize_diagnostic "$probe_output")"
        if [[ -n "$probe_output" ]]; then last_probe_error="$probe_output"; fi
        ;;
      created) ;;
      *)
        echo "error: the caddy container is $state, not running; Caddy exited before it answered its admin API." >&2
        echo "Run \`$logs_command\` to see why Caddy stopped (for example an invalid Caddyfile or route file)." >&2
        return 1
        ;;
    esac

    readiness_budget || break
    if ! { run_with_readiness_limit "$remaining" sleep "$ready_interval"; } 2> /dev/null; then
      break
    fi
  done

  echo "error: Caddy did not answer its admin API (http://127.0.0.1:2019/config/) within ${ready_timeout} seconds; the container state is $last_state after $attempts probe attempts." >&2
  if [[ -n "$last_probe_error" ]]; then
    echo "Last probe error: $last_probe_error" >&2
  fi
  echo "Run \`$logs_command\` to see why Caddy is not ready." >&2
  return 1
}

# Match the deployment helper's bounds and loopback admin endpoint.
proxy_admin() {
  local proxy="$1" interactive="$2"
  shift 2
  local -a exec_args=()
  if [[ "$interactive" == yes ]]; then exec_args=(-i); fi
  timeout --signal=KILL 25s "${docker_command[@]}" exec "${exec_args[@]}" "$proxy" curl --disable \
    --silent --show-error --noproxy '*' --max-time 20 "$@" http://127.0.0.1:2019/config/
}

compare_service_routes() {
  python3 - "$1" "$2" <<'PYTHON'
import json
import re
import sys
from pathlib import Path


def upstream_protocol(proxy):
    transport = proxy.get("transport", {"protocol": "http"})
    if (
        not isinstance(transport, dict)
        or transport.get("protocol") != "http"
        or transport.keys() - {"protocol", "versions"}
    ):
        raise ValueError
    versions = transport.get("versions", [])
    if not isinstance(versions, list) or any(
        version not in ("1.1", "2", "h2c") for version in versions
    ):
        raise ValueError
    # For plaintext upstreams, Caddy uses HTTP/1.1 unless h2c is enabled.
    return "h2c" if "h2c" in versions else "http"


def service_routes(config):
    # Provisioning imports the site form written by vps-deploy.sh: one site
    # per service, whose host matcher lists every hostname of the service. The
    # adapter emits no HTTP app when there are no sites. Each hostname maps
    # to the address and protocol of its upstream.
    servers = config.get("apps", {}).get("http", {}).get("servers", {})
    sites = {}
    for server in servers.values():
        routes = server.get("routes", [])
        if not isinstance(routes, list):
            raise ValueError("expected a list of HTTP routes")
        for site in routes:
            hostnames = None
            try:
                [matcher] = site["match"]
                hosts = matcher["host"]
                if isinstance(hosts, list) and all(isinstance(host, str) for host in hosts):
                    hostnames = hosts
                [subroute] = site["handle"]
                [route] = subroute["routes"]
                [proxy] = route["handle"]
                [upstream] = proxy["upstreams"]
                dial = upstream["dial"]
                if (
                    not hostnames
                    or site["match"] != [{"host": hostnames}]
                    or len(set(hostnames)) != len(hostnames)
                    or not all(
                        re.fullmatch(r"[a-z0-9-]+(?:\.[a-z0-9-]+)+", hostname)
                        for hostname in hostnames
                    )
                    or site.get("group")
                    or subroute["handler"] != "subroute"
                    or route.get("match")
                    or proxy["handler"] != "reverse_proxy"
                    or proxy.get("dynamic_upstreams")
                    or not re.fullmatch(r"[a-z0-9-]+:[0-9]+", dial)
                ):
                    raise ValueError
                protocol = upstream_protocol(proxy)
            except (KeyError, TypeError, ValueError, AttributeError):
                subject = f" for {', '.join(hostnames)}" if hostnames else ""
                raise ValueError(f"unrecognized service route{subject}") from None
            for hostname in hostnames:
                if hostname in sites:
                    raise ValueError(f"more than one service route for {hostname}")
                sites[hostname] = (dial, protocol)
    return sites


def read_routes(config, source):
    try:
        return service_routes(json.loads(config))
    except (ValueError, AttributeError) as error:
        sys.exit(f"error: cannot read service routes from the {source} Caddy configuration: {error}.")


try:
    active_json, status, etag = Path(sys.argv[2]).read_text().rsplit("\n", 2)
except (ValueError, OSError) as error:
    sys.exit(f"error: cannot read the live Caddy configuration response: {error}.")
if status != "200" or not re.fullmatch(r'"/config/ [0-9a-f]+"', etag):
    sys.exit("error: the live Caddy configuration response lacks a successful status or valid tag.")

try:
    candidate_json = Path(sys.argv[1]).read_bytes()
except OSError as error:
    sys.exit(f"error: cannot read the adapted Caddy configuration: {error}.")

active = read_routes(active_json, "live")
candidate = read_routes(candidate_json, "adapted")
for hostname in sorted(active.keys() | candidate.keys()):
    if active.get(hostname) != candidate.get(hostname):
        sys.exit(
            f"error: provisioning would change the Caddy route for {hostname}. "
            "Retry that service's deployment or rollback, then rerun provisioning."
        )
print(etag)
PYTHON
}

# Name of the temporary replacement-check container that may still exist.
# Only that name is ever removed here; the running proxy is never a target.
check_container=""

# `timeout --signal=KILL` ends only the Docker client. The container belongs
# to the daemon, so an adapter or validator that outlives the deadline would
# keep running (and, without a name, could not be found again). Remove the
# named container after any failed or timed-out check, and on exit. A
# container that `--rm` already removed is not an error. A failed removal keeps
# the name, so that the exit cleanup tries the same container once more.
remove_check_container() {
  local name="$check_container" diagnostic
  [[ -n "$name" ]] || return 0
  if ! diagnostic="$(timeout --signal=KILL 25s "${docker_command[@]}" rm --force "$name" 2>&1 > /dev/null)" &&
    [[ "$diagnostic" != *"No such container"* ]]; then
    echo "warning: could not remove the temporary Caddy check container $name: ${diagnostic:-timed out}" >&2
    return 0
  fi
  check_container=""
}

# run_check_container <suffix> <docker run arguments...>
# Runs a temporary container of the replacement image under the 25-second
# limit. The name is unique to this process and check, so a leftover from an
# earlier run cannot make `docker run` fail on a name clash.
run_check_container() {
  local name="caddy-check-$1-$$" status=0
  shift
  check_container="$name"
  timeout --signal=KILL 25s "${docker_command[@]}" run --rm --name "$name" "$@" || status=$?
  # A successful run leaves nothing behind (--rm). After a failed one, only the
  # removal can clear the name.
  if (( status != 0 )); then remove_check_container; else check_container=""; fi
  return "$status"
}

check_running_proxy() (
  local proxy="$1" action="$2" work etag status
  local -a adapt=(timeout --signal=KILL 25s "${docker_command[@]}" exec "$proxy" caddy adapt)
  if [[ "$action" == replace ]]; then
    # Read the same bind mount with the target image's adapter. The old
    # container keeps serving while this temporary container adapts the file.
    adapt=(run_check_container adapt --network none --volume "$root/caddy:/etc/caddy:ro" "$caddy_image" caddy adapt)
  fi

  work="$(mktemp -d)" || return 1
  # A signal that ends the script also removes a temporary check container.
  trap 'remove_check_container; rm -rf -- "$work"' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  if ! "${adapt[@]}" \
    --config /etc/caddy/Caddyfile --adapter caddyfile > "$work/candidate.json"; then
    echo "error: could not adapt the provisioning Caddyfile." >&2
    return 1
  fi
  if ! proxy_admin "$proxy" no --fail --write-out '\n%{http_code}\n%header{etag}' > "$work/live"; then
    echo "error: could not read the live Caddy configuration and tag." >&2
    return 1
  fi
  etag="$(compare_service_routes "$work/candidate.json" "$work/live")" || return 1
  if [[ "$action" != reload ]]; then
    # `caddy adapt` only translates the Caddyfile. A Caddyfile can adapt and
    # keep every service route, yet stop Caddy from starting (for example a
    # `tls` directive that names a missing file). Provision the same file
    # before the only running proxy goes away: with the replacement image
    # before a replacement, and with the image of the running container before
    # a Docker restart, which restarts that container and makes it read the
    # file again. The container has no network and reads the same bind mount
    # read-only.
    # Provisioning can write to the storage directories (for example the
    # local CA of `tls internal`), so /data and /config are scratch tmpfs
    # mounts: validation neither fails on a read-only volume nor changes the
    # certificates and state of the running proxy. Caddy writes the diagnostic
    # to standard error; the script then exits and the old container keeps
    # running.
    local validate_image failure
    if [[ "$action" == restart ]]; then
      # The container records the reference that it was created from (a digest
      # reference in a provisioned deployment), and `docker restart` starts
      # that image again. `--check-routes-before-restart` has no target image.
      validate_image="$current_image"
      failure="error: the running caddy container's image cannot start with the provisioning Caddyfile; Docker is not restarted. Fix the Caddyfile and rerun provisioning."
    else
      validate_image="$caddy_image"
      failure="error: the replacement Caddy image cannot start with the provisioning Caddyfile; the running caddy container is unchanged. Fix the Caddyfile and rerun provisioning."
    fi
    if ! run_check_container validate --network none \
      --volume "$root/caddy:/etc/caddy:ro" \
      --tmpfs /data --tmpfs /config \
      "$validate_image" caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile > /dev/null; then
      echo "$failure" >&2
      return 1
    fi
  fi
  if [[ "$action" != reload ]]; then return 0; fi

  # Load the exact bytes that passed comparison, with the tag from that snapshot.
  if ! status="$(proxy_admin "$proxy" yes --header "If-Match: $etag" \
    --header 'Content-Type: application/json' \
    --header 'Caddy-Config-Source-File: /etc/caddy/Caddyfile' \
    --header 'Caddy-Config-Source-Adapter: caddyfile' \
    --data-binary @- --output /dev/stderr --write-out '%{http_code}' < "$work/candidate.json")"; then
    echo "error: could not confirm the conditional Caddy load. Rerun provisioning to check the live configuration again." >&2
    return 1
  fi
  case "$status" in
    200) ;;
    412)
      echo "error: the live Caddy configuration changed before the load (HTTP 412). Rerun provisioning to check the live configuration again." >&2
      return 1
      ;;
    *)
      echo "error: Caddy rejected the conditional configuration load (HTTP $status)." >&2
      return 1
      ;;
  esac
)

# A signal sent only to this process would end it while the check subshell,
# and its temporary container, kept running. Trap INT and TERM here: Bash
# defers the trap until the subshell ends, and the subshell removes its own
# container as it exits. The same signal sent to the whole process group also
# reaches the subshell, which then removes the container at once.
guarded_check_running_proxy() {
  local status=0
  trap 'exit 130' INT
  trap 'exit 143' TERM
  check_running_proxy "$@" || status=$?
  trap - INT TERM
  return "$status"
}

# List by exact name to distinguish an absent container from an inspect
# failure. Keep the ID so removal targets only the container we inspected.
docker_lookup=("${docker_command[@]}")
if [[ "$check_before_restart" == true ]]; then
  docker_lookup=(timeout --signal=KILL 25s "${docker_command[@]}")
fi
if ! current_id="$("${docker_lookup[@]}" container ls --all --no-trunc --filter 'name=^/caddy$' --format '{{.ID}}')"; then
  # A first provisioning can start with an installed but stopped daemon.
  # Require both an inactive unit and an absent managed configuration.
  if [[ "$check_before_restart" == true && ! -e "$root/caddy" && ! -L "$root/caddy" ]] &&
    active_state="$(systemctl show --property=ActiveState --value docker.service)" &&
    [[ "$active_state" == inactive ]]; then
    exit 0
  fi
  echo "error: cannot look up the caddy container." >&2
  exit 1
fi
current_image=""
running=""
current_log_driver=""
if [[ -n "$current_id" ]]; then
  if ! settings="$("${docker_lookup[@]}" container inspect --format '{{.Config.Image}}|{{.State.Running}}|{{.HostConfig.LogConfig.Type}}' "$current_id")"; then
    echo "error: cannot inspect the settings of the caddy container." >&2
    exit 1
  fi
  # Preserve field boundaries and reject missing fields and Docker's
  # placeholders before a settings mismatch can trigger removal.
  settings_pattern='^([^[:space:]|<>]+)\|(true|false)\|([^[:space:]|<>]+)$'
  if [[ ! "$settings" =~ $settings_pattern ]]; then
    echo "error: cannot determine the image, running state and log driver of the caddy container." >&2
    exit 1
  fi
  current_image="${BASH_REMATCH[1]}"
  running="${BASH_REMATCH[2]}"
  current_log_driver="${BASH_REMATCH[3]}"
fi

if [[ "$check_before_restart" == true ]]; then
  if [[ "$running" == true ]]; then
    guarded_check_running_proxy "$current_id" restart
  fi
  exit 0
fi

if [[ "$current_image" != "$caddy_image" || "$current_log_driver" != "local" ]]; then
  # Obtain the pinned image before the old container goes away. `docker run`
  # would pull it implicitly, but only after the removal, so an unreachable
  # registry would leave the VPS without a proxy. When the pull fails,
  # `set -e` ends the script here with the pull diagnostic and the old
  # container keeps running.
  "${docker_command[@]}" image inspect "$caddy_image" > /dev/null 2>&1 || "${docker_command[@]}" pull "$caddy_image"
  if [[ "$running" == true ]]; then
    guarded_check_running_proxy "$current_id" replace
  fi
  if [[ -n "$current_id" ]]; then
    "${docker_command[@]}" rm --force "$current_id" > /dev/null
  fi
  "${docker_command[@]}" run --detach --name caddy \
    --network "$network" \
    --restart unless-stopped \
    --log-driver local \
    --publish 80:80 --publish 443:443 --publish 443:443/udp \
    --volume "$root/caddy:/etc/caddy:ro" \
    --volume caddy-data:/data \
    --volume caddy-config:/config \
    "$caddy_image"
  wait_ready caddy
elif [[ "$running" != "true" ]]; then
  "${docker_command[@]}" start caddy
  wait_ready caddy
else
  wait_ready "$current_id"
  guarded_check_running_proxy "$current_id" reload
fi
