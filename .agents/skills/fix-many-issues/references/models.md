# Model selection

For a new coordinator, configure the invoking thread or automation with GPT-6.2 Sol High (`sol`) or Claude Sonnet 5.6 High (`sonnet`). Either is suitable. Prefer the provider with more available capacity when both are authorized. Use standard speed. The dispatcher selects workers only. Keep the current coordinator on resume.

## Classify each candidate

Use only the title and labels during Linear discovery, or the confirmed failure evidence for a main CI repair. Keep priority and age separate from difficulty.

First apply the [high-risk criteria](worker.md#independent-review). A credible risk sets `tier` to `high-risk` regardless of score, urgency or patch size. For example, a one-line authorization check qualifies. Classify by problem nature and technical risk rather than directory path alone: frontend directories can contain async concurrency or state-machine races. Keep ordinary web/console UI fixes, `already-fixed` verification and straightforward CI repairs in `simple` or `standard` (`deepseek`). Route Rust or Go concurrency and locking, streaming or metering protocol parsers, filesystem permissions or `umask` handling, and asynchronous cache, pagination or lifecycle state machines to at least `complex` (or `high-risk` when risk criteria apply) so they start on `sonnet` or `sol` instead of `deepseek`. Otherwise score each dimension from 0 to 2. Use 1 for unknowns. Treat intermittent behavior with no known trigger as an unclear reproduction. Reserve `simple` for clearly mechanical work and use at least `standard` otherwise.

| Dimension | 0 | 1 | 2 |
| --- | --- | --- | --- |
| Cause | Known fix | Investigation needed | Unclear reproduction or cause |
| Scope | One component | Several modules | Multiple services or contracts |
| Verification | Existing check | New test | Complex setup or intermittent failure |
| Design | Mechanical | Local choice | Architectural decision |

| Score | `tier` | Eligible profiles in tie order |
| --- | --- | --- |
| 0–1 | `simple` | deepseek |
| 2–3 | `standard` | deepseek |
| 4–5 | `advanced` | deepseek, sonnet |
| 6–7 | `complex` | sonnet, sol, terra, carbon |
| 8 | `exceptional` | astra, opus, neon |
| Risk override | `high-risk` | sol first, then opus, then neon |

Only use `exceptional` when evidence supports 2 points on all four dimensions. Risk takes precedence even at 8 points. If no listed profile fits, defer the job and keep other work moving. Spare capacity on a more expensive model never expands the eligible set.

## Resolve profiles before planning

Check `orchestrator_capabilities` once per environment at startup. Search by model ID if the shortlist is incomplete. Include in the machine's `profiles` only authorized, available targets that support child tasks, the required provider crossing and the exact option. Respect any narrower human selection. Save the resolved provider instance IDs, models and options per environment in the private run directory (for example `$run/profiles.json`) and reuse that cache across subsequent launches; do not re-call `orchestrator_capabilities` before every delegation unless an environment joins, provider configuration changes or a launch reports an unavailable target. Outside T3, use only profiles the local worker runtime can select and verify.

| Profile | Budget group | Model ID | Option |
| --- | --- | --- | --- |
| deepseek | omp | `cloudflare-coding/dynamic/deepseek-v4.1-flash` | `thinking: high` |
| carbon | gemini | `gemini-4-carbon` | `thought_level: high` |
| neon | gemini | `gemini-4-neon` | `thought_level: high` |
| terra | codex | `gpt-6.1-terra` | `reasoningEffort: high` |
| sol | codex | `gpt-6.2-sol` | `reasoningEffort: high` |
| astra | codex | `gpt-6.3-astra` | `reasoningEffort: high` |
| sonnet | claude | `claude-sonnet-5-6` | `effort: high` |
| opus | claude | `claude-opus-5-6` | `effort: high` |

For each fresh worker or reviewer, set `target.providerInstanceId`, `target.model` and `target.options` explicitly alongside the placement fields. For `deepseek`, resolve `model:omp/cloudflare-coding/dynamic/deepseek-v4.1-flash` to the OMP instance and use the model ID in the table. For Codex use `serviceTier: default` when supported. If a selected target becomes unavailable, report it and reconcile the launch before replanning. Never silently substitute another model or lower effort.

Use only the listed profiles for launches and resumes. The only additional profiles allowed for verified resumes are `astra-xhigh` and `opus-xhigh`. Defer any thread whose profile is missing or unsupported.

## Balance throughput and protect high-risk work

For ordinary tasks the planner favors machines with spare capacity after accounting for host-specific work. When possible it saves limited provider starts for jobs that require that provider or prefer it for high risk. It then favors the provider with fewer active workers across the run, fewer total starts and finally the earlier profile in the table. For high-risk work the planner follows the listed preference order even under load.

Use optional snapshot `maxProviderStarts` for known remaining starts across machines this round, for example `{"omp": 3, "codex": 2, "claude": 1, "gemini": 0}`. Deduct reviewer starts and earlier launches including resumes before replanning. Omit unknown limits. Catalog availability and launch counts do not measure token quota. Remove exhausted profiles until capacity returns.

For independent high-risk review and rechecks, choose from the high-risk profiles. Prefer a different provider from the implementer, using a fresh uninvolved reviewer on the same provider if necessary. If none is available, keep the PR waiting. Record the reviewer profile with the reviewed head.

## Reassess after discovery

Before claiming or editing, the worker checks the full evidence against the tier. Keep the original assignment if the work is easier. If the evidence raises the tier beyond the assigned profile, return the revised tier and reason without claiming or editing. After confirming termination and no outstanding work, the coordinator records `released` with the higher `tier`, then `retry` when a qualified worker is available. Use the revised tier in the next snapshot. The planner retains the higher assessment across refills.

After a claim, preserve ownership and the original thread. If new evidence reveals high risk, pause implementation and report the evidence. After confirming the worker stopped, the coordinator records `parked` with the raised `tier` and obtains an independent read-only assessment using a high-risk profile. Resume through `ready` with the findings. This assessment does not replace independent review of the final head.

Retry counts are for reporting only. Transient retries, flaky checks, interrupted tasks and mechanical base-merge or conflict-only rounds never trigger a model change or extra reviewer by themselves.

However, when a `deepseek` worker (`simple`, `standard` or `advanced`) enters a **second consecutive non-conflict defect repair round** on the same PR driven by Codex blocking findings (`P0`, `P1` or `P2`) or independent review blocking findings, escalate the assignment instead of keeping `deepseek` in a repair loop:

1. Confirm the `deepseek` worker stopped and verify the pushed head revision.
2. Record `parked` with `stopped: true`, then record `transfer` with `tier` raised to `complex` (or `high-risk` if risk criteria apply), `destination` set to the same machine or another compatible machine, `revision` set to the verified pushed head, `recoverable: true`, the open `repairUrls` and a concrete root-cause `reassessment`.
3. Let `next` launch a fresh `sonnet` or `sol` worker on the raised tier with the prior findings and reassessment.

If blocked for another reason, report the failing step, attempted fixes and missing prerequisite. The coordinator evaluates that evidence and follows [stall recovery](dispatch.md#diagnose-stalled-work).
