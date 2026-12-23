#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Makes the Docker daemon use the `local` log driver, which rotates container
# logs (at most 100 MB per container by default), and keeps every other
# setting of the daemon configuration. `provision.sh` runs it as root; it can
# run again at any time:
#
#   configure-docker-logs.sh [daemon-config-file [provisioning-root]]
#
# Argument:
#   daemon-config-file  Docker daemon configuration; default
#                       /etc/docker/daemon.json.
#   provisioning-root  Check a running Caddy before any write or restart.
#                      The caller holds the proxy lock.
#
# The script handles the configuration file in one of these ways:
#   - The file is missing: create it with only the `log-driver` setting.
#   - The file is a JSON object whose top-level `log-driver` is already
#     `local`: leave it byte for byte as it is.
#   - The file is a JSON object with another `log-driver` value or none: set
#     the key and keep every other setting. If a retained logging option
#     key is unsupported by `local` on the installed Docker Engine, exit
#     before writing or restarting.
#   - The file is not valid JSON, or valid JSON that is not an object: print
#     a diagnostic and exit non-zero before it writes a file or restarts
#     Docker.
# The new content goes to a temporary file in the same directory, which
# replaces the configuration with one rename, so a failed write leaves the
# original file intact. An existing file keeps its permission bits and owner.
# With `max-file` 1 and no `compress` option, the script also writes
# `"compress": "false"`, because the local driver rejects a single compressed
# file. An explicit true `compress` with `max-file` 1 makes it exit before
# writing or restarting.
# After a successful write, restart Docker and verify its active log driver.
# For an unchanged file, check the active driver first. Restart if the check
# fails, times out or reports another driver, for example after an interrupted
# run. That restart applies the retained `log-opts`, so they get the same
# checks first. A failed check exits before the restart. The script does not
# rewrite this file, so it also rejects `max-file` 1 without `compress`. A
# daemon that reports `local` returns without these checks.
# Every query of the active driver stops after 25 seconds (GNU `timeout` with
# SIGKILL), so a daemon that accepts the connection but never answers cannot
# block provisioning while it holds the proxy lock. A timeout of the first
# query takes the restart path (after the route guard, if any). A timeout
# after the restart prints a diagnostic and exits non-zero.
#
# The JSON handling needs python3 and the deadline needs GNU coreutils
# `timeout`; Ubuntu 24.04 images include both and the script adds no package.
set -euo pipefail

if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
  echo "error: configure-docker-logs.sh needs Bash 4.4 or newer, not $BASH_VERSION." >&2
  exit 2
fi
if (( $# > 2 )); then
  echo "usage: configure-docker-logs.sh [daemon-config-file [provisioning-root]]" >&2
  exit 2
fi
if ! command -v python3 > /dev/null 2>&1; then
  echo "error: configure-docker-logs.sh needs python3 to edit the Docker daemon configuration." >&2
  exit 1
fi

if ! command -v timeout > /dev/null 2>&1; then
  echo "error: configure-docker-logs.sh needs GNU coreutils timeout to bound the Docker log driver query." >&2
  exit 1
fi

config="${1:-/etc/docker/daemon.json}"
restart_guard=()
if (( $# == 2 )); then
  restart_guard=("$(dirname "${BASH_SOURCE[0]}")/start-caddy.sh" --check-routes-before-restart "$2")
fi

# Takes a mode, the configuration path and the optional route guard command.
#
# `apply` sets the local log driver. Exit codes: 0 = file already sets it
# (nothing checked or written), 10 = file written, anything else = failure with
# a diagnostic on standard error and the original file intact.
#
# `recovery` checks a file that already sets the driver before a restart applies
# it, and never writes. Exit codes: 0 = the restart may proceed, anything else
# = rejected with a diagnostic on standard error.
config_step() {
  python3 - "$@" << 'PY'
import json
import os
import re
import stat
import subprocess
import sys
import tempfile

mode = sys.argv[1]
path = sys.argv[2]
restart_guard = sys.argv[3:]
# Write next to the real file when the configuration is a symbolic link, so
# the rename replaces the file and keeps the link.
path = os.path.realpath(path)
directory = os.path.dirname(path)


def fail(message):
    print(f"error: {message}", file=sys.stderr)
    sys.exit(1)


def reject_constant(literal):
    raise ValueError(f"unexpected literal {literal}")


def docker_ce_version():
    try:
        # The standard Docker CE systemd unit starts this binary. The Docker
        # client and the currently running daemon can have different versions.
        output = subprocess.check_output(
            ["/usr/bin/dockerd", "--version"],
            stderr=subprocess.DEVNULL,
            encoding="utf-8",
            timeout=5,
        )
        match = re.fullmatch(
            r"Docker version ([0-9]+)\.([0-9]+)\.([0-9]+), build \S+",
            output.strip(),
        )
        if match:
            return tuple(map(int, match.groups()))
    except (OSError, subprocess.SubprocessError, ValueError):
        pass
    return None


try:
    with open(path, "rb") as handle:
        raw = handle.read()
    existing = os.stat(path)
except FileNotFoundError:
    raw = None
    existing = None
except OSError as error:
    fail(f"cannot read {path}: {error}")

if raw is None:
    config = {}
else:
    try:
        config = json.loads(raw.decode("utf-8"), parse_constant=reject_constant)
    except (UnicodeDecodeError, ValueError) as error:
        fail(f"{path} is not valid JSON ({error}); fix or remove it, then run again")
    if not isinstance(config, dict):
        fail(f"{path} must hold a JSON object, not {type(config).__name__}")


def check_log_options(options):
    """Reject log-opts that the local log driver cannot use.

    Return True when the file must also set `compress` to false.
    """
    if options is None:
        return False
    if not isinstance(options, dict):
        fail(f"{path} must hold a JSON object or null for log-opts")
    # Match Moby's local.LogOptKeys and the built-in keys that
    # logger.ValidateLogOpts filters out, including the dual-logging cache
    # keys registered by logger/loggerutils/cache.
    baseline_local_keys = {"max-file", "max-size", "compress"}
    attribute_keys = {"labels", "labels-regex", "env", "env-regex", "tag"}
    versioned_keys = attribute_keys | {f"cache-{key}" for key in attribute_keys}
    supported_keys = (
        baseline_local_keys
        | {f"cache-{key}" for key in baseline_local_keys}
        | {"mode", "max-buffer-size", "cache-disabled"}
        | versioned_keys
    )
    unsupported = options.keys() - supported_keys
    if unsupported:
        keys = ", ".join(repr(key) for key in sorted(unsupported))
        fail(
            f"{path} has log-opts keys unsupported by the local log driver ({keys}). "
            "Review log-opts before rerunning provisioning."
        )
    needs_version_check = options.keys() & versioned_keys
    if needs_version_check:
        # Docker Engine 29.5.0 added these keys to the local driver's allowlist
        # and the matching cache keys to the dual-logging cache validator.
        version = docker_ce_version()
        if version is None or version < (29, 5, 0):
            keys = ", ".join(repr(key) for key in sorted(needs_version_check))
            reason = (
                "could not verify a stable release from /usr/bin/dockerd --version"
                if version is None
                else f"found Docker Engine {'.'.join(map(str, version))}"
            )
            fail(
                f"{path} has local log-opts keys ({keys}) that require "
                f"Docker Engine 29.5.0 or newer ({reason}). "
                "Review log-opts before rerunning provisioning."
            )

    # The local driver rejects compression of a single log file: Docker
    # Engine refuses to start a container with `max-file` 1 and `compress`
    # enabled, and `compress` defaults to enabled for `local`. The json-file
    # driver accepts `max-file` 1 without `compress`, so a migrated
    # configuration must turn compression off explicitly.
    max_file = options.get("max-file")
    if max_file is None or isinstance(max_file, bool):
        return False
    try:
        single_file = int(str(max_file).strip()) == 1
    except ValueError:
        return False
    if not single_file:
        return False
    compress = options.get("compress")
    if compress is None:
        return True
    # Docker parses the value with Go's strconv.ParseBool.
    if isinstance(compress, bool):
        enabled = compress
    else:
        enabled = str(compress).strip() in {
            "1", "t", "T", "TRUE", "true", "True",
        }
    if enabled:
        fail(
            f"{path} sets log-opts 'max-file' to 1 and 'compress' "
            "to a true value, which the local log driver rejects. "
            "Set 'compress' to \"false\" or raise 'max-file', "
            "then run again."
        )
    return False


if mode == "apply" and config.get("log-driver") == "local":
    sys.exit(0)

options = config.get("log-opts")
needs_compress_off = check_log_options(options)
if mode == "recovery":
    if needs_compress_off:
        fail(
            f"{path} sets log-opts 'max-file' to 1 without 'compress', which "
            "the local log driver rejects. Set 'compress' to \"false\" or "
            "raise 'max-file', then run again."
        )
    sys.exit(0)
if needs_compress_off:
    options["compress"] = "false"

# Guard before publishing the change so a later daemon start cannot pick up
# a configuration written by a provisioning run that rejected the routes.
if restart_guard:
    try:
        if subprocess.run(restart_guard).returncode != 0:
            sys.exit(1)
    except OSError as error:
        fail(f"could not run the Caddy route check: {error}")

config["log-driver"] = "local"
content = (json.dumps(config, indent=2, ensure_ascii=False) + "\n").encode("utf-8")

temporary = None
try:
    descriptor, temporary = tempfile.mkstemp(
        prefix=".daemon.json.", suffix=".tmp", dir=directory
    )
    with os.fdopen(descriptor, "wb") as handle:
        handle.write(content)
        handle.flush()
        mode = stat.S_IMODE(existing.st_mode) if existing else 0o644
        os.fchmod(handle.fileno(), mode)
        if existing:
            try:
                os.fchown(handle.fileno(), existing.st_uid, existing.st_gid)
            except PermissionError:
                # Only root can change the owner; the owner of a file that
                # root did not create is not worth a failed provisioning.
                pass
        os.fsync(handle.fileno())
    os.replace(temporary, path)
    temporary = None
except OSError as error:
    fail(f"cannot write {path}: {error}; the original file is unchanged")
finally:
    if temporary is not None:
        try:
            os.unlink(temporary)
        except OSError:
            pass
# The rename is done. Syncing the directory only makes it durable across a
# power loss, so a failure here must not report the written file as unchanged.
try:
    directory_descriptor = os.open(directory, os.O_RDONLY)
    try:
        os.fsync(directory_descriptor)
    finally:
        os.close(directory_descriptor)
except OSError:
    pass
sys.exit(10)
PY
}

status=0
config_step apply "$config" "${restart_guard[@]}" || status=$?

# Exit status of GNU timeout when it had to send SIGKILL (128 + 9).
readonly log_query_killed_status=137

active_log_driver() {
  # Query the system daemon even if the caller has selected another context.
  # A daemon that accepts the connection but never answers would hold the
  # caller's proxy lock forever, so stop each query after 25 seconds. Kill
  # the process group with SIGKILL so a client that ignores TERM cannot
  # outlive the limit.
  DOCKER_CONTEXT= timeout --signal=KILL 25s docker --host unix:///var/run/docker.sock info --format '{{.LoggingDriver}}'
}

case "$status" in
  0)
    query_status=0
    driver="$(active_log_driver 2>/dev/null)" || query_status=$?
    if (( query_status == 0 )) && [[ "$driver" == local ]]; then
      echo "Docker already uses the local log driver; $config is unchanged."
      exit 0
    fi
    if (( query_status == log_query_killed_status )); then
      echo "warning: Docker did not report its active log driver within 25 seconds; it needs a restart to apply the local log driver." >&2
    fi
    # The restart applies the whole file, so check its retained log options
    # as a switch to the local driver does.
    if ! config_step recovery "$config"; then
      echo "error: $config was not changed and Docker was not restarted." >&2
      exit 1
    fi
    if (( ${#restart_guard[@]} )); then
      "${restart_guard[@]}"
    fi
    echo "$config already sets the local log driver; restarting Docker to apply it."
    ;;
  10)
    echo "Set the local log driver in $config; restarting Docker."
    ;;
  *)
    echo "error: $config was not changed and Docker was not restarted." >&2
    exit 1
    ;;
esac

if ! systemctl restart docker; then
  echo "error: could not restart Docker to apply the local log driver from $config." >&2
  exit 1
fi
query_status=0
driver="$(active_log_driver)" || query_status=$?
if (( query_status == log_query_killed_status )); then
  echo "error: Docker did not report its active log driver within 25 seconds after restart; the local log driver is not confirmed." >&2
  exit 1
elif (( query_status != 0 )); then
  echo "error: could not read Docker's active log driver from the local socket after restart." >&2
  exit 1
fi
if [[ "$driver" != local ]]; then
  echo "error: Docker reports log driver ${driver@Q} after restart; expected local." >&2
  exit 1
fi
echo "Docker uses the local log driver."
