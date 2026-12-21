#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Run each round even after a failure so the logs show whether it recurs.
set -euo pipefail

if (( $# == 0 )); then
  echo 'usage: repeat-tests.sh command [args...]' >&2
  exit 2
fi

rounds=10
first=1
last=$rounds
case "${NIGHTLY_BATCH-all}" in
  all) ;;
  first) last=$((rounds / 2)) ;;
  second) first=$((rounds / 2 + 1)) ;;
  *) echo 'Expected NIGHTLY_BATCH to be all, first or second' >&2; exit 2 ;;
esac

failed=0
printf "### \`%s\`\n\n" "$*" >> "$GITHUB_STEP_SUMMARY"
printf "Revision \`%s\`\n\n| Round | Exit status |\n| --- | --- |\n" "$GITHUB_SHA" >> "$GITHUB_STEP_SUMMARY"
for ((round = first; round <= last; round++)); do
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
echo "$failed of $((last - first + 1)) rounds failed"
exit "$((failed > 0))"
