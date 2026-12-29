# Worker procedure

Work only on the assigned issue or [main CI repair](main-ci.md). Keep implementation, validation, PR changes, repairs and final verification on the assigned environment. Only the coordinator can [transfer a stopped assignment](dispatch.md#transfer-a-stopped-assignment). A replacement verifies the supplied checkpoint and resumes the existing claim and branch. Do not dispatch additional issues. Confirm repository identity, platform, tools, repository access and the required checks before claiming work. Report missing access to the coordinator.

[Reassess the assigned model](models.md#reassess-after-discovery) after reading the evidence, before claiming an issue or editing for a main CI repair. Report newly discovered risks and concrete blockers to the coordinator. Keep retry counts separate from the risk assessment.

## Context and output discipline

Keep worker and reviewer context compact to avoid long-context overhead across tool turns.

- Do not read coordinator-only files (`SKILL.md` or `references/dispatch.md`). Read [merge rounds](merge.md) only when entering a PR merge or repair round, not during initial implementation.
- Redirect `pnpm check:changed`, `go test`, `cargo test` and other verbose commands to files under `.t3-tmp/<issue>/` (`> "$log" 2>&1`) and print only the exit status plus a bounded tail or matching failure lines (for example `tail -n 40` or `grep -n -C 2 FAIL`). Do not pipe full logs to stdout with `tee`.
- Bound search output (for example `| head -n 80`) and read only the relevant contract sections and source ranges instead of dumping full multi-file directories or unrelated repository docs.

## Claim a Linear issue

1. Check Linear access through the Linear connector directly. A T3 `link_issue` error concerns the thread link and does not establish whether Linear reads or writes work. Report a failed link separately. On a new assignment, verify the exact `AI` team and `Todo` state IDs. Read the full assigned issue, acceptance criteria, evidence, relevant comments, recent activity, dependencies and linked PRs before claiming. Check for competing work, overlap, unresolved decisions and platform or resource mismatches. If ineligible, leave it untouched and report the reason and condition for reconsideration so the coordinator can refill the slot. Do not browse for a replacement. Preserve the assignee and unrelated fields. If the brief states that the coordinator already claimed the issue because this environment lacks Linear credentials, skip Linear reads and writes, work directly from the supplied issue specification and report completion so the coordinator can update Linear.
2. Use `updateissue` to change only the state to `Taken`. Confirm the write and read back the transition **before implementation**. Link the issue with `link_issue`. If the response is uncertain or ownership changes, check `queryissueactivity` against this attempt. Seeing `Taken` alone cannot identify the claimant. Stop on unresolved races without reverting another writer's change.
3. On a continuation verify the original assignment, worktree, branch, PR revisions and Linear activity. Resume without claiming again. Preserve workflow transitions made by the integration or a human.

## Decide against current main

Fetch the latest default branch. Compare every acceptance criterion with the relevant contracts from the [catalog](../../../../docs/README.md), landed code, tests and native reproduction where required.

- **Already fixed.** Cite the landed revision, relevant code or tests and verification results in an English Linear comment. Confirm the comment, then move to `Done`.
- **Obsolete.** When the requested fix no longer applies, describe the removal or replacement and cite the revision or contract in an English Linear comment. Confirm the comment, then move to `Canceled`. Age, a failed reproduction, missing access or difficult implementation alone do not justify cancellation.
- **Open gap.** Follow [the PR plan and publication steps](#plan-and-publish-prs) for the remaining work. A partial fix or an open PR alone cannot close the issue.
- **Blocked.** Report the missing prerequisite, whether the claim is ours and any outstanding changes or PRs. Never guess an unattended product decision.

For no-code outcomes, reuse matching evidence comments and confirm the final state. After an uncertain write, read back before retrying. Stop if a human changed the issue. Do not publish a PR for a comment-only disposition.

## Start a new implementation

Immediately before the first edit for each independent fix, stack bottom or main CI repair, fetch main on the assigned machine. Repeat this step even if the coordinator or worker fetched main during triage. A delegated worktree can start at the coordinator's commit.

1. Run `git fetch --no-tags origin refs/heads/main:refs/remotes/origin/main` and record the SHA from `git rev-parse --verify 'refs/remotes/origin/main^{commit}'`.
2. Start the implementation in a clean worktree at that SHA. If the assigned checkout starts elsewhere, create a fresh branch at the fetched SHA with `git switch --no-track -c <new-branch> <sha>`. Preserve existing branches and local changes.
3. Verify that `git rev-parse HEAD` equals the recorded SHA. If the fetch or verification fails, report the blocker before editing. If main advanced since triage, confirm the gap still exists at the new revision.

For an upper stack layer, start from its committed parent. For a continuation, PR repair or transfer, resume the verified branch and checkpoint. Never reset existing work to main.

## Plan and publish PRs

Follow the [repository instructions](../../../../AGENTS.md). Before writing, identify the acceptance criteria, invariants, exclusions and likely failure paths. For shared work check cancellation, timeouts and resource release across the whole changed path. For persisted state check partial failure and recovery. Include platform-specific fixtures where relevant. Reproduce the gap and state the planned branches and bases, listing each stack from bottom to top. Proceed within the assignment. In an unattended run, defer changes that need a product or design decision and continue independent work.

- Keep a fix and its tests together. Group changes with one root cause or no useful reviewable intermediate state. Each PR must build, pass its tests and make sense to review and revert as a unit.
- Follow [the starting procedure](#start-a-new-implementation) for each new branch. If the human specified a different PR destination, apply only the assignment's commits to that base and validate the resulting diff there before publication. Keep [main CI repairs](main-ci.md) standalone on main. Use isolated branches and separate worktrees for concurrent work. Preserve unrelated changes.
- Stack a change only when it depends on the preceding layer to build, pass tests or make sense, or when the changes would conflict on the same lines. Separate edits to one file can stay independent. Split large dependent changes into reviewable layers, such as types, implementation and callers. Start each upper branch from the committed tip directly below it.

Track [disposable build outputs](#clean-up-build-outputs). Run focused regression tests, applicable builds and linters and `pnpm check:changed` for each PR, redirecting verbose output to `.t3-tmp/<issue>/` and printing only the exit status and compact failure excerpts. Return failing commands, relevant error lines and check summaries. Commit coherent units and confirm a clean tree. For stacks, check `git merge-base --is-ancestor <parent> <child>`, inspect each diff against its immediate parent and validate the combined result at the top.

1. Confirm authenticated access to the target repository. For stacks, check `gh stack init --help`, `gh stack link --help` and `gh stack view --help`. If the extension is missing, report the affected stack and continue standalone work. Do not install it or collapse the layers. Reuse matching tracking from `gh stack view --json` or run `gh stack init --base <base> <bottom-branch> ... <top-branch>` before publishing.
2. Publish standalone PRs independently and stacks bottom to top. Use the installed `$create-pr` and its `$write-ste` dependency when available. Supply the authorized scope, repository, worktree, branch, immediate base, exact head SHA, issue references and validation results. On machines without those skills, use the host's PR tools (`pull_request_create` in T3). Reuse a matching open PR for the same repository, head branch and base. Reconcile uncertain writes before retrying. Never retarget, close or replace unrelated PRs.
3. In each English PR body, record the tested revision, commands, results and omitted checks. Follow the [issue tracker contract](../../../../docs/repository-issue-tracker-contract.md). Use `Refs <identifier>` for partial work. Use `Closes <identifier>` only when merging that PR completes the issue, including its prerequisites. If independent PRs could land in either order, keep partial references and verify completion after all land.
4. Immediately link every created, adopted or pushed PR in T3. Use `pull_request_read` to verify the repository, URL, base, branch and pushed head for each PR. Repeat before continuing work. On a mismatch, stop writes and merges for that PR and report the discrepancy to the coordinator.
5. Recheck live stack membership and revisions after publication. If the layers still need linking, run `gh stack link --base <base> --remote <head-remote> <bottom-pr-url> ... <top-pr-url>` with verified URLs in order. Confirm with `gh stack view --json` and reverify each changed PR. Report the URLs, branches, bases, heads, stack order, link status, validation and any blocked or skipped work to the coordinator.

## Deliver and follow up

Follow [merge rounds](merge.md) for every assigned PR. Classify risk on every head and follow [independent review](#independent-review) before merging or enabling auto-merge. Bot-authored PRs require no separate human review.

Keep handoffs compact. Return the assignment, exact revisions, changed behavior, checks and omissions, actionable findings grouped by cause, retries and next prerequisite. Keep full logs in the private run directory. On recheck provide the previous reviewed revision and changed paths with the full diff available. Revisit the whole affected path for contract, base or design changes. When only external checks or review remain, return the PR URLs, heads and pending conditions to the coordinator. On wake re-read the PRs before acting. Confirm the merged revisions and full resolution on the default branch before verifying Linear reached `Done` or completing that transition if still ours. A queued, partially merged or closed-unmerged PR does not establish completion.

Send one concise final report with the launch version, assignment key, issue or run URL, verified state, evidence, head and merge revisions, checks performed or omitted, resource bottlenecks, [additional retries since the last report](dispatch.md#run-statistics) and any remaining action. For verified merges include each PR URL and its actual opening and merge times when available. The coordinator records the result from the completion notification. Avoid sending the same report separately.

## Independent review

Treat a PR as high risk when a defect could expose data or credentials, cross an authorization boundary, change billing, lose persisted data, break compatibility, disrupt shared concurrency or weaken CI or release protections. Apply this to main CI repairs too. Report the risk and reason to the coordinator with the PR URL and head. The coordinator independently checks the classification and selects the [reviewer profile](models.md#balance-throughput-and-protect-high-risk-work).

1. For high risk, the worker returns to `waiting` even if checks pass. The coordinator starts a fresh agent uninvolved in implementation with `delegate_task`, `role: "review"` and isolated worktree. Start during pending CI when possible. If a confirmed blocker already requires another push, repair it first to avoid reviewing a superseded head. Record the review task ID, PR, base and head in the private run directory before yielding. Reconcile unfinished reviews before launching another.
2. Give the reviewer the original brief, contracts, diff range, checks, prior findings and objections. Verify the reviewer can read the exact commits. Request a read-only assessment of correctness, regressions, failure paths and test gaps, with severity (`P0`, `P1`, `P2`, `P3`), file, line and evidence. On initial review, audit all related boundary conditions in the changed code path in one pass to avoid piecemeal rounds. On a recheck after a targeted fix or mechanical base-merge/docs conflict resolution, scope inspection to the incremental diff from the previously reviewed head, the prior findings and directly affected call paths and tests; do not dump unrelated contracts or repository scripts. Use recorded validation to choose targeted reproductions for uncovered risks, following the [output discipline](#context-and-output-discipline). Repeat broader checks whenever required by repository instructions or needed to establish correctness. Reviewers return findings to the coordinator without editing, posting, merging or watching.
3. Route confirmed blocking defects (`P0`, `P1`, `P2`) to the worker. Fix confirmed defects, explain rejected findings with evidence, revalidate and push. Treat low-severity `P3` suggestions as non-blocking: do not start another repair-and-recheck cycle solely for a `P3`, though a worker already pushing a blocking fix may fold it in. Request a fresh independent recheck of the revised head and any disputed findings. Track each blocking finding through resolution.
4. Require a completed independent review for the current head with no unresolved blocking defects (`P0`, `P1`, `P2`) before merging. Discard stale approvals on a push. If a reviewer or the reviewed revision is unavailable, report the blocker and continue other work. Recheck repository merge conditions separately.

## Clean up build outputs

During validation, keep a private list of the exact build and test output paths created by this assignment in its worktree. Use a dedicated directory under the worktree's `.t3-tmp/` for temporary outputs. Preserve the list across PR waits.

After every PR for the assignment has merged and final verification has succeeded, save the evidence and confirm builds and tests have stopped. For main CI repairs, wait for the affected main job to pass. The owning worker removes only reproducible outputs it created and no longer needs.

- Verify each path belongs exclusively to this assignment, stays within this worktree and contains no tracked files or user changes. Skip symlinks, linked ancestors and uncertain paths.
- Preserve the checkout, local changes, evidence, recovery files, shared caches and dependency stores. Never sweep the worktree or the entire temporary directory.
- Report what was removed, what was retained and why, and free disk space after cleanup. If cleanup fails, retain uncertain files and report the failure separately from the verified merge.
