#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Validates the pending changesets and the deployable manifests in the CI
# `changesets` job, so that a change that would stop every deployment fails in
# its own pull request:
# - `deploy-plan.mjs --check` applies the deploy planner's rules that need no
#   release: changeset file names and the `deploy` manifest fields.
# - `changeset status` reads and validates `.changeset/config.json`, with or
#   without pending changesets, as the release workflow does. An invalid
#   configuration then fails here and not in the deployment.
# - `commit` in `.changeset/config.json` must be false (or unset): the release
#   workflow creates the version commit itself.
# - With pending changesets, the deploy planner checks the proposed releases
#   before `changeset version` exercises versioning. Versioning rewrites files,
#   so run this only in a throwaway checkout.
set -euo pipefail

here="$(CDPATH= cd -- "$(dirname "$0")" && pwd)"
root="$(git rev-parse --show-toplevel)"
cd "$root"

node "$here/deploy-plan.mjs" --check "$root"

# The same files that @changesets/read treats as changesets: Markdown files
# that are not hidden, not README.md (any case) and not an agent guidance
# file (AGENTS.md, CLAUDE.md, GEMINI.md).
# (The glob skips hidden files.)
shopt -s nullglob
pending=()
for file in .changeset/*.md .changeset/pre/*.md; do
  name="$(basename "$file")"
  if [[ "$(tr '[:upper:]' '[:lower:]' <<< "$name")" == readme.md || "$name" == AGENTS.md || "$name" == CLAUDE.md || "$name" == GEMINI.md ]]; then
    continue
  fi
  pending+=("$file")
done

# Changesets CLI 3.0.3 resolves its configured base branch even when reading
# all pending changesets, and also when none is pending. A detached CI
# checkout may have only origin/main. Create the missing local branch at HEAD. Passing --since would limit the
# plan to changed files and miss changesets already committed on the base.
base_branch="$(node --print 'require("./.changeset/config.json").baseBranch ?? "main"')"
if ! git show-ref --verify --quiet "refs/heads/$base_branch"; then
  git branch -- "$base_branch" HEAD
fi

status_file="$(mktemp -t changeset-status.XXXXXXXX)"
trap 'rm -f -- "$status_file"' EXIT
pnpm exec changeset status --output "$status_file"

# The release workflow creates the version commit itself and tags it, and its
# parent must be the deployed revision. Changesets' own `commit` setting would
# make `changeset version` commit first, which leaves nothing to commit and
# tag. Reject any value except `false` (the default when unset), including the
# array form that names a commit module.
commit_setting="$(node --print 'JSON.stringify(require("./.changeset/config.json").commit ?? false)')"
if [[ "$commit_setting" != "false" ]]; then
  echo "::error::.changeset/config.json sets \"commit\" to $commit_setting; the release workflow creates the version commit itself, so the Changesets \`commit\` setting must be false."
  exit 1
fi

# With no pending changesets, the status call above has validated the
# configuration. There is no release to plan or to version.
if (( ${#pending[@]} == 0 )); then
  echo "No pending changesets to validate."
  exit 0
fi

echo "Validating ${#pending[@]} pending changeset(s): ${pending[*]}"
env -u GITHUB_OUTPUT -u GITHUB_STEP_SUMMARY node "$here/deploy-plan.mjs" "$status_file"
pnpm exec changeset version
# The release workflow copies the version of a native app to its Cargo and Tauri
# files after this step.
node "$here/native-version.mjs" sync
