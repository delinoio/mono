#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Fails when the plan of this deploy run is no longer current. A rerun of
# failed jobs reuses the outputs of the original `plan` job, so without this
# check an old run could overwrite the deployment of a newer run or release
# changesets that changed after planning. The plan is stale when:
#
# - a newer run of the deploy workflow on `main` started, even one that failed or was
#   cancelled, because it may already have deployed a newer revision. A newer
#   run whose first attempt still waits in the concurrency queue does not
#   count, and neither does a cancelled or queued run in which no job of any
#   attempt started (a later dispatch replaces a pending run of the group only
#   when the queue of 100 pending runs, `queue: max`, is full).
#   A queued rerun counts when an earlier attempt started a job;
# - `main` no longer contains the planned revision (rewound or rewritten);
# - a planned changeset is no longer on `main` (another run released it);
# - a planned changeset changed on `main` after planning (different blob);
# - the Changesets config or prerelease state (`.changeset/config.json` or
#   `.changeset/pre.json`) changed on `main` after planning.
#
# Every check of a round reads the same tip of `main`. When `main` moves during
# a round, the guard checks the new tip in another round. A changed package
# manifest or lockfile does not make the plan stale: `deploy-release.sh`
# replays the version commit on the new `main` and checks the result.
#
# A missing changeset entry is stale only if a complete tree proves it.
# The tree lookups report HTTP 404 as an error. Other API errors are retried.
#
# Environment:
#   CHANGESET_PLAN_FILE Path to the revision-bound changeset plan JSON.
#   REPOSITORY          owner/name of the GitHub repository.
#   WORKFLOW            file name of the deploy workflow, e.g. deploy.yml.
#   GITHUB_RUN_NUMBER   run number of this run (kept by reruns).
#   SHA                 planned revision; `main` must still contain it.
#   GH_TOKEN            token with contents: read and actions: read.
#   CHECK_RETRY_DELAY   optional seconds between retries (default 5).
#   RUNS_ONLY           `true` stops after the newer-run check. The release
#                       recovery (`release-recovery.sh`) uses it after it
#                       proved that the planned release already landed: the
#                       planned changesets are then gone from `main` and
#                       the version commit changed the manifests, so the
#                       other checks would always report a stale plan.
set -euo pipefail

# Empty arrays under `set -u` and `mapfile` need Bash 4.4 or newer.
if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
  echo "::error::$0 needs Bash 4.4 or newer, not $BASH_VERSION."
  exit 2
fi

retry_delay="${CHECK_RETRY_DELAY:-5}"
api_output=""
api_error=""

# Runs `gh api` with retries. Returns 0 on success, 4 on HTTP 404 and 1 on
# any other failure after three attempts. Stores stdout in `api_output`
# and stderr in `api_error` for the last attempt.
api() {
  local attempt status
  for attempt in 1 2 3; do
    status=0
    api_output="$(gh api "$@" 2>"$api_stderr_file")" || status=$?
    api_error="$(<"$api_stderr_file")"
    if (( status == 0 )); then
      return 0
    fi
    if [[ "$api_error" == *"(HTTP 404)"* ]]; then
      return 4
    fi
    if (( attempt < 3 )); then
      echo "::warning::gh api $1 failed (attempt $attempt of 3): $api_error"
      sleep "$retry_delay"
    fi
  done
  return 1
}

stale() {
  echo "::error::The plan is stale: $1 Start a new deployment instead of rerunning this one."
  exit 1
}

script_dir="$(CDPATH= cd -- "$(dirname "$0")" && pwd)"
source "$script_dir/changeset-plan.sh"
validate_changeset_plan

if [[ ! "${GITHUB_RUN_NUMBER:-}" =~ ^[0-9]+$ ]]; then
  echo "::error::GITHUB_RUN_NUMBER is not a number: ${GITHUB_RUN_NUMBER:-}"
  exit 1
fi

api_stderr_file="$(mktemp -t deploy-guard-gh.XXXXXXXX)"
trap 'rm -f -- "$api_stderr_file"' EXIT

# Collect newer runs on `main` that may have started. The API lists runs
# newest first and caps branch-filtered results at 1,000. If the scan
# reaches the cap, only a result at or below this run proves coverage.
newer_runs=""
run_history_limit=1000
run_count=0
reached=false
# Each newer run gets a kind (no empty TSV fields, because a tab is an IFS
# whitespace character and empty fields would collapse):
# - started: in progress, or completed without being cancelled;
# - probe: cancelled, or a rerun (attempt > 1) that waits in the queue; an
#   earlier attempt may have deployed, so its jobs decide;
# - queued: a first attempt that waits in the queue; ignored.
kind_filter='if .status == "in_progress" or (.status == "completed" and .conclusion != "cancelled") then "started"
  elif .status == "completed" or (.run_attempt // 1) > 1 then "probe"
  else "queued" end'
for (( page = 1; ; page++ )); do
  status=0
  api "repos/$REPOSITORY/actions/workflows/$WORKFLOW/runs?branch=main&per_page=100&page=$page" \
    --jq ".workflow_runs[] | [.id, .run_number, ($kind_filter)] | @tsv" \
    || status=$?
  if (( status != 0 )); then
    echo "::error::Could not list the runs of $WORKFLOW: $api_error"
    exit 1
  fi
  [[ -n "$api_output" ]] || break
  while IFS=$'\t' read -r run_id run_number kind; do
    (( run_count += 1 ))
    if (( run_number <= GITHUB_RUN_NUMBER )); then
      reached=true
    elif [[ "$kind" != "queued" ]]; then
      newer_runs+="$run_id"$'\t'"$run_number"$'\t'"$kind"$'\n'
    fi
  done <<< "$api_output"
  if [[ "$reached" == true ]] || (( run_count >= run_history_limit )); then
    break
  fi
done
while IFS=$'\t' read -r run_id run_number kind; do
  [[ -n "$run_id" ]] || continue
  if [[ "$kind" == "probe" ]]; then
    # `filter=all` covers every attempt: an earlier attempt of a rerun may
    # have deployed even when the latest attempt was cancelled or still
    # waits in the queue. Read every page until a started job appears.
    started=0
    for (( job_page = 1; ; job_page++ )); do
      status=0
      api "repos/$REPOSITORY/actions/runs/$run_id/jobs?filter=all&per_page=100&page=$job_page" \
        --jq '"\([.jobs[] | select(.started_at != null)] | length) \(.jobs | length)"' || status=$?
      if (( status != 0 )); then
        echo "::error::Could not list the jobs of run #$run_number: $api_error"
        exit 1
      fi
      read -r page_started page_jobs <<< "$api_output"
      if (( page_started > 0 )); then
        started=1
        break
      fi
      (( page_jobs > 0 )) || break
    done
    if (( started == 0 )); then
      echo "Ignoring run #$run_number: no job of any attempt started."
      continue
    fi
  fi
  stale "run #$run_number of $WORKFLOW started after this run #$GITHUB_RUN_NUMBER."
done <<< "$newer_runs"

if (( run_count >= run_history_limit )) && [[ "$reached" == false ]]; then
  echo "::error::Could not verify the plan: GitHub's workflow run history limit of 1,000 results was reached before finding run #$GITHUB_RUN_NUMBER of $WORKFLOW or an older run. Start a new deployment instead of rerunning this one."
  exit 1
fi

if [[ "${RUNS_ONLY:-}" == true ]]; then
  echo "No newer run of $WORKFLOW started after this run #$GITHUB_RUN_NUMBER."
  exit 0
fi

git_sha_filter='def git_sha: type == "string" and test("\\A[0-9a-f]{40}\\z");'

read_main() {
  if ! api "repos/$REPOSITORY/branches/main"; then
    echo "::error::Could not read the main branch: $api_error"
    exit 1
  fi
  if ! main_output="$(jq -ers "$git_sha_filter"'
      if length != 1 then error("expected one main branch response") else .[0] end
      | [.commit.sha, .commit.commit.tree.sha]
      | if all(.[]; git_sha) then @tsv else error("invalid main commit or tree SHA") end
    ' 2>"$api_stderr_file" <<< "$api_output")"; then
    echo "::error::Could not read the main branch: $(<"$api_stderr_file")"
    exit 1
  fi
}

# Validate the full nonrecursive tree before using any entry. Each path
# must name exactly one direct child.
tree_filter="$git_sha_filter"'
  if length != 1 or (.[0] | type != "object") then
    error("expected one Git tree object")
  else .[0] end
  | if .truncated == true then error("Git tree is truncated")
    elif .truncated != false or (.sha | git_sha | not) or (.tree | type != "array") then
      error("invalid Git tree response")
    elif .sha != $ref then error("Git tree SHA does not match the requested SHA")
    elif any(.tree[];
      type != "object"
      or (.path | (type == "string" and length > 0 and index("/") == null) | not)
      or (.type | IN("blob", "tree", "commit") | not)
      or (.sha | git_sha | not)) then error("invalid Git tree entry")
    elif (.tree | length) != (.tree | unique_by(.path) | length) then
      error("duplicate Git tree paths")
    else .tree end'

read_tree() {
  local ref="$1" lookup="$2" filter="$3"
  shift 3
  if ! api "repos/$REPOSITORY/git/trees/$ref"; then
    echo "::error::Could not read $lookup: $api_error"
    exit 1
  fi
  if ! tree_output="$(jq -ers --arg ref "$ref" "$@" "$tree_filter | $filter" \
      2>"$api_stderr_file" <<< "$api_output")"; then
    echo "::error::Could not read $lookup: $(<"$api_stderr_file")"
    exit 1
  fi
}

# Prints the SHA of the `.changeset` tree in the root tree, or nothing.
changeset_tree_filter='first(.[] | select(.path == ".changeset" and .type == "tree") | .sha) // ""'
# The Changesets files that decide the versions, as one JSON object.
settings_filter='([.[] | select(.type == "blob" and (.path == "config.json" or .path == "pre.json")) | {key: .path, value: .sha}] | from_entries | tojson)'

# Checks the planned changesets against the tip of `main` in `main_output`.
check_main() {
  local main_sha main_tree_sha base_tree_sha compare_status status
  local changeset_tree base_changeset_tree main_settings base_settings changed
  local id expected actual
  IFS=$'\t' read -r main_sha main_tree_sha <<< "$main_output"

  # The planned revision must still be on `main`. A `main` that was rewound or
  # rewritten after planning can keep a changeset with the same blob, but the
  # code to deploy is no longer on `main`.
  status=0
  api "repos/$REPOSITORY/compare/$SHA...$main_sha?per_page=100" \
    --jq '{status, base_tree: .base_commit.commit.tree.sha}' || status=$?
  case "$status" in
    0) ;;
    4) stale "the planned revision $SHA or the pinned main revision $main_sha is no longer in the repository." ;;
    *)
      echo "::error::Could not compare the planned revision with main: $api_error"
      exit 1
      ;;
  esac
  compare_status="$(jq -r '.status' <<< "$api_output")"
  case "$compare_status" in
    identical | ahead) ;;
    *) stale "main no longer contains the planned revision $SHA (compare status: $compare_status)." ;;
  esac
  # `identical` means that the trees are the same.
  base_tree_sha="$main_tree_sha"
  if [[ "$compare_status" == ahead ]] && ! base_tree_sha="$(jq -er \
      "$git_sha_filter"' .base_tree | if git_sha then . else error("invalid tree SHA of the planned revision") end' \
      2>"$api_stderr_file" <<< "$api_output")"; then
    echo "::error::Could not compare the planned revision with main: $(<"$api_stderr_file")"
    exit 1
  fi

  # Read the root tree from the pinned commit, then the subtree it names.
  # Both requests omit the recursive parameter so paths are direct children.
  read_tree "$main_tree_sha" "the root tree on main" "$changeset_tree_filter"
  changeset_tree="$tree_output"
  if [[ -z "$changeset_tree" ]]; then
    stale "the .changeset directory is no longer on main."
  fi

  # Match planned blobs against the directory listing in one jq call.
  read_tree "$changeset_tree" "the .changeset tree on main ($changeset_tree)" "$settings_filter"', (
    (map(select(.type == "blob") | {key: .path, value: .sha}) | from_entries) as $current
    | $plan[0].blobs | to_entries[]
    | [.key, .value, ($current[.key + ".md"] // "")] | @tsv
  )' --slurpfile plan "$CHANGESET_PLAN_FILE"
  main_settings="${tree_output%%$'\n'*}"
  checked=0
  while IFS=$'\t' read -r id expected actual; do
    if [[ -z "$actual" ]]; then
      stale ".changeset/$id.md is no longer on main; another run already released it."
    fi
    if [[ "$actual" != "$expected" ]]; then
      stale ".changeset/$id.md changed on main after planning."
    fi
    (( checked += 1 ))
  done <<< "${tree_output#*$'\n'}"

  # `changeset version` reads the Changesets config and prerelease state of the
  # planned revision. When `main` changed them, the versions of this plan can
  # be wrong for `main`. Compare the trees and not the changed files of the
  # comparison, because the API lists at most 300 changed files.
  if [[ "$base_tree_sha" != "$main_tree_sha" ]]; then
    read_tree "$base_tree_sha" "the root tree of the planned revision" "$changeset_tree_filter"
    base_changeset_tree="$tree_output"
    base_settings="{}"
    if [[ "$base_changeset_tree" == "$changeset_tree" ]]; then
      base_settings="$main_settings"
    elif [[ -n "$base_changeset_tree" ]]; then
      read_tree "$base_changeset_tree" "the .changeset tree of the planned revision ($base_changeset_tree)" "$settings_filter"
      base_settings="$tree_output"
    fi
    changed="$(jq -rn --argjson base "$base_settings" --argjson main "$main_settings" '
      [("config.json", "pre.json") | select($base[.] != $main[.]) | ".changeset/" + .] | join(", ")')"
    if [[ -n "$changed" ]]; then
      stale "main changed the Changesets settings since the plan ($changed); the release would not version or tag this deployment."
    fi
  fi
}

# Another merge can move `main` while the requests of one round run. Check the
# new tip then, so that the checks still describe one revision of `main`.
max_rounds=10
checked=0
read_main
for (( round = 1; ; round++ )); do
  checked_main="$main_output"
  check_main
  read_main
  if [[ "$main_output" == "$checked_main" ]]; then
    break
  fi
  if (( round >= max_rounds )); then
    echo "::error::Could not verify the plan: main moved during each of $max_rounds checks. Rerun the failed jobs."
    exit 1
  fi
  echo "main moved during verification; checking the new tip (round $round of $max_rounds)."
done

echo "The plan is current: no newer run, and all $checked planned changesets are unchanged on main."
