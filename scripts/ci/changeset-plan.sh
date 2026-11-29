#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Shared validation for deploy scripts. The plan artifact must name the
# expected revision and hold a blob SHA for every pending changeset.
# The consumed map may be empty when only ignored packages are pending.

validate_changeset_plan() {
  local file="${CHANGESET_PLAN_FILE:-}"
  if [[ ! "${SHA:-}" =~ ^[0-9a-f]{40}$ ]]; then
    echo "::error::SHA is not a full commit SHA: ${SHA:-<empty>}."
    return 1
  fi
  if [[ ! -f "$file" || ! -r "$file" ]]; then
    echo "::error::CHANGESET_PLAN_FILE is missing or unreadable: ${file:-<empty>}."
    return 1
  fi
  if ! jq -es --arg sha "$SHA" '
    def blobmap:
      type == "object" and all(to_entries[];
        (.key | test("\\A[A-Za-z0-9][A-Za-z0-9._-]*\\z"))
        and (.value | type == "string" and test("\\A[0-9a-f]{40}\\z")));
    length == 1 and (.[0] | type == "object" and .sha == $sha
      and (.blobs | blobmap and length > 0)
      and (.consumedBlobs | blobmap)
      and (.blobs as $pending | all(.consumedBlobs | to_entries[];
        . as $entry | $pending[$entry.key] == $entry.value)))
  ' > /dev/null 2>&1 < "$file"; then
    echo "::error::Invalid changeset plan at $file. Expected revision $SHA and valid pending and consumed blob maps."
    return 1
  fi
}
