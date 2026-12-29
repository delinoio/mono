# Worker procedure

Work only on the assigned issue or [main CI repair](main-ci.md). Keep implementation, validation, PR changes, repairs and final verification on the assigned environment. Only the coordinator can [transfer a stopped assignment](dispatch.md#transfer-a-stopped-assignment). A replacement verifies the supplied checkpoint and resumes the existing claim and branch. Do not dispatch additional issues. Confirm repository identity, platform, tools, authorized bot access and the required checks before claiming work. Report missing access without switching accounts.

[Reassess the assigned model](models.md#reassess-after-discovery) after reading the evidence, before claiming an issue or editing for a main CI repair. Report newly discovered risks and concrete blockers to the coordinator. Keep retry counts separate from the risk assessment.

## Verify the publishing account

When the human has authorized bot mode, apply these checks in each worker thread, including retries, transfers and continuations. Use the coordinator's expected bot login and repository. Never derive the expected identity from a PR.

1. First run `gh-bot-auth activate --repo OWNER/REPO` in the worker. Require `active: true`. Run `node .agents/skills/fix-many-issues/scripts/verify-bot.mjs OWNER/REPO BOT_LOGIN` before claiming work and again immediately before each publication. Quote the full login including `[bot]`. The helper checks thread activation, both shims, installation and effective identity. If unavailable on an older checkout, perform the equivalent checks with `gh-bot-auth status --json` and `gh-bot-auth whoami`.
2. Use the authorized bot's `git` and `gh` shims from PATH for writes, including through publication helpers. Verify bot commit authors and committers before pushing. Do not use tools that write as the human or override credentials. A read-only reviewer never publishes.
3. Immediately link each created or adopted PR in T3. Read its live metadata with `pull_request_read`. Run the same verifier with two additional arguments `PR_URL HEAD_SHA` using the intended URL and pushed commit. Supply the read result's JSON fields `repository`, `url`, `headSha` and `author` on stdin. If the helper is unavailable, check those fields directly. Report the verified login, URL and head. Repeat for each stack layer and before continuing work on an existing PR.
4. On failure or uncertain identity, stop writes and merge actions for the affected work and report the exact failed check and PR to the coordinator. Preserve the PR and evidence. Never silently switch accounts, close a PR or create a replacement. Resume only after authorized reconciliation.

## Claim a Linear issue

1. On a new assignment, verify the exact `AI` team and `Todo` state IDs. Read the full assigned issue, acceptance criteria, evidence, relevant comments, recent activity, dependencies and linked PRs before claiming. Check for competing work, overlap, unresolved decisions and platform or resource mismatches. If ineligible, leave it untouched and report the reason and condition for reconsideration so the coordinator can refill the slot. Do not browse for a replacement. Preserve the assignee and unrelated fields.
2. Use `updateissue` to change only the state to `Taken`. Confirm the write and read back the transition **before implementation**. Link the issue with `link_issue`. If the response is uncertain or ownership changes, check `queryissueactivity` against this attempt. Seeing `Taken` alone cannot identify the claimant. Stop on unresolved races without reverting another writer's change.
3. On a continuation verify the original assignment, worktree, branch, PR revisions and Linear activity. Resume without claiming again. Preserve workflow transitions made by the integration or a human.

## Decide against current main

Fetch the latest default branch. Compare every acceptance criterion with the relevant contracts from the [catalog](../../../../docs/README.md), landed code, tests and native reproduction where required.

- **Already fixed.** Cite the landed revision, relevant code or tests and verification results in an English Linear comment. Confirm the comment, then move to `Done`.
- **Obsolete.** When the requested fix no longer applies, describe the removal or replacement and cite the revision or contract in an English Linear comment. Confirm the comment, then move to `Canceled`. Age, a failed reproduction, missing access or difficult implementation alone do not justify cancellation.
- **Open gap.** Implement the remaining work. A partial fix or an open PR alone cannot close the issue.
- **Blocked.** Report the missing prerequisite, whether the claim is ours and any outstanding changes or PRs. Never guess an unattended product decision.

For no-code outcomes, reuse matching evidence comments and confirm the final state. After an uncertain write, read back before retrying. Stop if a human changed the issue. Do not publish a PR for a comment-only disposition.

## Deliver and follow up

Follow the [repository instructions](../../../../AGENTS.md). Track [disposable build outputs](#clean-up-build-outputs) as you create them. Reproduce the gap, implement a focused fix, run targeted regression checks and `pnpm check:changed`, and commit coherent units. Include validation evidence and the appropriate `Closes <identifier>` or `Refs <identifier>` lines under the [issue tracker contract](../../../../docs/repository-issue-tracker-contract.md). Immediately link every PR in T3.

Investigate failures, feedback and conflicts on the current head. Report suspected inherited failures to the coordinator with reproduction evidence. Keep unrelated main repairs out of the issue PR. Revalidate after changes, push and resolve addressed threads. Classify risk on every head and follow [independent review](#independent-review) before merging or enabling auto-merge. The configured bot needs no separate human approval. Respect all required checks and merge conditions on the exact head.

When external checks or review are pending, return the PR URLs, heads and pending conditions to the coordinator. On wake re-read the PRs before acting. Confirm the merged revisions and full resolution on the default branch before verifying Linear reached `Done` or completing that transition if still ours. A queued, partially merged or closed-unmerged PR does not establish completion.

Send one concise final report with the launch version, assignment key, issue or run URL, verified state, evidence, head and merge revisions, checks performed or omitted, resource bottlenecks, [additional retries since the last report](dispatch.md#run-statistics) and any remaining action. For verified merges include each PR URL and its actual opening and merge times when available. The coordinator records the result from the completion notification. Avoid sending the same report separately.

## Independent review

Treat a PR as high risk when a defect could expose data or credentials, cross an authorization boundary, change billing, lose persisted data, break compatibility, disrupt shared concurrency or weaken CI or release protections. Apply this to main CI repairs too. Report the risk and reason to the coordinator with the PR URL and head. The coordinator independently checks the classification and selects the [reviewer profile](models.md#balance-throughput-and-protect-high-risk-work).

1. For high risk, the worker returns to `waiting` even if checks pass. The coordinator starts a fresh agent uninvolved in implementation with `delegate_task`, `role: "review"` and isolated worktree. Start during CI when possible. Record the review task ID, PR, base and head in the private run directory before yielding. Reconcile unfinished reviews before launching another.
2. Give the reviewer the original brief, contracts, diff range, checks, prior findings and objections. Verify the reviewer can read the exact commits. Request a read-only assessment of correctness, regressions, failure paths and test gaps, with severity, file, line and evidence. Reviewers return findings to the coordinator without editing, posting, merging or watching.
3. Route findings to the worker. Fix confirmed defects, explain rejected findings with evidence, revalidate and push. Request a fresh independent check of the revised head and any disputed findings. Track each finding through resolution.
4. Require a completed independent review for the current head with no unresolved defects before merging. Discard stale approvals on a push. If a reviewer or the reviewed revision is unavailable, report the blocker and continue other work. Recheck repository merge conditions separately.

## Clean up build outputs

During validation, keep a private list of the exact build and test output paths created by this assignment in its worktree. Use a dedicated directory under the worktree's `.t3-tmp/` for temporary outputs. Preserve the list across PR waits.

After every PR for the assignment has merged and final verification has succeeded, save the evidence and confirm builds and tests have stopped. For main CI repairs, wait for the affected main job to pass. The owning worker removes only reproducible outputs it created and no longer needs.

- Verify each path belongs exclusively to this assignment, stays within this worktree and contains no tracked files or user changes. Skip symlinks, linked ancestors and uncertain paths.
- Preserve the checkout, local changes, evidence, recovery files, shared caches and dependency stores. Never sweep the worktree or the entire temporary directory.
- Report what was removed, what was retained and why, and free disk space after cleanup. If cleanup fails, retain uncertain files and report the failure separately from the verified merge.
