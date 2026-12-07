# SPDX-License-Identifier: FSL-1.1-ALv2

# Sourced by the image and kernel build wrappers, which each own one stage.
build_worker_kind=

# Longest time in seconds that one short Docker client request (create, image
# inspect or rm) may run before the wrapper kills the client. The override
# exists for tests and for hosts with a slow Docker daemon. The value is a
# decimal number: leading zeros do not make it octal, so 08 is 8 and 010 is 10.
# It must stay between 1 and docker_request_timeout_max seconds; the cap keeps
# the tick arithmetic of run_docker_request far from overflow and keeps a typo
# from turning a bounded request into an unbounded one.
docker_request_timeout_max=3600
docker_request_timeout="${OWNSAND_BUILD_DOCKER_TIMEOUT:-60}"
case "$docker_request_timeout" in
  *[!0-9]*) docker_request_timeout=invalid ;;
  *)
    # Strip the leading zeros with a loop: Bash 3.2 has no portable pattern for
    # it, and arithmetic would read them as octal.
    while [ "${docker_request_timeout#0}" != "$docker_request_timeout" ]; do
      docker_request_timeout="${docker_request_timeout#0}"
    done
    # Compare the length first, so a very long value never reaches arithmetic.
    if [ -z "$docker_request_timeout" ] ||
      [ "${#docker_request_timeout}" -gt "${#docker_request_timeout_max}" ] ||
      [ "$docker_request_timeout" -gt "$docker_request_timeout_max" ]; then
      docker_request_timeout=invalid
    fi
    ;;
esac
if [ "$docker_request_timeout" = invalid ]; then
  echo "OWNSAND_BUILD_DOCKER_TIMEOUT must be a positive number of seconds, at most $docker_request_timeout_max" >&2
  exit 2
fi
# While a create or remove request runs, a signal waits for the request to end
# (at most the timeout above) so the wrapper still reads the container ID.
signal_deferred=false
pending_signal_status=0
# Set when a Docker request of the removal timed out, so the container may
# remain. Later removals then fail at once instead of waiting for the timeout
# again.
build_container_removal_stalled=false
# PID of the running worker job or Docker request, empty when none runs. The stop
# handler reads this variable, not `$!`: Bash 3.2 (macOS /bin/bash) aborts on
# `$!` under `set -u`, even as `${!:-}`, while the shell has not started any
# background job, and the cleanup handlers run before the first job whenever a
# failure comes early. Initialise it here, when the wrappers source this file;
# run_docker_request and run_build_worker set and clear it. Keep it until no
# supported Bash needs the workaround.
build_worker_pid=

# The wrappers trap HUP, INT and TERM with this handler.
handle_build_signal() {
  if "$signal_deferred"; then
    pending_signal_status="$1"
    return 0
  fi
  exit "$1"
}

# Exits with the status of a signal that arrived during a deferred request. The
# status is cleared first: the exit runs the wrapper's cleanup, whose own
# removal request must not exit again before the cleanup finishes.
exit_if_signal_pending() {
  local status="$pending_signal_status"
  if [ "$status" -ne 0 ]; then
    pending_signal_status=0
    exit "$status"
  fi
}

# Under `set -m` Bash puts every job it forks, background or foreground, in its
# own process group from both sides: the parent calls setpgid(2) for the child
# and the child calls it for itself. On macOS the two calls can race, and the
# child's call then fails with EPERM although the parent's call made the group.
# Bash prints "child setpgid (N to N): Operation not permitted" from the child,
# before it applies the redirections of the job, so the line reaches the
# standard error of the wrapper and a caller that compares that output sees it.
# The group exists and the job runs, so the line is only noise. The poll sleep
# of run_docker_request forks about ten times a second, so it hits the race most
# often, but every fork between `set -m` and `set +m` can hit it.
#
# WORKAROUND: each fork under `set -m` below runs in a brace group that points
# file descriptor 2 at /dev/null. A job that needs the real standard error gets
# it back from a copy on fd 8, which the job then closes. Only the diagnostics
# of Bash for that one fork (this line, or a failed fork) go to /dev/null; the
# job keeps the real standard error. Remove it when no supported Bash prints
# this line on a race that leaves the process group created, or when the
# process groups come from a race-free source.

# Runs one Docker client request as a background job in its own process group,
# so a trapped signal interrupts the wait and a stalled client can be killed.
# Usage: run_docker_request <defer|interrupt> <command> [argument...]
# Returns the status of the request, or 124 after killing it at the timeout.
# The poll counts sleeps instead of reading a clock, so it never ends early and
# needs neither `timeout` nor `wait -n` (macOS ships Bash 3.2).
run_docker_request() {
  local mode="$1" status=0 pid ticks=$((docker_request_timeout * 10))
  local was_deferred="$signal_deferred"
  shift
  build_worker_kind=group
  if [ "$mode" = defer ]; then
    signal_deferred=true
  fi
  set -m
  { "$@" < /dev/null 2>&8 8>&- & } 8>&2 2>/dev/null
  pid="$!"
  build_worker_pid="$pid"
  while kill -0 "$pid" 2>/dev/null; do
    if [ "$ticks" -le 0 ]; then
      kill -KILL %+ 2>/dev/null || true
      status=124
      break
    fi
    ticks=$((ticks - 1))
    { sleep 0.1; } 2>/dev/null
  done
  if [ "$status" -eq 124 ]; then
    wait "$pid" 2>/dev/null || true
  else
    wait "$pid" 2>/dev/null || status=$?
  fi
  set +m
  # Clear the kind first: stop_build_worker ignores a registration that holds a
  # PID but no kind, and a signal between the two assignments must not make it
  # signal a job that has already been reaped.
  build_worker_kind=
  build_worker_pid=
  # A caller that defers signals for several requests keeps its deferral.
  signal_deferred="$was_deferred"
  return "$status"
}

run_build_worker() {
  local status=0
  build_worker_kind="$1"
  shift
  # Give Go and the Docker client their own process group. Signal the nested
  # kernel wrapper alone so it can stop its own worker or finish a rename.
  if [ "$build_worker_kind" = group ]; then
    set -m
    { "$@" <&0 2>&8 8>&- & } 8>&2 2>/dev/null
  else
    set +m
    "$@" <&0 &
  fi
  build_worker_pid=$!
  # Bash handles trapped signals immediately while waiting for a background job.
  wait "$build_worker_pid" || status=$?
  set +m
  build_worker_kind=
  build_worker_pid=
  return "$status"
}

# Stops the active build worker or Docker request and reaps it, so the cleanup
# of the wrapper removes the staging directory only after the worker has ended.
#
# A trapped signal can run its handler after the shell forked the job and
# before run_build_worker or run_docker_request stored the PID of the job in
# build_worker_pid. The kind is set before the fork, so a set kind with an empty
# PID means either that no job exists yet or that the job exists unregistered.
# Both cases address the job by its job table entry (`%+`), which is also what
# the registered case does: the job table never names a reused PID, and `kill`
# reports an error and `wait` returns when no job exists. Every job this file
# forks is waited for before the next one starts, so the current job is the
# worker.
stop_build_worker() {
  local pid="$build_worker_pid" job=%+ attempts=1
  if [ -z "$build_worker_kind" ]; then
    return 0
  fi
  if [ -n "$pid" ]; then
    job="$pid"
  fi
  # The job table avoids sending a signal to a reused PID if the job has exited.
  if [ "$build_worker_kind" = wrapper ]; then
    # A TERM that reaches a job right after its fork can be lost: Bash 3.2
    # (macOS /bin/bash) runs the inherited trap handlers of the job only at its
    # next command boundary, and the job replaces itself with the wrapper script
    # before that, which resets the handlers and drops the pending signal. A
    # plain `wait` would then block until the nested wrapper ends by itself. Only
    # a job that was never registered is that young, so send TERM again for about
    # a second while it still exists. A wrapper that already handles the signal
    # ignores the repeat, because its cleanup runs with HUP, INT and TERM
    # ignored. Do not poll for the end of the job instead: a job that ended is
    # not reaped inside a trap handler until `wait` runs, and `kill -0` keeps
    # succeeding for it. Like run_docker_request, this counts sleeps.
    if [ -z "$pid" ]; then
      attempts=10
    fi
    while [ "$attempts" -gt 0 ] && kill -TERM %+ 2>/dev/null; do
      attempts=$((attempts - 1))
      if [ "$attempts" -gt 0 ]; then
        { sleep 0.1; } 2>/dev/null
      fi
    done
  else
    # KILL cannot be lost or handled.
    kill -KILL %+ 2>/dev/null || true
  fi
  wait "$job" 2>/dev/null || true
}

build_go() {
  cd "$repo" || return
  CGO_ENABLED=0 GOOS="$1" GOARCH="$2" exec go build "${@:3}"
}

# Succeeds when Docker would not read the bind source $1 back unchanged from a
# --mount value. Docker trims the value of every field, and rejects a field
# whose value has leading or trailing whitespace. The CSV reader also turns a
# carriage return and line feed pair into one line feed. The whitespace is the
# set of Go's strings.TrimSpace, spelled as UTF-8 bytes so the result does not
# depend on the locale of the host.
bind_source_needs_alias() {
  local space
  case "$1" in
    *$'\r'*) return 0 ;;
  esac
  for space in ' ' $'\t' $'\n' $'\v' $'\f' \
    $'\xc2\x85' $'\xc2\xa0' $'\xe1\x9a\x80' \
    $'\xe2\x80\x80' $'\xe2\x80\x81' $'\xe2\x80\x82' $'\xe2\x80\x83' \
    $'\xe2\x80\x84' $'\xe2\x80\x85' $'\xe2\x80\x86' $'\xe2\x80\x87' \
    $'\xe2\x80\x88' $'\xe2\x80\x89' $'\xe2\x80\x8a' $'\xe2\x80\xa8' \
    $'\xe2\x80\xa9' $'\xe2\x80\xaf' $'\xe2\x81\x9f' $'\xe3\x80\x80'; do
    case "$1" in
      "$space"* | *"$space") return 0 ;;
    esac
  done
  return 1
}

# Number of bind sources that got an alias, so that each alias has its own name.
bind_mount_alias_count=0

# Sets bind_mount_arg to a `docker create --mount` value that binds the host
# path $1 at the container path $2, read-only when $3 is ro. Unlike `-v`, the
# value never splits on a colon in the host path. Docker reads --mount as CSV,
# so a source with a comma, a double quote or a line break is quoted as one
# CSV field with doubled quotes. The result goes into a variable because
# command substitution would trim trailing line breaks of the path.
#
# A source that Docker would trim or rewrite (see bind_source_needs_alias) goes
# through a symbolic link in $stage/mount-alias. The link names the same host
# directory by a path that Docker reads unchanged, and the stage cleanup
# removes it. The wrapper fails before it creates a container when no such
# link can exist: the link path itself must be safe, so a stage path with a
# carriage return has none. The source must be an absolute path.
bind_mount_arg=
set_bind_mount_arg() {
  local source="$1" field alias_dir="${stage:-}/mount-alias" alias
  if bind_source_needs_alias "$source"; then
    case "$source" in
      /*) ;;
      *)
        echo "cannot bind the relative path to Docker: $source" >&2
        exit 1
        ;;
    esac
    bind_mount_alias_count=$((bind_mount_alias_count + 1))
    alias="$alias_dir/$bind_mount_alias_count"
    if [ -z "${stage:-}" ] || bind_source_needs_alias "$alias"; then
      echo "cannot bind the path to Docker, which would change it: $source" >&2
      exit 1
    fi
    if ! { mkdir -p -- "$alias_dir" && ln -s -- "$source" "$alias"; }; then
      echo "could not link the path for Docker: $source" >&2
      exit 1
    fi
    source="$alias"
  fi
  field="source=$source"
  case "$source" in
    *[,\"$'\n\r']*) field="\"source=${source//\"/\"\"}\"" ;;
  esac
  bind_mount_arg="type=bind,$field,target=$2"
  if [ "${3:-}" = ro ]; then
    bind_mount_arg+=",readonly"
  fi
}

# Every build container carries a label that the wrapper chooses before it
# asks Docker to create the container. The label lives in $stage/container-label
# so cleanup can find a container whose create response never reached
# $stage/container-id, for example when the client died or was stopped at the
# request timeout after the daemon created it. The name repeats the token so an
# operator can recognize it.
build_container_label=ownsand-build
build_container_token=

# Sets build_container_token to a name that is unique to this stage and
# process, and valid as a Docker container name (the stage basename starts
# with a dot, which Docker rejects).
set_build_container_token() {
  local name="${stage##*/}"
  build_container_token="ownsand-build-${name#.}-$$"
}

# Creates the build container with a bounded request. Its log goes to
# $stage/container-create.log and its ID to $stage/container-id.
create_build_container() {
  local status=0
  # Record the identity before Docker can create anything.
  printf '%s\n' "$build_container_token" > "$stage/container-label" || return
  # Keep the redirections on the request alone: a signal can exit from here, and
  # the cleanup diagnostics must reach the real standard error.
  run_docker_request defer docker create --pull=never \
    --name "$build_container_token" \
    --label "$build_container_label=$build_container_token" \
    "$@" > "$stage/container-id" 2> "$stage/container-create.log" || status=$?
  # Say so before a deferred signal exits: cleanup then reconciles by label.
  report_stalled_request "$status" "docker create"
  exit_if_signal_pending
  return "$status"
}

# Removes every container that carries this stage's label, whether or not its
# ID reached $stage/container-id, and confirms that none remains. Succeeds
# when no container was ever asked for. It fails when Docker cannot list or
# remove the containers, so the caller keeps the stage. Each Docker request is
# bounded; a signal waits until the removal ends, so cleanup completes and
# clears the identity before the wrapper exits.
remove_build_container() {
  local status=0
  if [ ! -s "$stage/container-label" ]; then
    return 0
  fi
  if "$build_container_removal_stalled"; then
    return 1
  fi
  signal_deferred=true
  remove_labeled_containers || status=$?
  signal_deferred=false
  exit_if_signal_pending
  return "$status"
}

remove_labeled_containers() {
  local token id status=0
  IFS= read -r token < "$stage/container-label" || return
  if ! command -v docker >/dev/null 2>&1; then
    # Without a Docker client, create could not have run.
    rm -f -- "$stage/container-id" "$stage/container-label"
    return
  fi
  list_labeled_containers "$token" || return
  while IFS= read -r id; do
    if [ -n "$id" ]; then
      run_docker_request defer docker rm --force --volumes "$id" >/dev/null || status=$?
      if [ "$status" -eq 124 ]; then
        build_container_removal_stalled=true
        echo "docker rm did not finish within ${docker_request_timeout}s; container $id remains" >&2
      fi
      if [ "$status" -ne 0 ]; then
        return "$status"
      fi
    fi
  done <<< "$labeled_ids"
  # Removal is confirmed only when a second lookup finds nothing.
  list_labeled_containers "$token" || return
  if [ -n "$labeled_ids" ]; then
    return 1
  fi
  rm -f -- "$stage/container-id" "$stage/container-label"
}

# Sets labeled_ids to the IDs of the containers that carry the label value $1.
# It sets a variable because a command substitution would lose the stall flag.
# A lookup that does not finish within the timeout counts as a failure and
# stalls removal.
labeled_ids=
list_labeled_containers() {
  local status=0 listing="$stage/container-list"
  labeled_ids=
  run_docker_request defer docker ps --all --quiet --no-trunc \
    --filter "label=$build_container_label=$1" > "$listing" || status=$?
  if [ "$status" -eq 124 ]; then
    build_container_removal_stalled=true
    echo "docker ps did not finish within ${docker_request_timeout}s; containers of this build may remain" >&2
  fi
  if [ "$status" -eq 0 ]; then
    labeled_ids="$(< "$listing")"
  fi
  rm -f -- "$listing"
  return "$status"
}

# Says that a bounded Docker request ended at the timeout. $1 is its status and
# $2 names the request.
report_stalled_request() {
  if [ "$1" -eq 124 ]; then
    echo "$2 did not finish within ${docker_request_timeout}s; stopped the Docker client" >&2
  fi
}

# Sets native_platform to the platform of the Docker daemon as os/arch (for
# example linux/arm64), or fails when Docker does not report a Linux platform.
# Docker reports the architecture as a Go name; map the machine names that
# other daemons report. The variant is not part of the result: an arm image of
# any variant counts as native, and a pull of linux/arm gets the variant that
# the daemon prefers.
native_platform=
docker_native_platform() {
  local os arch status=0
  run_docker_request interrupt docker version --format '{{.Server.Os}}/{{.Server.Arch}}' \
    > "$stage/docker-platform" 2>/dev/null || status=$?
  report_stalled_request "$status" "docker version"
  if [ "$status" -ne 0 ]; then
    return 1
  fi
  IFS=/ read -r os arch < "$stage/docker-platform" || return
  case "$arch" in
    x86_64) arch=amd64 ;;
    aarch64) arch=arm64 ;;
  esac
  if [ "$os" != linux ] || [ -z "$arch" ]; then
    return 1
  fi
  native_platform="$os/$arch"
}

# Sets platform to the daemon's platform when the user gave none and the
# cached $image is for another os or architecture. An unqualified create picks
# that cached image, create succeeds, and start then fails on a host without
# emulation. A missing image or an unknown daemon platform keeps the platform
# empty, so Docker chooses as before. An explicit platform is never changed.
select_default_build_platform() {
  local cached cached_os cached_arch native_os native_arch status=0
  if [ -n "$platform" ]; then
    return 0
  fi
  docker_native_platform || return 0
  run_docker_request interrupt docker image inspect --format '{{.Os}}/{{.Architecture}}' "$image" \
    > "$stage/cached-platform" 2>/dev/null || status=$?
  report_stalled_request "$status" "docker image inspect"
  if [ "$status" -ne 0 ]; then
    return 0
  fi
  cached="$(< "$stage/cached-platform")"
  IFS=/ read -r cached_os cached_arch _ <<< "$cached"
  IFS=/ read -r native_os native_arch _ <<< "$native_platform"
  if [ "$cached_os" != "$native_os" ] || [ "$cached_arch" != "$native_arch" ]; then
    echo "cached $image is for $cached, not the Docker platform $native_platform; using $native_platform" >&2
    platform="$native_platform"
  fi
}

run_build_container() {
  local platform="$1" local_platform id create_status inspect_status=0 status=0
  local -a pull=(docker pull)
  shift
  set_build_container_token
  select_default_build_platform
  if [ -n "$platform" ]; then
    set -- --platform "$platform" "$@"
    pull+=(--platform "$platform")
  fi
  if create_build_container "$@"; then
    cat -- "$stage/container-create.log" >&2
  else
    create_status=$?
    # A failed create may still have created the container. Remove it by its
    # label before any retry, so a retry cannot orphan it.
    if ! remove_build_container; then
      cat -- "$stage/container-create.log" >&2
      echo "could not confirm that a failed container create left nothing behind" >&2
      return 1
    fi
    if [ "$create_status" -eq 124 ]; then
      cat -- "$stage/container-create.log" >&2
      return "$create_status"
    fi
    # A cached image can fail creation for unrelated reasons. Retry only when
    # the image or requested platform is missing. Pull in an interruptible job.
    run_docker_request interrupt docker image inspect --format '{{.Os}}/{{.Architecture}}{{with .Variant}}/{{.}}{{end}}' "$image" \
      > "$stage/image-platform" 2>/dev/null || inspect_status=$?
    if [ "$inspect_status" -eq 124 ]; then
      cat -- "$stage/container-create.log" >&2
      echo "docker image inspect did not finish within ${docker_request_timeout}s; stopped the Docker client" >&2
      return "$inspect_status"
    fi
    if [ "$inspect_status" -eq 0 ]; then
      IFS= read -r local_platform < "$stage/image-platform" || true
      case "$platform" in
        "" | "$local_platform" | "${local_platform%/v*}")
          cat -- "$stage/container-create.log" >&2
          return "$create_status"
          ;;
      esac
    fi
    run_build_worker group "${pull[@]}" "$image" || return
    create_status=0
    create_build_container "$@" || create_status=$?
    cat -- "$stage/container-create.log" >&2
    if [ "$create_status" -ne 0 ]; then
      return "$create_status"
    fi
  fi

  IFS= read -r id < "$stage/container-id" || return
  run_build_worker group docker start --attach "$id" || status=$?
  remove_build_container || return
  return "$status"
}
