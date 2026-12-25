#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Release step of `.github/workflows/deploy.yml`. Run it in a checkout of the
# deployed revision after every selected deployment succeeded. It consumes the
# pending changesets, commits the versions and changelogs, tags the version
# commit and pushes `main` and the tags in one atomic push.
#
# Environment:
#   RELEASES             JSON array of {name, version} to tag (releases whose
#                        version advances).
#   SHA                  deployed revision; HEAD must be this commit.
#   CHANGESET_PLAN_FILE  Path to the revision-bound changeset plan JSON.
#   GITHUB_RUN_ID        optional run ID; the version commit records it
#                        (`Deployment run:`), so that `release-recovery.sh`
#                        binds a landed release to the run that made it.
#   GITHUB_STEP_SUMMARY  optional summary file.
#   DEPLOY_RELEASE_MAX_ATTEMPTS  optional push attempts (default 3 when unset); a positive
#                        decimal integer, where leading zeros are padding
#                        (`010` means 10).
set -euo pipefail

# Empty arrays under `set -u` and `mapfile` need Bash 4.4 or newer.
if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
  echo "::error::$0 needs Bash 4.4 or newer, not $BASH_VERSION."
  exit 2
fi

summary="${GITHUB_STEP_SUMMARY:-/dev/null}"
# Only an unset variable selects the default; an empty value is invalid.
max_attempts="${DEPLOY_RELEASE_MAX_ATTEMPTS-3}"
# Bash treats a leading zero as octal unless the base is explicit. Strip the
# padding and compare the decimal conversion with the unpadded digits to
# detect overflow.
if ! [[ "$max_attempts" =~ ^0*([1-9][0-9]*)$ ]] ||
  [[ "$((10#${BASH_REMATCH[1]}))" != "${BASH_REMATCH[1]}" ]]; then
  echo "::error::DEPLOY_RELEASE_MAX_ATTEMPTS must be a positive decimal integer in range."
  exit 1
fi
max_attempts="${BASH_REMATCH[1]}"

# A missing or malformed list would consume the changesets without tags.
# `[]` is valid: every release kept its version.
if ! jq -es 'length == 1 and (.[0] | type == "array" and all(.[]; type == "object" and (.name | type == "string" and length > 0) and (.version | type == "string" and length > 0)))' \
  <<< "${RELEASES:-}" > /dev/null 2>&1; then
  echo "::error::RELEASES is not a JSON list of releases: ${RELEASES:-<empty>}"
  exit 1
fi
script_dir="$(CDPATH= cd -- "$(dirname "$0")" && pwd)"
source "$script_dir/changeset-plan.sh"
validate_changeset_plan
if [[ "$(git rev-parse HEAD)" != "$SHA" ]]; then
  echo "::error::HEAD is not the deployed revision $SHA."
  exit 1
fi

# A process substitution would hide a failed `jq`, and the atomic push covers
# only the refs that it names, so a short list would publish the version commit
# without some tags. Stop before anything changes.
if ! expected_tags="$(jq 'length' <<< "$RELEASES")" ||
  ! tag_list="$(jq -r '.[] | "\(.name)@\(.version)"' <<< "$RELEASES")"; then
  echo "::error::Could not extract the release tags from RELEASES; nothing was versioned or pushed."
  exit 1
fi
tags=()
# A here-string of an empty list would still read one empty line.
if [[ -n "$tag_list" ]]; then
  mapfile -t tags <<< "$tag_list"
fi
if [[ "${#tags[@]}" != "$expected_tags" ]]; then
  echo "::error::Extracted ${#tags[@]} release tags from RELEASES, expected $expected_tags; nothing was versioned or pushed."
  exit 1
fi
planned_changesets="$(jq -er '.blobs | to_entries[] | [.key, .value] | @tsv' < "$CHANGESET_PLAN_FILE")"

# Consume exactly the changesets that this run deployed. A version bump can
# change a `workspace:<version>` range, so refresh the lockfile in the same
# commit to keep frozen installs working.
pnpm exec changeset version
# The version commit below must have the deployed revision as its parent, and
# its message carries the deployment record. The Changesets `commit` setting
# (`.changeset/config.json`, which `validate-changesets.sh` requires to be
# false) would make `changeset version` commit by itself, which leaves an
# empty staged diff and would end this script without a tag or push.
if [[ "$(git rev-parse HEAD)" != "$SHA" ]]; then
  echo "::error::changeset version created a commit; the Changesets \`commit\` setting in .changeset/config.json must be false. The version commit and tags were not pushed."
  exit 1
fi
# `changeset version` changes only the npm manifest of a native app. Copy that
# version to its Cargo and Tauri files in the same commit.
node "$script_dir/native-version.mjs" sync
pnpm install --lockfile-only --no-frozen-lockfile --ignore-scripts
git add -A
if git diff --cached --quiet; then
  # Only changesets of ignored packages were pending; Changesets keeps them.
  echo "::notice::changeset version changed nothing; no version commit or tag."
  echo "No version commit: the pending changesets release no versioned package." >> "$summary"
  exit 0
fi

message_file="$(mktemp)"
trap 'rm -f "$message_file"' EXIT
{
  printf 'chore(release): version deployed packages\n\n'
  printf 'Deployed revision: %s\n' "$SHA"
  if [[ -n "${GITHUB_RUN_ID:-}" ]]; then
    printf 'Deployment run: %s\n' "$GITHUB_RUN_ID"
  fi
  if (( ${#tags[@]} > 0 )); then
    printf '\n'
    printf -- '- %s\n' "${tags[@]}"
  fi
} > "$message_file"
git commit --quiet --file="$message_file"

# Tag the version commit, whose parent is the deployed revision, so each tag
# holds exactly the deployed tree plus the version files. The tags stay on
# this commit even when `main` gets a cherry-picked copy of it below.
version_commit="$(git rev-parse HEAD)"
tag_refspecs=()
for tag in "${tags[@]}"; do
  if git rev-parse --quiet --verify "refs/tags/$tag" > /dev/null; then
    echo "::error::Tag $tag already exists. Check the version in the pending changesets."
    exit 1
  fi
  git tag --annotate "$tag" --message "$tag deployed from $SHA" "$version_commit"
  tag_refspecs+=("refs/tags/$tag")
done

# Push `main` and every tag atomically, so a rejected push leaves neither on
# the remote. Retry only when `main` moved forward from the rejected push's
# lease tip. Replay the version commit on the new `main` and leave changesets
# merged later pending. A rejection with an unchanged tip fails at once.
expected_tip="$SHA"
for (( attempt = 1; ; attempt++ )); do
  if git push --atomic --force-with-lease="refs/heads/main:$expected_tip" \
    origin HEAD:refs/heads/main "${tag_refspecs[@]}"; then
    {
      echo "## Release"
      echo "Version commit on main: $(git rev-parse HEAD)"
      echo "Tagged version commit: $version_commit"
      if (( ${#tags[@]} > 0 )); then
        printf -- '- `%s`\n' "${tags[@]}"
      else
        echo "No tags: every release kept its version."
      fi
    } >> "$summary"
    exit 0
  fi
  git fetch --quiet origin main
  tip="$(git rev-parse origin/main)"
  if [[ "$tip" == "$expected_tip" ]]; then
    echo "::error::The push was rejected although main did not move. Check the main ruleset and existing tags."
    exit 1
  fi
  if ! git merge-base --is-ancestor "$expected_tip" "$tip"; then
    echo "::error::main was rewound or rewritten from expected tip $expected_tip to fetched tip $tip. The version commit and tags were not pushed."
    exit 1
  fi
  if (( attempt >= max_attempts )); then
    echo "::error::main kept moving; the version commit and tags were not pushed after $max_attempts attempts."
    exit 1
  fi
  # The cherry-pick would also succeed when `main` deleted a planned
  # changeset (both sides delete it), so check the planned changesets on the
  # fetched `main` first.
  while IFS=$'\t' read -r id blob; do
    if [[ "$(git rev-parse --quiet --verify "$tip:.changeset/$id.md" || true)" != "$blob" ]]; then
      echo "::error::.changeset/$id.md changed or was removed on main during the deployment; the version commit and tags were not pushed."
      exit 1
    fi
  done <<< "$planned_changesets"
  # `changeset version` saw only the manifests of the deployed revision. A
  # manifest or lockfile change on `main` (for example a new exact workspace
  # dependency on a released package) needs a fresh plan. So does a change of
  # the Changesets config or prerelease state (`.changeset/pre.json`), which
  # `changeset version` reads to assemble the versions.
  # `--no-renames` lists both paths of a rename, so a manifest renamed away
  # also counts.
  changed_manifests="$(git diff --no-renames --name-only "$SHA" "$tip" -- package.json '*/package.json' pnpm-lock.yaml pnpm-workspace.yaml .changeset/config.json .changeset/pre.json)"
  if [[ -n "$changed_manifests" ]]; then
    echo "::error::main changed package manifests or Changesets files during the deployment (${changed_manifests//$'\n'/, }); start a new deployment. The version commit and tags were not pushed."
    exit 1
  fi
  echo "::warning::main moved during the deployment; replaying the version commit (attempt $attempt of $max_attempts)."
  git reset --quiet --hard "$tip"
  git cherry-pick "$version_commit"
  expected_tip="$tip"
done
