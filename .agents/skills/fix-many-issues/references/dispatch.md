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

## Measure and budget

Run `node .agents/skills/fix-many-issues/scripts/dispatch.mjs probe` in each environment. A probe returns only capacity and capabilities. The CPU idle fraction is a short sample and can be null. Free memory excludes potentially reclaimable memory. Cross-check with native pressure, sustained load, swap and worker reports before sizing builds.

Give each machine a total budget for this run after allowing for other workloads. The planner subtracts this run's existing assignments. When updating budgets from free resources, add back resources already charged to this run to avoid counting them twice. Allow for retained worktrees after completion. Increase concurrency when headroom persists. Stagger competing builds or simulator sessions under pressure while overlapping lighter work. Preserve the original machine for follow-ups.

## Plan

Write `snapshot.json` in the run directory. Populate the following fields with current observations. Keep issue content and credentials out of the ledger.

| Object | Required fields |
| --- | --- |
| Snapshot | `maxStarts` (free agent slots across the run), `machines` and `candidates` arrays |
| Machine | `id` from runtime discovery, `slots` (total sustainable concurrent workers), resource budget and available `tags` |
| Issue | `kind: "issue"`, Linear `id`, exact `team` key and `state` name, numeric `priority`, ISO `createdAt`, resource cost and required `tags` |
| Main CI repair | `kind: "ci"`, stable `cause` shared by reruns of the same defect, resource cost and required `tags` |

Resources are numeric `cpu` (cores), `memoryGiB` and `diskGiB`. Estimate positive peak costs including build parallelism and checkout space. Machine budgets may be zero. Tags are arrays of exact strings for capabilities such as `win32`, `darwin`, `arm64` or a required toolchain. Use `[]` for portable work. Hard requirements must all match. For a preference, try the native tag first and relax it only when equivalent validation is available. Take missing platforms out of the eligible pool until they return.

```sh
node "$helper" plan "$run" "$run/snapshot.json"
node "$helper" status "$run"
```

The planner writes `launching` records before returning `launch`. Only dispatch those entries. `owner` is the environment. An entry with a `threadId` resumes that thread. Map `issue:` keys to the Linear IDs and `ci:` keys to the confirmed causes in the input. The planner prefers spare capacity after accounting for work only one machine can do. It ranks issues Urgent, High, Medium, Low, No priority, then oldest first. `deferred` lists candidates examined without a fit. `remaining` includes deferred and unexamined work. Replan after capacity changes.

## Record outcomes

Use `node "$helper" record "$run" "$run/event.json"` for each transition. Supply `key`, the current ledger `version` and the destination `state`. Only the coordinator advances versions. Use the launch version to acknowledge a dispatch, then the version returned by that acknowledgement for the worker's result. Include `taskId` on every event once known. Use the actual reporting task ID for results. On a mismatch read `status` and reconcile instead of replaying with newer identifiers.

| From | To | Evidence or action |
| --- | --- | --- |
| `launching` | `running` | Supply the new `taskId` and `threadId` from T3. A resumed task must retain its thread and replace the preceding task ID. |
| `running` | `waiting` | Supply `prs` containing each `url` and current `head`, plus a `note` with pending conditions. Only disk remains charged. |
| `waiting` | `ready` | Record the wake reason in `note`. Plan again, even with no new candidates. The existing worktree is reused. |
| `launching`, `running`, `waiting` | `blocked` | Record uncertainty in `note`. Retain the full reservation until reconciled. Recover to `running` with verified task and thread IDs or `ready` with the reason and a known thread. |
| `launching`, `running`, `blocked` | `released` | Confirm no live task, unfinished work or outstanding PR. Return only this run's confirmed `Taken` claim to `Todo` and read back. Record why work stopped in `note`. |
| `released` | `retry` | Describe the changed prerequisite in `note`. Recheck eligibility in a fresh snapshot before dispatch. |
| `running`, `waiting`, `blocked` | `done` | Record verified disposition, evidence, final revision and Linear state where relevant in `note`. Include PRs when present. |

## Recover without duplicate work

- Compare `status` with this run's completion notifications, Linear activity, branches and PRs. A launch without an acknowledgement may already be running. Identify the original attempt before retrying. Do not infer failure from a disconnected host.
- A `writing` directory excludes a second writer. After a crash, verify the writer stopped and inspect `jobs.json` before removing the empty lock directory. Only the atomically renamed file is committed. Reconcile external effects separately.
- On cancellation stop dispatching. Preserve live claims and worktrees, report their owners and evidence, and hand off unresolved work. Never reclaim another run's `Taken` issues.
