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
#   DEPLOY_RELEASE_MAX_ATTEMPTS  optional push attempts (default 5 when unset); a positive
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
max_attempts="${DEPLOY_RELEASE_MAX_ATTEMPTS-5}"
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
# Workaround: the Changesets changelog generator indents the blank lines of a
# changeset body, and the formatter rejects that. The `format` job checks the
# files that a push changes, so such a version commit fails CI on `main`.
# Format only the changelogs that this run changed. A formatter failure must
# not stop the release of a deployment that already ran. Remove this when the
# generator writes changelogs that the formatter accepts.
mapfile -d '' changelogs < <(git ls-files -z --modified --others --exclude-standard -- CHANGELOG.md '*/CHANGELOG.md')
if [[ "${#changelogs[@]}" -gt 0 ]] && ! pnpm exec rs fmt "${changelogs[@]}"; then
  echo "::warning::Could not format the changelogs; the version commit can fail the format check."
fi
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
    # Scoped package names such as `@apps/docs` would be a bare mention in a
    # commit message on `main`. Wrap each tag in backticks (see "GitHub mention
    # quoting" in docs/repository-workflow-contract.md).
    printf -- '- `%s`\n' "${tags[@]}"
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

replay_failed() {
  echo "::error::$1 Start a new deployment. The version commit and tags were not pushed."
  exit 1
}

# Prints each range with a version on a released package in the manifest at
# `$1` (a Git object name). `workspace:*`, `workspace:^` and `workspace:~`
# follow every version, and so does a relative path (`workspace:../a`). A pnpm
# alias (`workspace:a@1.2.3`) names the package in the value.
versioned_ranges() {
  git show "$1" 2> /dev/null | jq -r --argjson releases "$RELEASES" '
    ($releases | map(.name)) as $names
    | (.dependencies, .devDependencies, .optionalDependencies, .peerDependencies) // {}
    | to_entries[]
    | select(.value | test("^workspace:\\.\\.?/") | not)
    | . + ((.value | capture("^workspace:(?<key>@?[^@]+)@(?<range>.*)$") | {key, value: "workspace:\(.range)"}) // {})
    | select(.key | IN($names[]))
    | select(.value | IN("*", "workspace:*", "workspace:^", "workspace:~") | not)
    | "\(.key)@\(.value)"' || true
}

# Applies the version commit to the checked-out tip of `main`, given as $1. The
# tags stay on the original commit, so only the consistency of `main` matters
# here. `main` can have other package manifests than the deployed revision.
replay_version_commit() {
  local tip="$1" conflicts changed_manifests manifests versions release path range deployed_ranges
  if ! git cherry-pick "$version_commit"; then
    conflicts="$(git diff --name-only --diff-filter=U)"
    replay_failed "The version commit conflicts with main (${conflicts//$'\n'/, })."
  fi
  changed_manifests="$(git diff --no-renames --name-only "$SHA" "$tip" -- package.json '*/package.json' pnpm-lock.yaml pnpm-workspace.yaml)"
  [[ -n "$changed_manifests" ]] || return 0
  echo "main changed package manifests during the deployment (${changed_manifests//$'\n'/, }); checking the replayed version commit."

  # Git can apply a version to a renamed file, and `main` can have removed or
  # renamed a released package. Each planned version must be in a manifest.
  manifests="$(git ls-files -- package.json '*/package.json')"
  versions="$(while IFS= read -r path; do
    jq -r '"\(.name)@\(.version)"' "$path" || true
  done <<< "$manifests")"
  for release in "${tags[@]}"; do
    if ! grep -qxF -- "$release" <<< "$versions"; then
      replay_failed "main has no package manifest for $release after the replay."
    fi
  done
  # `changeset version` updated the ranges of the deployed revision only. A
  # range with a version that `main` added can exclude the new version, and
  # pnpm does not reject it.
  while IFS= read -r path; do
    [[ "$path" == package.json || "$path" == */package.json ]] || continue
    deployed_ranges="$(versioned_ranges "$version_commit:$path")"
    while IFS= read -r range; do
      [[ -n "$range" ]] || continue
      if ! grep -qxF -- "$range" <<< "$deployed_ranges"; then
        replay_failed "$path on main has the range $range, which changeset version did not update."
      fi
    done <<< "$(versioned_ranges "HEAD:$path")"
  done <<< "$changed_manifests"
  # The new versions and the manifests of `main` can need another lockfile.
  if ! pnpm install --lockfile-only --no-frozen-lockfile --ignore-scripts; then
    replay_failed "pnpm could not update the lockfile for the versions on main."
  fi
  if ! git diff --quiet -- pnpm-lock.yaml; then
    git add pnpm-lock.yaml
    git commit --quiet --amend --no-edit
  fi
}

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
  # The atomic push can land while its response is lost. HEAD is the commit
  # that this attempt pushed to main, so its arrival proves that the tags
  # landed with it. Fail without a retry or replay and send the operator to
  # the failed job of this run; release-recovery.sh on the rerun stays the
  # proof of the landed release.
  if git merge-base --is-ancestor HEAD "$tip"; then
    echo "::error::The push reported a failure, but the version commit and tags are on the remote: HEAD $(git rev-parse HEAD) is on main ($tip). Rerun the failed job of this run; do not start a new deployment."
    exit 1
  fi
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
  # `changeset version` read the Changesets config and prerelease state
  # (`.changeset/pre.json`) of the deployed revision. When `main` changed them,
  # the versions can be wrong for `main` and need a fresh plan.
  # `--no-renames` lists both paths of a rename, so a file renamed away also
  # counts.
  changed_settings="$(git diff --no-renames --name-only "$SHA" "$tip" -- .changeset/config.json .changeset/pre.json)"
  if [[ -n "$changed_settings" ]]; then
    echo "::error::main changed the Changesets settings during the deployment (${changed_settings//$'\n'/, }); start a new deployment. The version commit and tags were not pushed."
    exit 1
  fi
  echo "::warning::main moved during the deployment; replaying the version commit (attempt $attempt of $max_attempts)."
  git reset --quiet --hard "$tip"
  replay_version_commit "$tip"
  expected_tip="$tip"
done
