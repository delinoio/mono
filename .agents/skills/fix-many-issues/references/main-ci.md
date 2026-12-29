# Repair main CI

Inspect [CI](../../../../.github/workflows/CI.yml) on `main` at startup, after merges, before finishing and when an issue PR may have inherited a failure. Compare push and scheduled runs separately. A successful push can omit the native platform jobs run on a schedule.

1. Find the failing job or matrix entry behind the aggregate result. Record the run URL, event, revision, platform, first actionable error and failing command. Check later attempts and newer runs covering that job. Confirm the failure still applies to fresh `origin/main` through reproduction or source evidence.
2. Keep failures introduced by an issue PR on that PR. Report transient infrastructure failures, superseded runs and uncertain results without speculative changes. If the cause is shared, group affected jobs and PRs by root cause. Use a stable cause key across retries. Check open PRs and the run ledger before dispatch. Avoid taking over unrelated work.
3. Assign one compatible worker per uncovered cause, including when no Linear issue exists. Send the evidence and affected PRs. Do not also dispatch a Linear issue for the same repair. Keep independent work moving.
4. The worker uses a clean worktree and branch from fresh `origin/main`. Follow [publication](worker.md#plan-and-publish-prs) and [delivery and follow-up](worker.md#deliver-and-follow-up) in a **standalone PR targeting main**. Exclude unrelated issue commits. Run the failing check directly as well as `pnpm check:changed`. Preserve check coverage. Skip Linear steps unless the repair itself addresses a claimed issue.
5. After merge, verify the affected job on a main revision containing the repair. Report the PR, failed run and recovery evidence separately. Mark missing or unfinished checks pending, including scheduled jobs. Have affected workers update their branches and revalidate against the fix.

If a completed cause fails again, verify a distinct later failing run on a revision containing the previous repair. Rule out stale attempts and reproduce on current main. Record the [recurrence](dispatch.md#record-outcomes) under the same cause with the canonical run URL. Keep completed issues closed.
