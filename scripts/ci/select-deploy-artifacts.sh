#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Resolve immutable artifact IDs within this run and changeset plan. Planners
# can record a newer revision than the dispatch SHA, so the plan artifact ID
# binds the builds to the revision checked by check-pending-changesets.sh.
set -euo pipefail

target="$1"
if [[ ! "$CHANGESET_PLAN_ARTIFACT_ID" =~ ^[1-9][0-9]*$ ]]; then
  echo "::error::No valid changeset plan artifact ID for $target." >&2
  exit 1
fi

run="repos/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID"
jobs='[]'
if [[ "$target" == servers ]]; then
  # Include previous executions for matrix jobs that a failed-jobs rerun
  # did not rebuild. The latest execution of each job must have succeeded.
  # A failed-jobs rerun lists every job that it did not run again under the
  # new attempt too: a copy with a new job ID and the new run_attempt, but
  # with the start time, completion time and runner of the original
  # execution. A copy uploads nothing, so its artifact keeps the attempt
  # number of the original execution.
  jobs="$(gh api "$run/jobs?filter=all&per_page=100" --paginate --slurp)"
fi
artifacts="$(gh api "$run/artifacts?per_page=100" --paginate --slurp)"

ids="$(printf '%s\n' "$jobs" "$artifacts" | jq -ers \
  --arg target "$target" --arg plan "$CHANGESET_PLAN_ARTIFACT_ID" \
  --argjson attempt "$GITHUB_RUN_ATTEMPT" --argjson servers "${SERVERS:-[]}" \
  --arg has_sites "$HAS_STATIC_SITES" --arg site_id "${SITE_ARTIFACT_ID:-}" '
  def positive_integer: type == "number" and . >= 1 and . == floor;
  def run_attempt: positive_integer and . <= $attempt;
  def only($description):
    if length == 1 then .[0]
    else error("Expected one \($description), found \(length)")
    end;
  def rows($key):
    .[0].total_count as $total
    | map(.[$key] | if type == "array" then . else error("Invalid \($key) page") end)
    | add
    | if type == "array" and length == $total then .
      else error("Incomplete \($key) list") end;
  def artifact_id($artifacts; $name):
    [$artifacts[] | select(.name == $name)]
    | only("artifact named \($name)")
    | if .expired == false and (.id | positive_integer) then .id
      else error("Unusable artifact \($name)") end;
  # The execution of a job: its start time, completion time and runner. A
  # copy that a failed-jobs rerun lists under a later attempt has the same
  # execution as the original job. Null when a field is missing.
  def execution:
    [.started_at, .completed_at, .runner_id]
    | if all(.[]; . != null) then . else null end;
  def server_attempt($jobs; $name):
    [$jobs[] | select(.name == "Build server " + $name)]
    | if all(.[]; .run_attempt | run_attempt) then .
      else error("Invalid build attempt for \($name)") end
    | . as $builds
    | group_by(.run_attempt) | last // []
    | only("latest build job for \($name)")
    | if .status == "completed" and .conclusion == "success" then .
      else error("Latest build of \($name) did not succeed") end
    | execution as $execution
    | if $execution == null then .run_attempt
      else [$builds[] | select(execution == $execution) | .run_attempt] | min
      end;
  def verify_sites($artifacts):
    if ($site_id | test("^[1-9][0-9]*$")) then .
    else error("No valid static-site build artifact ID") end
    | [$artifacts[] | select((.id | tostring) == $site_id)]
    | only("static-site artifact with ID \($site_id)")
    | .name as $name
    | if ($name | test("^static-sites-\($plan)-[1-9][0-9]*$"))
        and ($name | split("-") | last | tonumber | run_attempt)
      then artifact_id($artifacts; $name)
      else error("Static-site build artifact \($site_id) does not belong to plan \($plan)")
      end;

  (.[1] | rows("artifacts")) as $artifacts
  | (if $has_sites == "true" then verify_sites($artifacts) else null end) as $site
  | if $target == "static-sites" and $site != null then $site
    elif $target == "servers" then
      (.[0] | rows("jobs")) as $jobs
      | ($servers | map(.imageName)) as $names
      | if ($names | length) == 0 or ($names | unique | length) != ($names | length)
        then error("Expected a nonempty list of distinct planned servers") else . end
      | [$names[] as $name | server_attempt($jobs; $name) as $built
        | artifact_id($artifacts; "server-\($plan)-\($built)-\($name)")]
      | if (unique | length) == length then join(",")
        else error("Multiple planned servers selected the same artifact ID") end
    else error("No artifact selection for \($target)") end
')"
printf 'ids=%s\n' "$ids" >> "$GITHUB_OUTPUT"
