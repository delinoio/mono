# Dispatch and recovery

Use [dispatch.mjs](../scripts/dispatch.mjs) from the repository root. It reads local measurements and JSON files. It never contacts Linear, T3 or GitHub. The coordinator performs those operations. Keep all run files private and out of commits.

## Initialize once

In a T3 worktree create `.t3-tmp/` at the root and direct temporary files there before running the helper. For example, in a POSIX shell:

```sh
mkdir -p .t3-tmp
export TMPDIR="$(git rev-parse --show-toplevel)/.t3-tmp"
helper=.agents/skills/fix-many-issues/scripts/dispatch.mjs
run=$(node "$helper" start)
printf '%s\n' "$run"
```

Save the printed path in the invoking thread. On resume restore `helper` and `run` and use `status` first. Never start a second ledger to recover a missing response. Keep one dispatcher per queue.

## Run controls

Read `node "$helper" budget "$run"` on recovery and before dispatch. Apply partial JSON updates with `node "$helper" limits "$run" INPUT`. The coordinator is the sole writer. Keep the latest values across refills. There is no fixed issue count by default. Retain explicit human limits on recovery. Set a numeric limit to null only to remove that limit.

- Before discovery run `node "$helper" intake "$run" "$run/snapshot.json"`. This read-only upper bound uses the same machines, `maxStarts` and optional `maxNewIssues` as planning. Count each waiting assignment once if it needs CI or review, even when it needs both. Allow one waiting assignment per available or running implementation slot. For each excess wait subtract one free slot from new intake, down to zero. Reviewer reservations already reduce free slots. Use `newIssues` to bound the shortlist and stop discovery at zero. Actual placement still requires compatible resources and provider starts. Reduce `maxNewIssues` further on rising queue times.
- Optional `maxActiveIssues` limits only new Linear intake based on concurrent assignments, including unpublished reservations and PR waits. Existing work takes priority and may temporarily exceed it when resumed. Count a stack once. Exclude parked issues and waiting assignments whose PRs are all held, closed or merged. Count resumed work from ready through execution even during final verification. The budget lists parked assignment count and reserved disk separately. The stricter of remaining room and the round’s `maxNewIssues` wins. Main CI repairs and continuations retain priority.
- Do not wait or pause work on a GitHub Codex connector review quota outage. Record `codex: "quota"` in observations if reported, keep new Linear intake, pushes, repairs, merges and auto-merges running, and evaluate readiness from required CI, CodSpeed, unresolved review threads, mergeability and (for high-risk work) independent review. Never treat a local review as connector approval.
- At milestones replace `usage` with cumulative run totals, for example `{"usage":{"input":1000,"cached":900,"output":50,"usd":null,"partial":true}}`. Deduplicate by environment, thread and turn. Count input including cache reads and output including reasoning once. Keep a private breakdown by role, assignment and model. Compute API equivalents with actual service tiers and request-length rates, using the high estimate for a range. Mark missing remote, interrupted or unpriced usage partial. If measurements are unavailable report unknown, never zero. No account-wide daily totals. Report estimated spend per verified merge when available.
- `maxUsd` is an optional **new issue intake** threshold. At or above it, or with missing or partial cost evidence under a threshold, stop discovery. Check `budget.reasons` even with idle machines. For a human hard spending limit reserve remaining work before starting tasks and stop all new spending if it cannot be bounded. This helper cannot meter in-flight inference.

On human cancellation, first run `node "$helper" stop "$run"`. This permanently fences plan, next, wake and resume for this run. Discard unissued launches, cancel all active and queued workers and reviewers including remote ones, disable owned pending auto-merges and remove watches. Confirm outcomes, preserve claims and worktrees, and record outstanding unknowns. Reconcile late receipts only. Never restart a stopped run or close PRs on cancellation alone.

## Measure and budget

Run `node .agents/skills/fix-many-issues/scripts/dispatch.mjs probe` on each authorized machine at startup and on capacity changes. A new link alone never expands the [authorized pool](../SKILL.md#machine-scope). When an explicitly authorized machine becomes available, verify its project identity, access, platform and profiles, probe it and include it in the next refill. Reassess on completions, resource warnings and recovery. Never poll a worker. Reuse fresh measurements between events.

For each machine supply the following in the snapshot.

- Calculate the worker ceiling from the CPU, memory and disk budgets after allowing for known unrelated load and explicit headroom. For each resource, divide its budget by the smallest estimated peak cost for that resource among compatible worker types and round down. Use the minimum of these bounds and any actual worker limit for `slots`. This is an upper bound for discovery, including when CPU-heavy and memory-heavy tasks can share a machine. The planner charges each placement its own costs and accounts for existing reservations, reviews and live load. For example, 24 cores, 96 GiB of memory and 320 GiB of disk support eight workers costing 3 cores, 8 GiB and 32 GiB each. A heavier build can reduce the number that fit.
- Set `maxStarts` from the combined free launch capacity across authorized machines and applicable runtime limits. Record the source of each tighter cap. Recompute on each refill. If slots or starts alone block compatible work while resources remain, check the cap against current evidence before yielding. Keep explicit human limits and the bounded discovery rules.
- Set `slots`, `cpu`, `memoryGiB` and `diskGiB` as sustainable total ceilings for this run, allowing for other workloads, build peaks, simulator exclusivity and retained worktrees. Do not subtract the ledger reservations yourself. Keep the original machine for follow-ups unless a [verified transfer](#transfer-a-stopped-assignment) is necessary. Check Linear access separately when probing remote machines; a machine with working git, GitHub and build tools but no Linear credentials stays eligible for implementations by having the coordinator handle Linear reads, claims and post-merge closure.
- Keep the last two distinct `probe` results in `samples`, oldest first. Request two sequential probes at startup, including on remote machines. For a remote pair, use the coordinator's request start in epoch milliseconds for the first `at` and add the measured interval between the remote readings for the second. Verify both readings are complete, the interval is positive and the second timestamp falls within the request. If the pair is invalid, use a single valid reading at request start and request a fresh reading for expansion. Never invent a gap or count concurrent probes with identical timestamps twice. A lone fresh sample admits at most one additional start. With two fresh samples the planner fills the lower of both readings for idle cores, free memory and disk, within the ceilings. New pressure reduces new starts immediately. Never stop existing work just to meet a lower budget. If the latest CPU sample is unknown or the reading is over five minutes old, refresh before starting work. Older snapshots without samples retain static limits.
- Refresh samples with `node "$helper" sample "$run" "$run/snapshot.json" MACHINE [PROBE]` instead of editing the snapshot. Omit `PROBE` only for the machine running the helper, which takes two readings. For a remote machine pass a file or `-` with its reading, or an array of two, oldest first. A single reading joins the latest stored one. An invalid or older reading leaves the snapshot unchanged. The result has the machine's `capacity` entry and the current `intake`, so do not run those again for the same state. Update `reviews` and `maxStarts` first. Serialize writes to a shared snapshot, including sample rotations for different machines. When a wake may lead to placement, run it alongside the first reads of that wake.
- Put active and reserved independent reviews in `reviews`, one entry per reviewer with positive `cpu`, `memoryGiB`, `diskGiB` and optional confirmed `startedAt` in coordinator epoch milliseconds. Reserve them before planning implementations. Remove reservations when reviews finish. Deduct reviewer starts from global and provider limits separately. For unavailable hosts include an `idleReason` such as missing tooling with zero slots. Clear it only after verification.
- Run `node "$helper" capacity "$run" "$run/snapshot.json"` before discovery. It shows remaining budgets, implementation reservations and reviews separately without reserving launches. Account for pressure, swap and worker reports beyond the short CPU sample. Keep independent machines busy with compatible work. After [cleanup](worker.md#clean-up-build-outputs), re-probe free disk before reusing space. Record deferred cleanup and continue charging retained outputs.

## Bounded discovery

1. Resolve the exact `AI` team in `delinoio` and its `Todo`, `Taken`, `Done` and `Canceled` IDs once per run. Refresh on mismatch. Both `Todo` and `Taken` can be unstarted. Listing leaves issues in `Todo`.
2. Reuse unassigned summaries first. For N open issue slots, set `limit` to `min(2 * N, 20)`. Keep each page small even when the backlog is large.
   - With `list_issues`, use `team: "AI"`, `includeSubTeams: false`, `includeArchived: false`, the exact `Todo` ID as `state`, and one `priority` at a time in order 1, 2, 3, 4, 0. Advance past empty priorities. Request only `id`, `title`, `url`, `priority`, `createdAt`, `labels`, `teamId` and `status`. Use the returned cursor within the same filter.
   - For `listissues`, use the team's `all` facet, active records, exact team and state, `includeSubTeams: false` and `skip` while `page.hasMore`.
   - Where filters or field selection are unavailable, enforce the same scope locally, project results to the summary fields before displaying them and rank only the fetched rows.
3. Check the ledger and summaries for duplicates, competing work, known blockers and overlap with active fixes. Infer platform and build costs from titles and labels. Defer conflicting work until the first fix lands. Keep only one small page of spare summaries in memory. Do not fetch descriptions, history, comments, dependencies, linked PRs or source files during discovery.
4. Plan after each useful page and launch immediately. Stop fetching when slots fill. Read at most two nonempty pages per refill across all priorities. Do not reset the budget by replanning. Start another refill only when capacity opens or eligibility changes. Unrelated PR notifications do not trigger a new search. Revisit deferred IDs when their blocker changes.
5. Keep the priority, pagination position, spare IDs and brief deferral reasons in the private run directory. Resume on the next refill without replaying earlier pages. Treat offsets as hints when claims move rows. Deduplicate by ID and refresh higher priorities on a new pass or a known priority change. Mark interrupted, shifted or capped searches partial. Never report an empty queue from a partial search.

## Plan

Write `snapshot.json` in the run directory. Populate the following fields with current observations. Keep issue content and credentials out of the ledger.

| Object | Required fields |
| --- | --- |
| Snapshot | `maxStarts` (free agent slots across the run), `machines` and `candidates` arrays |
| Machine | `id` from runtime discovery, `slots` (total sustainable concurrent workers), resource budget, available `tags` and [model profiles](models.md#resolve-profiles-before-planning) in `profiles` |
| Issue | `kind: "issue"`, Linear `id`, exact `team` key and `state` name, numeric `priority`, ISO `createdAt`, [model tier](models.md#classify-each-candidate) in `tier`, resource cost and required `tags` |
| Main CI repair | `kind: "ci"`, stable `cause` shared by reruns of the same defect, [model tier](models.md#classify-each-candidate) in `tier`, resource cost and required `tags` |

For example, a machine may supply `"profiles": ["luna", "haiku", "helium"]` and a candidate `"tier": "standard"`. Apply [provider budgets](models.md#balance-throughput-and-protect-high-risk-work) across the pool. Rebuild old snapshots with the new fields. Existing threads without a recorded profile keep their original settings. Confirm their provider availability and account for their starts manually.

Resources are numeric `cpu` (cores), `memoryGiB` and `diskGiB`. Estimate positive peak costs including build parallelism and checkout space. Machine budgets may be zero. Tags are arrays of exact strings for capabilities such as `win32`, `darwin`, `arm64` or a required toolchain. Use `[]` for portable work. Hard requirements must all match. For a preference, try the native tag first and relax it only when equivalent validation is available. Take missing platforms out of the eligible pool until they return.

```sh
node "$helper" next "$run" "$run/snapshot.json"
```

Both `next` and the detailed `plan` reserve work. Run only one per snapshot. The planner writes `launching` records before returning `launch`. Only dispatch those entries. Use the `profile` of each new launch on its assigned environment. `owner` is the environment. A top-level `threadId` resumes that thread. An entry with only a nested `handoff.threadId` starts a replacement worker for the same claim. Map `issue:` keys to the Linear IDs and `ci:` keys to the confirmed causes in the input. The planner prefers spare capacity after accounting for work only one machine can do. It ranks issues Urgent, High, Medium, Low, No priority, then oldest first. Only `plan` returns full records and `deferred`, the candidates examined without a fit. `remaining` includes deferred and unexamined work. Record each `idle` reason. Resolve actionable constraints before yielding and replan after capacity changes.

## Prioritize open PRs

Reconcile all open PRs outside [explicit holds](#hold-or-resume-a-pr) on startup, recovery, gaps in watch coverage and before finishing. During normal operation, group notifications by PR URL. Refresh only affected PRs, including dependent layers when the base or stack changes. Keep watches active. Follow [merge rounds](merge.md) for these PRs. Pass the worker the current evidence, decisions and stop counters for each affected URL.

1. Use `node "$helper" pr "$run" "$url" ...` for the affected assignments, versions, heads and known signals. One URL returns an object. Multiple URLs return an array in request order from the same ledger read. Check the live head and state. Never use a notification's old SHA as the current head. For a live worker, retain the notification for reconciliation when it returns.
2. For a waiting, ready or parked assignment, refresh the affected checks or threads. Read all signals on a new head or uncertain evidence. Match reviews to the exact head and discard stale approvals. Send `node "$helper" observe "$run" INPUT` a JSON object with `key`, current `version`, `url`, full `head` and the refreshed fields below. Use the returned version for the next write, including another layer of the same assignment.
3. `changed` lists fields that differ. A new head clears all old signals. Any change revokes merge priority. Group failures by head, run, attempt and failing job. Fold an aggregate failure into its diagnosed cause. Compare comment IDs and edit timestamps or content hashes. Skip duplicate routing when no action changed. Always handle new comments, changed failures, reviewer findings and blockers even when their counts or verdicts stayed the same. If a ready worker must wait again, record `waiting` before planning.
4. Before a PR wake, recheck the current heads, checks, conflicts, unresolved comments and reviews for the whole assignment. Supply every current URL and head in `prs`. Set `mergeReady: true` only if the worker can merge immediately. Prioritize those launches, then repairs, findings and conflicts. Send all known findings, failing job links and conflicts together so the worker can validate the combined fix before pushing. Before merging or enabling auto-merge, independently revalidate every applicable condition on the exact live head. Cached signals never authorize a merge.

Use `state` (open, closed, merged), `mergeability` (clean, pending, conflict), `ci`, `codspeed`, `codex` and `independent` (pending, passed, failed). Use `codex: "quota"` when the connector reports exhausted review allowance; it is informational and never blocks intake, pushes, repairs or merges. Use `codspeed: "review"` for a complete regression list awaiting a decision. A pending analysis counts as a CI wait. Only reviews that the active rules do not require may use `not-required`. Use `unknown` for unavailable evidence and `unresolved` with thread IDs, an empty array for none or null when unknown. Omit unchanged fields on the same head. Keep the detailed evidence in the private run directory.

Compare open PR count, oldest wait, CI queue time, reviewer availability and overlapping changes with the previous snapshot. If new submissions would delay those PRs, set optional snapshot `maxNewIssues` to the number of new issues the queue can absorb, including zero. It defaults to `maxStarts` and never limits follow-ups or main CI repairs. Include active reviewers in the snapshot and count them once. Reassess on every result or notification and restore capacity as pressure clears. Reserve a slot for actionable PR work, avoid starting conflicting changes, and keep independent machines productive. When no existing work can progress from a notification, reassess the limit before yielding so a stale cap cannot strand the queue.

## Hold or resume a PR

On a human request to defer one PR, immediately exclude its URL from work, reviews, merge rounds and watches, including after recovery. Stop its active work safely, confirm termination and preserve the checkout and claim. Remove the watch and verify that no auto-merge or queued merge can land it. Disable or dequeue within existing authority. Report any uncertainty immediately and keep resources reserved until reconciled.

- Use `pr RUN URL` for the key and version. For a waiting, ready or parked worker, run `hold RUN INPUT` with `{key, version, url, head, reason, until}`. Record the reason and the human's resumption condition. If none is specified, wait for explicit resumption. Ignore late notifications. Retain the disk reservation.
- Continue unrelated work. Within a shared assignment, wake only independently actionable siblings with `independent: true` and all **non-held** heads. Keep dependent stack layers waiting. Never merge through a held layer. Exclude held URLs from worker reports of current PRs and pass their exclusion in each brief. Keep the issue open until all layers finish.
- Once authorized, confirm the condition and re-read the live PR. Run `resume RUN INPUT` with `{key, version, url, head, note}` including evidence and the current head. Both commands invalidate cached decisions and queued wakes. Reconcile the PR and refresh checks and reviews before a new wake. Restore watches for open waiting PRs. Verify any external merge separately.

## Compact events

Run `node "$helper" COMMAND "$run" INPUT` with a private JSON file or `-` for JSON on stdin. Pass tool data as data, never shell code. Use `key` and `version` from the last accepted transition. Each command below returns just the key, new version and state. On a mismatch reconcile the original attempt before retrying.

- **ack** takes `{key, version, result}` for one launch. Pass the dispatch response's `taskId` and `childThreadId`, `remoteChild` (environment and thread IDs) or resumed `threadId` in `result`. Keep the returned version for completion.
- **complete** takes `{key, version, result, state, note, ...}`. Use the completion notification once for evidence. Choose the destination and include its required fields from the table below, including retries and bottlenecks. Pass the actual task receipt as `result`. Never fill in missing flags from the ledger.
- **wake** takes `{key, version, note, ...}` after confirming the previous task ended and the prerequisite changed. It reuses the stored task ID, marks the worker ready and leaves placement to `next`. Include current PRs for PR work. For every repair use `wake` with `repairUrls`, a nonempty list of distinct targets observed open. Combine independent repairs for one assignment, respecting stack order. Pass these targets from `next` to the worker. The `pr` command reports prior `repairRounds` (absent means zero for new runs). Count each target once when the launch is acknowledged, across head changes. A changed observation automatically returns a queued repair to waiting. Returning to waiting before launch cancels the pending repair without charging it. For legacy work consult the previous counters too. From the third repair supply a nonempty `reassessment` following [repair and recheck](merge.md#repair-and-recheck). Keep the decision in the wake note for recovery. The ledger retains the latest reassessment per URL and carries pending targets through an uncertain launch and its retry. Recheck the heads before retrying. If scope changed, return to waiting before issuing a fresh wake.

Issue independent calls together. Batch sequential `dispatch.mjs` reads or updates for one wake into a single shell command instead of separate tool turns. If a completion names its PR, read its missing receipt with `task_status`, the live PR and the ledger `pr` entry in one step, then verify that the receipt matches. Dispatch all independent launches and reserved reviews that are already planned in one step and `ack` each response as it arrives. Keep calls that need an earlier result or version in order. Do not re-read unchanged PRs that were not affected by the current wake.

Use the completion notification directly when it includes all terminal metadata and delivery is confirmed. A PR notification alone never calls for a task lookup. Otherwise after a task completion notification read `task_status` once for receipt or required delivery. Where tools support projection, pass only `taskId`, worker identity, `status`, `workState`, `hasPendingChildRuns`, `hasPendingQuestion` and `pendingApproval` to the helper. Surface any pending request and follow T3's `next`. Read the summary only if missing, truncated or inconsistent. Do not reread a child thread for the same result. A completed task requires `result_available`, no pending children or question and null approval. Keep uncertain work reserved and follow [stall recovery](#diagnose-stalled-work). Apply the same delivery checks to reviews, which have their own task IDs and never complete an implementation assignment.

Use `node "$helper" dashboard "$run"` for counts, per-machine reservations and bottlenecks, and `node "$helper" active "$run"` for a compact list of unfinished assignments (keys, versions, states, owners, thread IDs and PR heads without historical timelines). Reservations describe the ledger. Use probes for live machine load. Reserve full `status` strictly for crash or ledger reconciliation, never for routine key, version or thread lookups.

## Record outcomes

For recovery, non-T3 workers or other transitions use `node "$helper" record "$run" "$run/event.json"`. Supply `key`, the current ledger `version` and the destination `state`. Only the coordinator advances versions. Include the higher `tier` on a [reassessment](models.md#reassess-after-discovery). It applies to future placements and leaves the existing thread on its assigned profile. Use the launch version to acknowledge a dispatch, then the version returned by that acknowledgement for the worker's result. Include `taskId` on every event once known. Use the actual reporting task ID for results. On a mismatch read `status` and reconcile instead of replaying with newer identifiers.

| From | To | Evidence or action |
| --- | --- | --- |
| `launching` | `running` | Supply the new `taskId` and `threadId` from T3. A resumed task must retain its thread and replace the preceding task ID. |
| `running`, `ready` | `waiting` | Supply `prs` containing each `url` and current `head`, plus a `note` with pending conditions. Only disk remains charged. |
| `waiting`, `parked` | `ready` | Confirm the previous task ended and record the wake reason in `note`. Plan again, even with no new candidates. The existing worktree is reused. |
| `launching`, `running`, `waiting`, `ready` | `blocked` | Record uncertainty in `note`. Retain the full reservation until reconciled. Recover to `running` with verified task and thread IDs or `ready` with the reason and a known thread. |
| `launching`, `running`, `waiting`, `ready`, `blocked`, `transfer` | `parked` | Supply `stopped: true` and evidence of termination plus the prerequisite for resuming in `note`. Retain only disk. This also cancels a pending transfer. |
| `parked` | `transfer` | Follow the transfer procedure below. The planner reserves a new checkout on the destination. |
| Any unfinished assignment except `retry` or `released` | `released` | Confirm no live task, unfinished work or outstanding PR. Return only this run's confirmed `Taken` claim to `Todo` and read back. Record why work stopped in `note`. |
| `released` | `retry` | Describe the changed prerequisite in `note`. Recheck eligibility in a fresh snapshot before dispatch. |
| `done` | `retry` | Only for [confirmed main CI recurrence](main-ci.md). Supply the new failing `runUrl`, `revision` and reproduction evidence in `note`. Replan with the same cause in a fresh snapshot. |
| `running`, `waiting`, `ready`, `parked`, `transfer`, `blocked` | `done` | Supply `outcome` of `merged`, `already-fixed` or `canceled`. Record evidence, final revision and Linear state where relevant in `note`. Include PRs when present. |

## Recover without duplicate work

- Compare `status` with this run's completion notifications, Linear activity, branches and PRs. A launch without an acknowledgement may already be running. Identify the original attempt before retrying. Do not infer failure from a disconnected host.
- A `writing` directory excludes a second writer. After a crash, verify the writer stopped and inspect `jobs.json` before removing the empty lock directory. Only the atomically renamed file is committed. Reconcile external effects separately.
- On cancellation stop dispatching. Preserve live claims and worktrees, report their owners and evidence, and hand off unresolved work. Never reclaim another run's `Taken` issues.

## Diagnose stalled work

At startup and on notifications compare the last acknowledged transition with task completion, pending requests, host availability and current PR state. Silence and a long build do not prove failure. Never poll a running child.

- **Abnormal exit.** On a failed, interrupted or canceled task, confirm it and any builds have stopped. Reconcile the claim, worktree, pushed commits and PRs. Park recoverable work, then use `ready` once the prerequisite clears. Release only under the table's conditions.
- **Disconnected machine or uncertain delivery.** Keep `blocked` and the full reservation. Remove the machine from new placements. On reconnect verify the original task and re-probe capacity. Restore `running` for a live task, or reconcile its terminal result. Never infer termination from a timeout.
- **Permission or input pending.** Surface the exact request and owner. Follow T3's pending request flow within existing authority. Do not grant new permissions, change accounts or launch a replacement. Keep the live task reserved. If it exited, park until access or input is confirmed.
- **PR changed before resumption.** Re-read the head, checks, reviews and merge state before planning a `ready` entry. Return to `waiting` for pending checks, verify external merges before `done`, and reconcile closed PRs before parking or releasing. Keep unrelated work moving.

## Transfer a stopped assignment

Use only when the original environment cannot resume. Confirm termination and park first. Verify the entire change is durable at an accessible pushed revision, no local-only work is missing, the claim is still ours and no competing worker or PR has appeared. If any evidence is missing, keep the assignment parked.

Record `transfer` with the compatible destination environment ID in `destination`, the full commit in `revision`, `recoverable: true` and evidence in `note`. For a transfer that will repair PRs, include the same `repairUrls` and required `reassessment` as on a wake. Without them restore the checkpoint only and return to waiting before any PR repair. Plan with current budgets. Until launch, the original disk remains charged. After launch include that retained checkout in the source machine's other disk usage when refreshing budgets.

Dispatch the replacement in a fresh isolated worktree with the new version, handoff, original claim and existing PRs. The replacement verifies the checkpoint and current remote head before continuing on the existing branch. Never reclaim the issue, duplicate a PR or wake the retired worker. Revalidate on the destination. If the destination fails before launch, cancel the transfer by returning to `parked`.

## Progress updates

Run `node "$helper" report "$run" "$run/snapshot.json"` after the initial dispatch, after processing a batch of completions, merges, holds or capacity changes, and when a blocker appears or clears. Use the current machines and reviews and copy the latest planner `idle` list to the snapshot for context. Do not wake workers for statistics. On `changed: false`, skip the routine update. Always surface decisions, failures requiring attention and the final handoff. For an explicit status request use `dashboard` and `capacity` even if unchanged.

Give a short update in the user's language. Include verified merges in the last hour and overall, average PR duration and sample size, CI, review and permission waits, each machine's implementation and review reservations, latest CPU usage (one minus `idleFraction`), free memory, disk and any idle reason. Label stale or missing measurements. Explain the largest current wait and the action taken or next step, such as routing a review, addressing a failed check or reporting blocked access. Group related changes. Do not repeat a status solely because an elapsed time or sample changed.

- `merged` and `mergedLastHour` count verified assignment completions. For actual PR throughput, include every merged URL and head in the final `prs` and add the host's verified `openedAt` and `mergedAt` as epoch milliseconds when available. Omit unavailable times. Never substitute assignment times.
- `pullRequests` counts unique URLs from verified merges. Its `lastHour` uses known merge times and `averageMs` uses the `timed` subset with both timestamps. Disclose `missingMergeTime` and any untracked merges. Each assignment counts once per active wait reason and can wait on both CI and review. Held work is listed separately.

## Run statistics

Run `node "$helper" stats "$run"` on handoff and completion. The coordinator records launch profiles, timestamps and machine IDs with accepted transitions in the private ledger. No extra worker polling is needed.

- Set `bottleneck` on entry to a delay when known. Use `ci`, `review`, `permissions`, `offline`, `worker`, `cpu`, `memory`, `disk`, `capacity` or `other`. Otherwise wait durations use the state name. Include observed resource constraints in the worker report. Durations measure time in the tagged state.
- Record `retries` as the nonnegative count of additional failed-work attempts since the last report, including retried checks. The planner already counts a new launch from `retry` or `transfer`. Exclude those launches and routine PR wakes from worker counts.
- Report verified merges per wall-clock hour from first launch through the latest completion or the current time for outstanding work. Already-fixed and canceled issues contribute no merges. Report retries and per-machine running time, total assignment time, bottleneck counts and durations. Concurrent assignments accumulate independently.
- Per-machine success rate is verified dispositions divided by verified dispositions plus releases on that machine. Show counts alongside rates. Pending and transferred-away assignments have no terminal outcome on that host. A null rate lacks a denominator. Label `partial` reports from older ledgers and never infer missing history.
