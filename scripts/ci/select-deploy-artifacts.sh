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
artifacts="$(gh api "$run/artifacts?per_page=100" --paginate --slurp)"

ids="$(jq -er \
  --arg target "$target" --arg plan "$CHANGESET_PLAN_ARTIFACT_ID" \
  --argjson attempt "$GITHUB_RUN_ATTEMPT" --argjson servers "${SERVERS:-[]}" \
  --arg server_ids "${SERVER_ARTIFACT_IDS:-}" \
  --arg has_sites "$HAS_STATIC_SITES" --arg site_id "${SITE_ARTIFACT_ID:-}" '
  def positive_integer: type == "number" and . >= 1 and . == floor;
  def run_attempt: positive_integer and . <= $attempt;
  def only($description):
    if length == 1 then .[0]
    else error("Expected one \($description), found \(length)")
    end;
  def artifact_rows:
    .[0].total_count as $total
    | map(.artifacts | if type == "array" then . else error("Invalid artifacts page") end)
    | add
    | if type == "array" and length == $total then .
      else error("Incomplete artifacts list") end;
  def artifact_id($artifacts; $name):
    [$artifacts[] | select(.name == $name)]
    | only("artifact named \($name)")
    | if .expired == false and (.id | positive_integer) then .id
      else error("Unusable artifact \($name)") end;
  def server_artifact_id($artifacts; $name; $id):
    if ($id | type == "string" and test("^[1-9][0-9]*$")) then .
    else error("No valid build artifact ID for \($name)") end
    | [$artifacts[] | select((.id | positive_integer) and (.id | tostring) == $id)]
    | only("server artifact for \($name) with ID \($id)")
    | if .expired == false then . else error("Unusable server artifact \($id) for \($name)") end
    | .name as $artifact_name
    | ($artifact_name | split("-")[2] // "") as $built
    | if ($built | test("^[1-9][0-9]*$") and (tonumber | run_attempt))
        and $artifact_name == "server-\($plan)-\($built)-\($name)"
      then .id
      else error("Server artifact \($id) for \($name) does not belong to plan \($plan) or has an invalid name or attempt")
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

  artifact_rows as $artifacts
  | (if $has_sites == "true" then verify_sites($artifacts) else null end) as $site
  | if $target == "static-sites" and $site != null then $site
    elif $target == "servers" then
      ($server_ids | if . == "" then {} else fromjson end
        | if type == "object" then . else error("Expected server build artifact IDs by image name") end) as $producer_ids
      | ($servers | map(.imageName)) as $names
      | if ($names | length) == 0 or ($names | unique | length) != ($names | length)
        then error("Expected a nonempty list of distinct planned servers") else . end
      | [$names[] as $name | server_artifact_id($artifacts; $name; $producer_ids[$name])]
      | if (unique | length) == length then join(",")
        else error("Multiple planned servers selected the same artifact ID") end
    else error("No artifact selection for \($target)") end
' <<< "$artifacts")"
printf 'ids=%s\n' "$ids" >> "$GITHUB_OUTPUT"
