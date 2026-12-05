#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Provider helpers of `.github/workflows/deploy.yml`. The exit code of
# `wrangler pages deploy` is not a deployment verdict: the CLI can exit 0
# before the deployment has a final status. These helpers read the deployment
# ID and wait for an explicit terminal status. VPS server deployments need
# no helper: `vps-deploy.sh` waits for the health check itself and its
# exit code is the verdict.
#
# Usage:
#   deploy-provider.sh pages-id <wrangler-output-file>
#   deploy-provider.sh wait-pages <project> <deployment-id>
#
# Environment:
#   CLOUDFLARE_API_TOKEN, CLOUDFLARE_ACCOUNT_ID  for wait-pages.
#   DEPLOY_POLL_INTERVAL  seconds between status reads (default 10).
#   DEPLOY_POLL_TIMEOUT   seconds before giving up (default 600).
#   DEPLOY_POLL_ERRORS    failed status reads in a row before giving up
#                         (default 5).
# DEPLOY_POLL_INTERVAL and DEPLOY_POLL_TIMEOUT are non-negative decimal
# integers (leading zeros are decimal) of at most 86400 seconds (24 hours),
# so `SECONDS + timeout` and the `timeout` argument cannot overflow or wrap.
# A value outside that range, or one that is not a decimal integer, ends the
# script with exit status 2 before any status read starts.
set -euo pipefail

# The other deploy scripts need Bash 4.4, so keep one minimum.
if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
  echo "::error::$0 needs Bash 4.4 or newer, not $BASH_VERSION." >&2
  exit 2
fi

# GNU coreutils `timeout` (`gtimeout` when Homebrew installs it with a prefix).
timeout_command=""
for candidate in timeout gtimeout; do
  if command -v "$candidate" > /dev/null; then
    timeout_command="$candidate"
    break
  fi
done

# Prints the last `pages-deploy` deployment ID of a Wrangler output file
# (`WRANGLER_OUTPUT_FILE_PATH`, newline-delimited JSON). Lines that are not
# valid JSON are skipped, and a missing, unreadable or non-file path reports
# the same "no deployment id" error instead of a raw jq failure.
pages_id() {
  local id=""
  if [[ -f "$1" && -r "$1" ]]; then
    # jq reads the file from standard input: a relative name that starts with
    # `-` would be parsed as a jq option when it is passed as an argument.
    # `|| true` keeps errexit/pipefail from ending the script before the
    # error branch below when jq still fails on the file.
    id="$(jq -R -r 'fromjson? | objects | select(.type == "pages-deploy") | .deployment_id | select(type == "string" and length > 0)' < "$1" 2>/dev/null | tail -n 1)" || true
  fi
  if [[ -z "$id" ]]; then
    echo "::error::wrangler pages deploy returned no deployment id." >&2
    return 1
  fi
  echo "$id"
}

# The largest value of DEPLOY_POLL_INTERVAL and DEPLOY_POLL_TIMEOUT, in seconds.
readonly max_poll_seconds=86400

# Prints the decimal value of a seconds setting. Leading zeros are decimal,
# not octal. Fails with a field-specific error when the value is not a
# non-negative decimal integer of at most `max_poll_seconds`. The digit count
# is checked before the arithmetic comparison, so a huge digit string cannot
# wrap around in Bash's 64-bit arithmetic.
# Arguments: setting name, value.
poll_seconds() {
  local name="$1" value="$2"
  if [[ "$value" =~ ^0*([1-9][0-9]*|0)$ ]] &&
    (( ${#BASH_REMATCH[1]} <= ${#max_poll_seconds} )) &&
    (( BASH_REMATCH[1] <= max_poll_seconds )); then
    echo "${BASH_REMATCH[1]}"
    return 0
  fi
  echo "::error::$name must be a non-negative decimal integer of at most $max_poll_seconds seconds." >&2
  return 2
}

# Polls the status until `classify` reports success or failure. Each status
# read runs as `bash $0 <read-command> <name> <id>` under `timeout`, so a stalled
# request cannot outlive the deadline, and a result that arrives after the
# deadline is not accepted. Tolerates up to `max_errors` failed reads in a
# row; the deployment may still succeed.
# Arguments: label, timeout, read command, classify function, name, id.
poll() {
  local label="$1" timeout="$2" read_command="$3" classify="$4" name="$5" id="$6"
  local interval="${DEPLOY_POLL_INTERVAL:-10}"
  local max_errors="${DEPLOY_POLL_ERRORS:-5}"
  # Compare the decimal conversion with the unpadded digits to detect overflow.
  if ! [[ "$max_errors" =~ ^0*([1-9][0-9]*|0)$ ]] ||
    [[ "$((10#${BASH_REMATCH[1]}))" != "${BASH_REMATCH[1]}" ]]; then
    echo "::error::DEPLOY_POLL_ERRORS must be a non-negative decimal integer in range." >&2
    return 2
  fi
  max_errors="${BASH_REMATCH[1]}"
  # Validate before any deadline is computed or any status read starts. The
  # helper removes leading zeros, which Bash would treat as octal.
  interval="$(poll_seconds DEPLOY_POLL_INTERVAL "$interval")" || return 2
  timeout="$(poll_seconds DEPLOY_POLL_TIMEOUT "$timeout")" || return 2
  # GNU timeout only: a status process that ignores SIGTERM (for example a hung
  # curl) would keep the command substitution's pipe open and hold the poll
  # past the deadline, so GNU timeout sends SIGKILL, which it delivers to the
  # whole process group of the read. Do not pass the option to uutils timeout
  # (the default on Ubuntu 26.04): it sends SIGKILL to the direct child only,
  # so the read's children would keep the pipe open, while its default SIGTERM
  # already reaches the whole group. Remove the distinction when uutils timeout
  # signals the process group on SIGKILL too.
  local value="" errors=0 deadline=$((SECONDS + timeout)) verdict remaining
  while (( (remaining = deadline - SECONDS) > 0 )); do
    if ! value="$("$timeout_command" "${timeout_options[@]}" "$remaining" bash "$0" "$read_command" "$name" "$id")" || (( SECONDS >= deadline )); then
      (( SECONDS < deadline )) || break
      if (( ++errors >= max_errors )); then
        echo "::error::Could not read the status of $label $max_errors times in a row."
        return 1
      fi
      echo "::warning::Could not read the status of $label (failure $errors of $max_errors)."
      nap
      continue
    fi
    errors=0
    verdict="$("$classify" "$value")"
    case "$verdict" in
      success) echo "$label: $value"; return 0 ;;
      failure) echo "::error::$label ended with $value."; return 1 ;;
    esac
    echo "$label: ${value:-not listed yet}"
    nap
  done
  echo "::error::$label did not finish within $timeout seconds (last status: ${value:-unknown})."
  return 1
}

# Sleeps for the poll interval, but not past the deadline.
nap() {
  local left=$((deadline - SECONDS))
  (( left > 0 )) || return 0
  sleep "$(( interval < left ? interval : left ))"
}

# Status read. `$1` is the project and `$2` the deployment ID.
pages_status() {
  local project="$1" id="$2"
  # Require one JSON value and three status tokens. jq -e counts a missing
  # result as a failed read so poll can retry it.
  curl -fsS --retry 3 \
    -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" \
    "https://api.cloudflare.com/client/v4/accounts/$CLOUDFLARE_ACCOUNT_ID/pages/projects/$project/deployments/$id" \
    | jq -ers '
        select(length == 1) | .[0].result
        | [.environment, .latest_stage.name, .latest_stage.status]
        | select(all(.[]; type == "string" and test("\\A[^[:space:][:cntrl:]]+\\z")))
        | join(" ")
      '
}

# A preview deployment never updates production, for example when the
# project's production branch is not `main`; treat it as a failure.
pages_classify() {
  case "$1" in
    "production deploy success") echo success ;;
    production" "*" failure" | production" "*" canceled") echo failure ;;
    production" "*) echo pending ;;
    *) echo failure ;;
  esac
}

# Prints the usage line and exits with status 2. The `*)` branch of the command
# dispatch and the argument-count check below share it.
usage() {
  echo "usage: $0 pages-id <file> | wait-pages <project> <id>" >&2
  exit 2
}

command="${1:-}"
# `set -u` would stop a missing positional argument with a Bash diagnostic and
# exit status 1, so count the arguments of each subcommand before dispatch.
# `read-pages` is the internal status read of `poll` and stays out of the
# usage line.
case "$command" in
  pages-id) required_arguments=1 ;;
  read-pages | wait-pages) required_arguments=2 ;;
  *) required_arguments=0 ;;
esac
if (( $# <= required_arguments )); then
  usage
fi

case "$command" in
  pages-id) pages_id "$2" ;;
  read-pages) pages_status "$2" "$3" ;;
  wait-pages)
    if [[ -z "$timeout_command" ]]; then
      echo "::error::$0 $command needs GNU coreutils timeout (or gtimeout)." >&2
      exit 2
    fi
    # `env` bypasses a shell function that stands in for timeout in tests.
    timeout_options=()
    if LC_ALL=C env "$timeout_command" --version 2> /dev/null | grep -q 'GNU coreutils'; then
      timeout_options=(--signal=KILL)
    fi
    project="$2" id="$3"
    poll "Pages deployment $id of $project" "${DEPLOY_POLL_TIMEOUT:-600}" read-pages pages_classify "$project" "$id"
    ;;
  *) usage ;;
esac
