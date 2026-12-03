# SPDX-License-Identifier: FSL-1.1-ALv2

# Sourced by the image and kernel build wrappers, which each own one stage.
build_worker_kind=

run_build_worker() {
  local status=0
  build_worker_kind="$1"
  shift
  # Give Go and the Docker client their own process group. Signal the nested
  # kernel wrapper alone so it can stop its own worker or finish a rename.
  if [ "$build_worker_kind" = group ]; then
    set -m
  else
    set +m
  fi
  "$@" <&0 &
  build_worker_pid=$!
  # Bash handles trapped signals immediately while waiting for a background job.
  wait "$build_worker_pid" || status=$?
  build_worker_pid=
  set +m
  build_worker_kind=
  return "$status"
}

# PID of the running worker job, empty when none runs. Bash 3.2 (macOS) aborts
# on `$!` under `set -u` while the shell has not started any background job,
# even as `${!:-}`, and the cleanup handlers run before the first job whenever
# a failure comes early. The variable is initialised here, when the wrappers
# source this file, and run_build_worker sets and clears it. Keep it until no
# supported Bash needs the workaround.
build_worker_pid=

stop_build_worker() {
  local pid="$build_worker_pid"
  if [ -z "$build_worker_kind" ] || [ -z "$pid" ]; then
    return 0
  fi
  # The job table avoids sending a signal to a reused PID if the job has exited.
  if [ "$build_worker_kind" = wrapper ]; then
    kill -TERM %+ 2>/dev/null || true
  else
    kill -KILL %+ 2>/dev/null || true
  fi
  wait "$pid" 2>/dev/null || true
}

build_go() {
  cd "$repo" || return
  CGO_ENABLED=0 GOOS="$1" GOARCH="$2" exec go build "${@:3}"
}

# Sets bind_mount_arg to a `docker create --mount` value that binds the host
# path $1 at the container path $2, read-only when $3 is ro. Unlike `-v`, the
# value never splits on a colon in the host path. Docker reads --mount as CSV,
# so a source with a comma, a double quote or a line break is quoted as one
# CSV field with doubled quotes. The result goes into a variable because
# command substitution would trim trailing line breaks of the path.
bind_mount_arg=
set_bind_mount_arg() {
  local source="$1" field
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
# $stage/container-id, for example when the client died after the daemon
# created it. The name repeats the token so an operator can recognize it.
build_container_label=ownsand-build
build_container_token=

# Sets build_container_token to a name that is unique to this stage and
# process, and valid as a Docker container name (the stage basename starts
# with a dot, which Docker rejects).
set_build_container_token() {
  local name="${stage##*/}"
  build_container_token="ownsand-build-${name#.}-$$"
}

create_build_container() (
  # Let this short request settle before cleanup reads the container ID.
  trap '' HUP INT TERM
  # Record the identity before Docker can create anything.
  printf '%s\n' "$build_container_token" > "$stage/container-label" || exit
  exec docker create --pull=never \
    --name "$build_container_token" \
    --label "$build_container_label=$build_container_token" \
    "$@" > "$stage/container-id"
)

# Removes every container that carries this stage's label, whether or not its
# ID reached $stage/container-id, and confirms that none remains. Succeeds
# when no container was ever asked for. It fails when Docker cannot list or
# remove the containers, so the caller keeps the stage.
remove_build_container() (
  local token id ids
  if [ ! -s "$stage/container-label" ]; then
    return 0
  fi
  # Complete removal and clear the identity before the wrapper can handle a signal.
  trap '' HUP INT TERM
  IFS= read -r token < "$stage/container-label" || return
  if ! command -v docker >/dev/null 2>&1; then
    # Without a Docker client, create could not have run.
    rm -f -- "$stage/container-id" "$stage/container-label"
    return
  fi
  ids="$(docker ps --all --quiet --no-trunc --filter "label=$build_container_label=$token")" || return
  while IFS= read -r id; do
    if [ -n "$id" ]; then
      docker rm --force --volumes "$id" >/dev/null || return
    fi
  done <<< "$ids"
  # Removal is confirmed only when a second lookup finds nothing.
  ids="$(docker ps --all --quiet --no-trunc --filter "label=$build_container_label=$token")" || return
  if [ -n "$ids" ]; then
    return 1
  fi
  rm -f -- "$stage/container-id" "$stage/container-label"
)

# Prints the platform of the Docker daemon as os/arch (for example
# linux/arm64), or fails when Docker does not report a Linux platform.
# Docker reports the architecture as a Go name; map the machine names that
# other daemons report. The variant is not part of the result: an arm image of
# any variant counts as native, and a pull of linux/arm gets the variant that
# the daemon prefers.
docker_native_platform() {
  local os arch
  IFS=/ read -r os arch <<< "$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}' 2>/dev/null)" || return
  case "$arch" in
    x86_64) arch=amd64 ;;
    aarch64) arch=arm64 ;;
  esac
  if [ "$os" != linux ] || [ -z "$arch" ]; then
    return 1
  fi
  printf '%s/%s\n' "$os" "$arch"
}

# Sets platform to the daemon's platform when the user gave none and the
# cached $image is for another os or architecture. An unqualified create picks
# that cached image, create succeeds, and start then fails on a host without
# emulation. A missing image or an unknown daemon platform keeps the platform
# empty, so Docker chooses as before. An explicit platform is never changed.
select_default_build_platform() {
  local native cached cached_os cached_arch native_os native_arch
  if [ -n "$platform" ]; then
    return 0
  fi
  native="$(docker_native_platform)" || return 0
  cached="$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$image" 2>/dev/null)" || return 0
  IFS=/ read -r cached_os cached_arch _ <<< "$cached"
  IFS=/ read -r native_os native_arch _ <<< "$native"
  if [ "$cached_os" != "$native_os" ] || [ "$cached_arch" != "$native_arch" ]; then
    echo "cached $image is for $cached, not the Docker platform $native; using $native" >&2
    platform="$native"
  fi
}

run_build_container() {
  local platform="$1" local_platform id create_status status=0
  local -a pull=(docker pull)
  shift
  set_build_container_token
  select_default_build_platform
  if [ -n "$platform" ]; then
    set -- --platform "$platform" "$@"
    pull+=(--platform "$platform")
  fi
  if create_build_container "$@" 2> "$stage/container-create.log"; then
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
    # A cached image can fail creation for unrelated reasons. Retry only when
    # the image or requested platform is missing. Pull in an interruptible job.
    if local_platform="$(docker image inspect --format '{{.Os}}/{{.Architecture}}{{with .Variant}}/{{.}}{{end}}' "$image" 2>/dev/null)"; then
      case "$platform" in
        "" | "$local_platform" | "${local_platform%/v*}")
          cat -- "$stage/container-create.log" >&2
          return "$create_status"
          ;;
      esac
    fi
    run_build_worker group "${pull[@]}" "$image" || return
    create_build_container "$@" || return
  fi

  IFS= read -r id < "$stage/container-id" || return
  run_build_worker group docker start --attach "$id" || status=$?
  remove_build_container || return
  return "$status"
}
