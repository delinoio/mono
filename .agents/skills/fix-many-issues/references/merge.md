# Merge rounds

Use this procedure after publication and on [PR notifications or recovery](dispatch.md#prioritize-open-prs). The coordinator routes work and owns watches. The assigned worker makes changes and verifies each result. Neither expands the assignment to every PR linked to the thread, repository or author.

## Check the current head

Start with the assignment's verified URLs. In T3 reconcile them with `list_thread_pull_requests`. Apply [human holds](dispatch.md#hold-or-resume-a-pr) before any action. Exclude held PRs and dependent layers. Never merge or restack through an excluded or unassigned layer.

Read live PRs with `pull_request_read` including checks, comments and threads. Follow pagination, include required checks that have not reported and use authenticated GitHub reads for missing details such as reactions, branch rules and stack membership. Reject incomplete or inconsistent reads. Verify the repository, URL, base chain and full head SHA against the assignment. Refresh all affected layers after a push, rebase, base change or partial merge. Discard decisions for superseded heads.

Run [merge-plan.mjs](../scripts/merge-plan.mjs) once per standalone PR or stack. It reads JSON from stdin, makes no network requests and returns a verdict and reasons per URL. Supply fresh observations, never a cached dashboard. For example, save the input in the assignment's private directory and run this from the repository root.

```sh
node .agents/skills/fix-many-issues/scripts/merge-plan.mjs < "$input"
```

Supply `{stack, layers, authorizedBase}`. Use the destination branch from the assignment for `authorizedBase`. It defaults to `main`. Never infer it from the live PR. The standalone PR or lowest open layer must target that branch. Each upper layer must target the head branch of the layer directly below it.

Set `stack` to true for a verified GitHub stack, even with one remaining layer. List the active layers bottom to top. For a standalone PR use false and one layer. Include each PR's canonical `url`, `head` (full `headSha`), `headBranch`, `baseBranch`, `state` (open, merged or closed), `isDraft`, `autoMergeEnabled` and the repository's `autoMergeAllowed`. Set `mergePending` to true for a queued, asynchronous or unconfirmed merge request until reconciled, and false otherwise. An enabled auto-merge alone does not set this flag. Use these fields for each open PR.

| Field | Evidence on this head |
| --- | --- |
| `ci` | Check the latest attempts required by branch protection and rulesets on the merge destination. Success, neutral and skipped pass. Missing or running required checks are pending. Any completed required failure fails. Ignore optional checks for this decision. |
| `mergeability` | Use `clean` for mergeable, `conflict` for a conflict and `pending` while GitHub computes it. |
| `codex` | Require the Codex +1 reaction and a completed Codex review state for this exact SHA with no unresolved findings unless the connector reports exhausted review allowance (`quota`). Verify the source of both. An older review, unfinished review or missing reaction is pending. Current findings fail. `quota` is non-blocking and proceeds without waiting. |
| `highRisk`, `independent` | Supply the boolean [risk classification](worker.md#independent-review) and the coordinator's review result for this SHA. Only ordinary work may use `not-required`. |
| `unresolved` | List unresolved review thread IDs. Use `[]` only after confirming none remain. |
| `codspeed` | Read the current analysis or matching report. Pass if absent from the repository, confirmed skipped, free of regressions or [accepted](#assess-regressions). Running analysis is pending. Use `review` for a complete list of regressions awaiting assessment. Fail rejected or incomplete regression reports and missing results after benchmark jobs ran. |
| `trailers` | Optional (`passed` or `failed`; defaults to `passed` when omitted). Check that every non-merge commit on an AI-authored PR carries the required `Co-Authored-By:` AI model trailer before merging or enabling auto-merge. Use `failed` when any commit omits it so the planner routes a repair and disables unsafe auto-merge. |

Use `passed`, `pending` or `failed` for checks and reviews unless specified otherwise. When the connector explicitly reports exhausted review allowance for the current head, use `codex: "quota"`. Do not wait for connector quota recovery, do not disable auto-merge solely for quota and do not defer pushes, repairs or merges; the planner evaluates all remaining required checks normally. Mark unavailable evidence `unknown`. Record the time, inputs, verdicts and reasons for recovery. In a dry run report the verdicts now and stop. Otherwise the coordinator updates [observations](dispatch.md#prioritize-open-prs) from these reads.

## Act on the verdicts

1. For every `disableAutoMerge: true`, disable auto-merge with `gh pr merge <url> --disable-auto` and confirm the change. Do this before any repair push. If uncertain, stop writes for that PR and report the risk immediately.
2. [Assess regressions](#assess-regressions) for `review_codspeed` and refresh the plan.
3. Execute [immediate merges](#merge-and-verify) for `merge`, followed by `auto_merge`. Recheck every affected head and condition immediately before each request. Execute requests one at a time. Never bypass branch rules, submit approvals or use `--admin`.
4. [Repair](#repair-and-recheck) each `repair`. Defer `repair_deferred` layers until the lower repair finishes. Recheck changed PRs in a new round.
5. For `wait` return pending conditions to the coordinator. For `stack_wait` leave ready layers untouched while another layer can progress. For `skip` verify the actual merged or closed state. Apply [stop rules](#stop-and-report) to `hold` and `error`. A planner hold never changes a human hold.

## Assess regressions

Compare the overall result, individual benchmarks, base and head values, percentage changes, counts and warnings. Open the report if improvements are truncated. Accept only when the overall result improves and gains clearly outweigh losses in both count and magnitude. Every regression must be small, typically a few percent. Reject large individual losses and uncertain tradeoffs. Hardware warnings alone never justify acceptance.

Record the decision, reason and report with the URL, full head and exact regressed benchmarks and values. Re-read the report. Use `passed` for an accepted match or `failed` for a rejected match and rerun the planner. A changed head or regression set needs a new assessment.

## Merge and verify

Use the checked head as a precondition for every squash merge. Bot-authored PRs (such as `kdy1-bot[bot]` under `$use-bot-account`) require no separate human review; do not stall on a GitHub `REVIEW_REQUIRED` indicator without checking whether the active bot account can merge once required CI, applicable reviews and mergeability pass. With `$merge-pr` available, pass the authorized URL, `--match-head-commit <head>` and `--no-auto` for immediate merges. Otherwise use the host's guarded merge operation, such as `pull_request_merge` with `expectedHeadSha` and `method: "squash"` in T3. Leave the default commit subject.

- **Stacks.** Merge all contiguous `merge` layers in one request targeting the highest ready layer. Verify every unmerged layer below it is included with the checked head. Pass one `--lower-layer <url>@<head>` per lower layer in order, or verify the same membership and SHAs immediately before using `stack: true`. If a layer changed, recheck the stack. For nonlinear history or a required rebase, repair from the lowest unmerged layer through the stack. Only after a confirmed stacked merge failure for another reason may the worker retry the freshly verified bottom layer alone.
- **Standalone PRs.** After a failed immediate merge, reconcile the cause. Repair new conflicts. For a tool failure retry through another guarded method only after verifying that no request is pending and the exact head remains ready.
- **Auto-merge.** Only a standalone PR targeting main with all reviews and performance checks passed and only CI or mergeability pending can receive `auto_merge`. Omit `--no-auto` or set `auto: true`. Confirm the request or completed merge. Recheck enabled auto-merge on every change because GitHub may keep it enabled across pushes.

While a request is pending, pause merges and repairs across its stack. If a required condition stops passing, cancel the pending request within scope or immediately report the blocker. Read back each layer's state and merge commit. Continue remaining layers after refreshing their bases, reviews and checks. For a merged standalone issue PR with `Closes <identifier>` and no reported heavy retained build outputs, the coordinator may confirm that the GitHub integration moved Linear to its merge status and complete the assignment directly; otherwise follow [final verification](worker.md#deliver-and-follow-up) before closing the assignment.

## Repair and recheck

Before a repair, group findings by root cause. Verify triggers against the base, acceptance criteria and changed contracts. Fix regressions and missing requirements together across affected paths. When a PR has both review findings or CI failures and a conflict or stale base against its target branch, combine the base update or conflict resolution with the code repair in the same wake so the PR does not require a separate rebase wake and extra independent recheck. Document rejected claims with evidence. Separate unrelated pre-existing improvements from the repair. Never dismiss a real blocker to save budget or resolve an outstanding thread without addressing it.

After two repair rounds on a URL, pause before each further repair. Record the remaining blocker, why previous attempts missed it, the smallest testable fix and remaining budget. Proceed only with a concrete new approach that fits the assignment and budget. Otherwise park with evidence and a resumption condition. Count from the original URL across pushes. The ten-attempt stop still applies.

When a `deepseek` worker enters a second consecutive non-conflict defect repair round on the same URL (driven by Codex `P0`/`P1`/`P2` findings or independent review blocking findings, excluding mechanical base-merge or conflict-only rounds), follow [model escalation](models.md#reassess-after-discovery) and hand off via `transfer` to a fresh `sonnet` or `astra` worker instead of sending another defect repair to `deepseek`.

Run independent repairs concurrently through the existing [dispatcher](dispatch.md#plan). Resume each owning worker in its assigned worktree, except on an escalated transfer where the replacement starts in a fresh worktree at the verified pushed checkpoint. Never start competing workers for a stack. Repair only the lowest failing layer of each stack this round. Preserve ready lower layers and unrelated changes.

Use `$repair-pr` where available. Check the current diff and resolve conflicts against the immediate base, assess feedback with evidence, diagnose failing CI and investigate performance regressions. Follow the human's merge or rebase instructions. Report inherited failures to the coordinator with reproduction evidence for [main CI triage](main-ci.md). Keep unrelated fixes out of the PR. Preserve test and benchmark coverage.

Commit each verified fix, align dependent layers, revalidate and push only owned branches. Verify remote revisions and bases, update validation evidence and resolve addressed threads after the push. Record before and after SHAs, findings, commits, validation, thread outcomes and remaining problems. Never merge in the round of a repair.

## Stop and report

Continue until each target lands, closes or cannot progress. The coordinator records counters per URL across wakes and transfers. A new head resets the wait clock. Only the coordinator watches waiting PRs in T3, once with `until: "merged"`. Release worker capacity and continue unrelated work. Do not poll, schedule another run or assume a reaction or edited comment will wake a watch. Refresh on the next applicable event and during recovery. Outside T3 use the host's notification mechanism.

Stop a target for these reasons and retain its evidence and resumption condition.

- A draft, no local checkout for repair, or a confirmed permanent merge blocker such as missing permission.
- Two consecutive read errors, or two consecutive base holds without an active lower PR that could change the base.
- A repair left the head unchanged and the next check reports the same repair reasons, or another repair is needed after ten attempts on this PR.
- A fresh check still reports `wait` at least 60 minutes after the first `wait` on that head. Do not time out `stack_wait`. Replan the remaining eligible prefix when a blocker stops.

Remove watches for stopped or finished targets and at handoff. Preserve claims and [park stopped work](dispatch.md#record-outcomes) when no sibling can progress. Report round counts, linked titles, heads, repair counts and outcomes, accepted regressions and reasons. Include merge method, grouped layers and merge SHAs, distinguish closed-unmerged PRs and give the last verdict, merge errors, auto-merge state and blockers for stopped work.
