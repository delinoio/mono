# Model selection

Use GPT-6.3 Astra High with Priority for the coordinator when configuring a new run. The invoking thread controls its own model. Keep the current coordinator on resume.

## Classify each candidate

Use only the title and labels during Linear discovery, or the confirmed failure evidence for a main CI repair. Keep priority and age separate from difficulty.

First apply the [high-risk criteria](worker.md#independent-review). A credible risk sets `tier` to `high-risk` regardless of score, urgency or patch size. For example, a one-line authorization check qualifies. Otherwise score each dimension from 0 to 2. Use 1 for unknowns. Treat intermittent behavior with no known trigger as an unclear reproduction. Reserve `simple` for clearly mechanical work and use at least `standard` otherwise.

| Dimension | 0 | 1 | 2 |
| --- | --- | --- | --- |
| Cause | Known fix | Investigation needed | Unclear reproduction or cause |
| Scope | One component | Several modules | Multiple services or contracts |
| Verification | Existing check | New test | Complex setup or intermittent failure |
| Design | Mechanical | Local choice | Architectural decision |

| Score | `tier` | Eligible profiles in tie order |
| --- | --- | --- |
| 0–1 | `simple` | hydrogen, sonnet, sol, neon, astra, opus |
| 2–3 | `standard` | sol, sonnet, neon, astra, opus |
| 4–5 | `advanced` | astra, opus, neon |
| 6–8 | `complex` | astra-xhigh, opus-xhigh |
| Risk override | `high-risk` | astra-xhigh first, then opus-xhigh |

## Resolve profiles before planning

Check `orchestrator_capabilities` for each environment. Search by model ID if the shortlist is incomplete. Include in the machine's `profiles` only authorized, available targets that support child tasks, the required provider crossing and the exact option. Respect any narrower human selection. Keep the resolved provider instance IDs per environment in the private run directory. Outside T3, use only profiles the local worker runtime can select and verify.

| Profile | Budget group | Model ID | Option |
| --- | --- | --- | --- |
| hydrogen | gemini | `gemini-4-hydrogen` | `thought_level: medium` |
| neon | gemini | `gemini-4-neon` | `thought_level: high` |
| sol | codex | `gpt-6.2-sol` | `reasoningEffort: high` |
| astra | codex | `gpt-6.3-astra` | `reasoningEffort: high` |
| astra-xhigh | codex | `gpt-6.3-astra` | `reasoningEffort: xhigh` |
| sonnet | claude | `claude-sonnet-5-6` | `effort: high` |
| opus | claude | `claude-opus-5-6` | `effort: high` |
| opus-xhigh | claude | `claude-opus-5-6` | `effort: xhigh` |

For each fresh worker or reviewer, set `target.providerInstanceId`, `target.model` and `target.options` explicitly alongside the placement fields. For Codex workers use `serviceTier: default` when supported to avoid inheriting coordinator Priority. If a selected target becomes unavailable, report it and reconcile the launch before replanning. Never silently substitute another model or lower effort.

## Balance throughput and protect high-risk work

For ordinary tasks the planner favors machines with spare capacity after accounting for host-specific work. When possible it saves limited provider starts for jobs that require that provider or prefer it for high risk. It then favors the provider with fewer active workers across the run, fewer total starts and finally the earlier profile in the table. For high-risk work it prefers Astra XHigh even under load. If neither XHigh profile fits, defer that job and continue other eligible work.

Use optional snapshot `maxProviderStarts` for known remaining starts across machines this round, for example `{"codex": 2, "claude": 1, "gemini": 0}`. Deduct reviewer starts and earlier launches including resumes before replanning. Omit unknown limits. Catalog availability and launch counts do not measure token quota. Remove exhausted profiles until capacity returns.

For independent high-risk review prefer Opus High for a Codex implementation and Astra High for a Claude implementation. Use XHigh for disputed findings. Prefer a different provider, allowing a fresh uninvolved reviewer on the same provider at that effort if necessary. If none is available, keep the PR waiting. Record the reviewer profile with the reviewed head.

## Reassess after discovery

Before claiming or editing, the worker checks the full evidence against the tier. Keep the original assignment if the work is easier. If the evidence raises the tier beyond the assigned profile, return the revised tier and reason without claiming or editing. After confirming termination and no outstanding work, the coordinator records `released` with the higher `tier`, then `retry` when a qualified worker is available. Use the revised tier in the next snapshot. The planner retains the higher assessment across refills.

After a claim, preserve ownership and the original thread. If high risk emerges on a lower profile or two attempts fail on the same underlying defect, pause implementation and report the evidence. After confirming the worker stopped, the coordinator records `parked` with the raised `tier` when applicable. Obtain a fresh read-only XHigh assessment, preferably from the other provider, before resuming the owner with the findings through `ready`. Keep the assignment parked if no qualified assessment is available. This assessment does not replace independent review of the final head. CI queues, missing access and transient infrastructure failures follow [stall recovery](dispatch.md#diagnose-stalled-work).
