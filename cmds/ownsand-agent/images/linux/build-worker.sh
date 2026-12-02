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
  # Bash handles trapped signals immediately while waiting for a background job.
  wait "$!" || status=$?
  set +m
  build_worker_kind=
  return "$status"
}

stop_build_worker() {
  local pid="${!:-}"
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

create_build_container() (
  # Let this short request settle before cleanup reads the container ID.
  trap '' HUP INT TERM
  exec docker create --pull=never "$@" > "$stage/container-id"
)

remove_build_container() (
  local id
  if [ ! -s "$stage/container-id" ]; then
    return 0
  fi
  # Complete removal and clear the ID before the wrapper can handle a signal.
  trap '' HUP INT TERM
  IFS= read -r id < "$stage/container-id" &&
    docker rm --force --volumes "$id" >/dev/null &&
    rm -- "$stage/container-id"
)

run_build_container() {
  local platform="$1" local_platform id create_status status=0
  local -a pull=(docker pull)
  shift
  if [ -n "$platform" ]; then
    set -- --platform "$platform" "$@"
    pull+=(--platform "$platform")
  fi
  if create_build_container "$@" 2> "$stage/container-create.log"; then
    cat -- "$stage/container-create.log" >&2
  else
    create_status=$?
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
