---
name: fix-many-issues
description: Work through Linear AI Todo issues by priority across T3 Code environments and repair main CI in separate PRs. Only a human or a T3 Code automation configured by a human may explicitly start this workflow.
disable-model-invocation: true
---

# Fix Many Issues

Start only when a human explicitly requests Fix Many Issues, including `$fix-many-issues` or `/fix-many-issues` in a T3 Code automation they configured. Editing, testing or discussing the skill does not launch it. A delegated assignment never starts a new queue.

Maximize verified fixes merged into main. Use every capable machine, including the coordinator's, while keeping CI and review queues moving. One coordinator selects work. Each worker owns one issue or one main CI repair on its assigned machine through verification, publication, repairs and merge.

Configure new coordinators with GPT-6.2 Sol High or Claude Sonnet 5.6 High. Follow [model selection](references/models.md) for each issue, main CI repair and review. Balance ordinary work across Luna, Haiku and Helium. Prioritize quality and independent review for high-risk work. Never upgrade a model based on retry counts.

## Start or resume

1. Follow [dispatch and recovery](references/dispatch.md) to start a private run or reopen the same run after interruption. Keep the run path in this thread. Only the coordinator writes the local ledger. Reconcile unfinished launches before allocating more work.
2. Call `orchestrator_capabilities` before delegating. Include the current environment and use `t3_environment_links` to discover reachable writable environments. Respect the requested pool. Otherwise use all linked environments with this repository. Match repository identity through `t3_project_list` on each remote and use that environment's project ID. Skip ambiguous targets.
3. Probe the environments in parallel and resolve their available model profiles. Check platform, architecture, native tools, access and available resources on each machine. Size the first dispatch from observed capacity, including the coordinator's machine. Recheck on changes in availability. Outside T3 use local isolated workers where available.

## Keep the queue moving

Run these steps on startup, worker results and PR notifications. Do all immediately available work before yielding.

1. **Reconcile.** Use [compact events](references/dispatch.md#compact-events) to process each completion once with `complete` and each actionable wake with `wake`. Link every claimed issue and published PR in T3. A worker waiting on CI or review releases its execution capacity immediately. Route a wake back to its original environment and thread through the planner. [Diagnose stalls](references/dispatch.md#diagnose-stalled-work) before reassigning work. Only transfer a verified checkpoint after confirming the original worker stopped. After merge and final verification, confirm [worker cleanup](references/worker.md#clean-up-build-outputs) and refresh the machine's disk budget before reusing space. Never poll running children.
2. **Finish open PRs first.** Apply [individual PR holds and resumes](references/dispatch.md#hold-or-resume-a-pr) before routing notifications. Exclude held PRs from all work and watches. Group watch events by PR. [Refresh affected PRs](references/dispatch.md#prioritize-open-prs) with `pr` and `observe`. Reconcile all open PRs on recovery. Arrange [independent review](references/worker.md#independent-review) for high-risk changes. Dispatch actionable continuations through the planner with an empty candidate list before scanning Linear. Limit new issues while CI or review is congested.
3. **Check main.** Use [main CI triage](references/main-ci.md) at startup, after merges, when a PR may have inherited a failure and before finishing. Do this even with no Linear work. Include confirmed repairs as separate assignments.
4. **Check capacity.** Use `dashboard` for reservations and bottlenecks. Plan confirmed main repairs first. Skip Linear discovery when no compatible slots remain or new issues are paused. Count only slots available under the machine budgets, provider limits, `maxStarts` and `maxNewIssues`.
5. **Shortlist from summaries.** Follow [bounded discovery](references/dispatch.md#bounded-discovery). Fetch only enough lightweight rows to fill those slots. Dispatch promising matches immediately. Only the assigned worker reads the full issue and supporting evidence before claiming it.
6. **Plan and launch.** Run [dispatch.mjs next](references/dispatch.md#plan) for available slots. It ranks the current shortlist by priority and age. Reduce `maxStarts` by launches and `maxNewIssues` by new issue launches in this round before replanning. Use the planned `profile` to set the provider, model and effort. Send each new assignment asynchronously with `delegate_task`, `isolation: "worktree"` and the resolved remote `target.environmentId` and `target.projectId` where applicable. Use a separate task and worktree per issue even on the same machine. Resume existing assignments with `t3_thread_send`. Do not wait for a whole batch to finish.
7. **Hand off.** Children receive only their brief. Include the repository, authorized scope, assignment key and version, tier, profile, reason for classification, issue ID and URL or CI evidence, platform and validation requirements, and [worker procedure](references/worker.md). Pass the applicable steps inline if missing or outdated on that checkout. Never send credentials. Pass each launch response to `ack` immediately.
8. **Yield.** Follow T3's `next` instruction. The coordinator owns PR watches. After refilling capacity call `watch_pull_request` with `until: "merged"` for each newly waiting PR. Revalidate all merge conditions on the live head before merge or auto-merge. Keep existing watches across wakes and remove them at completion or handoff.

Finish when no active work can progress and the bounded search and main CI check found no runnable work, or at the human's stopping condition. Exclude held PRs from the completion condition and list them separately with reasons and resume conditions from `dashboard`. Report a search cutoff as partial with a resume point. Never scan the backlog just to certify completion. Report totals and linked outcomes for merged fixes, already fixed issues, cancellations, main CI repairs, pending verification and blockers. Include [run statistics](references/dispatch.md#run-statistics) and identify missing platforms, partial scans and uncertain writes. Preserve outstanding work for recovery.
