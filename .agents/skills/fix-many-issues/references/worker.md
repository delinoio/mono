# Worker procedure

Work only on the assigned issue or [main CI repair](main-ci.md). Keep implementation, validation, PR changes, repairs and final verification on the assigned environment. Only the coordinator can [transfer a stopped assignment](dispatch.md#transfer-a-stopped-assignment). A replacement verifies the supplied checkpoint and resumes the existing claim and branch. Do not dispatch additional issues. Confirm repository identity, platform, tools, authorized bot access and the required checks before claiming work. Report missing access without switching accounts.

## Claim a Linear issue

1. On a new assignment, read the issue, recent activity, dependencies and linked PRs immediately before starting. Verify the exact team `AI` and `Todo` state IDs. Skip competing work. Preserve the assignee and unrelated fields.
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

Follow the [repository instructions](../../../../AGENTS.md). Reproduce the gap, implement a focused fix, run targeted regression checks and `pnpm check:changed`, and commit coherent units. Include validation evidence and the appropriate `Closes <identifier>` or `Refs <identifier>` lines under the [issue tracker contract](../../../../docs/repository-issue-tracker-contract.md). Immediately link every PR in T3.

Investigate failures, feedback and conflicts on the current head. Report suspected inherited failures to the coordinator with reproduction evidence. Keep unrelated main repairs out of the issue PR. Revalidate after changes, push and resolve addressed threads. The configured bot needs no separate human approval. Respect all required checks and merge conditions on the exact head.

When external checks or review are pending, return the PR URLs, heads and pending conditions to the coordinator. On wake re-read the PRs before acting. Confirm the merged revisions and full resolution on the default branch before verifying Linear reached `Done` or completing that transition if still ours. A queued, partially merged or closed-unmerged PR does not establish completion.

Return the assignment key, issue or run URL, verified state, evidence, head and merge revisions, checks performed or omitted, resource bottlenecks and any remaining action. The coordinator records the result.
