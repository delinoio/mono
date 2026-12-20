#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Run each round even after a failure so the logs show whether it recurs.
set -euo pipefail

if (( $# == 0 )); then
  echo 'usage: repeat-tests.sh command [args...]' >&2
  exit 2
fi

rounds=10
failed=0
printf "### \`%s\`\n\n" "$*" >> "$GITHUB_STEP_SUMMARY"
printf "Revision \`%s\`\n\n| Round | Exit status |\n| --- | --- |\n" "$GITHUB_SHA" >> "$GITHUB_STEP_SUMMARY"
for ((round = 1; round <= rounds; round++)); do
  echo "::group::Round $round of $rounds at $GITHUB_SHA"
  status=0
  "$@" || status=$?
  echo "::endgroup::"
  printf '| %d | %d |\n' "$round" "$status" >> "$GITHUB_STEP_SUMMARY"
  if (( status != 0 )); then
    echo "::error::Round $round of $rounds failed with exit status $status"
    failed=$((failed + 1))
  fi
done
echo "$failed of $rounds rounds failed"
exit "$((failed > 0))"
