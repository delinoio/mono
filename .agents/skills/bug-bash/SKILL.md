---
name: bug-bash
description: Run a local Delino bug bash with configurable stopping conditions and file each finding in Triage for https://linear.app/delinoio/team/AI as soon as it is verified. Use only when a human explicitly invokes $bug-bash or requests this workflow.
disable-model-invocation: true
---

# Delino bug bash

Run only on explicit human request. In a full run, **file each verified finding immediately in `Triage` for <https://linear.app/delinoio/team/AI>**. For discovery only or a dry run, keep everything local and skip all Linear steps, including recovery. Creating, editing or describing the skill does not launch it.

## Set the scope and budget

Run from the repository root with the Node.js version pinned in `.nvmrc`. Read the [QA contract](../../../docs/repository-qa-contract.md) and find the relevant product contracts in the [catalog](../../../docs/README.md). Default to the local Console suite and up to 12 concurrent agents. Use the requested scope and concurrency when specified.

- With no stopping condition, stop at **500 distinct verified findings or 1 hour**, whichever comes first. Explicit conditions replace both defaults. Apply the first limit reached across all workers combined.
- For example, `$bug-bash 40 findings` uses `--count 40` alone. `$bug-bash SandRun for 20 minutes or 75 findings with 4 agents` uses `--scope SandRun --duration 20m --count 75 --workers 4`.
- Convert other measurable conditions to `--until "each selected journey has been tested"` or equivalent. The coordinator evaluates this text after each result and records when it becomes true. The helper never runs it as code.
- On resume, reuse the exact run directory. Check `status`, existing reports, running workers and any pending writes before continuing. Keep the original deadline. For a full run, [reconcile existing issues](references/linear.md) before any new writes. If frozen, go directly to final verification or handoff.

## Prepare local QA

Follow the QA contract prerequisites. In a T3 worktree create `.t3-tmp/` and export `TMPDIR="$(git rev-parse --show-toplevel)/.t3-tmp"` before running helpers. Use private run files for all scratch work. Check `pnpm qa:status`. Reuse a healthy stack for this checkout. If absent, run `pnpm qa:up` and record ownership. Never reset or remove a pre-existing stack.

Use synthetic data and local endpoints only. Keep the private QA state, credentials and raw browser logs out of chat, issues and commits. Avoid external actions, real spending, jobs and changes to shared settings. For a requested mobile run follow the [mobile procedure](../../../docs/repository-qa-contract.md#mobile) instead, with one app, platform and worker and no Console stack.

For a full run, [verify the Linear destination](references/linear.md#identify-the-destination) during setup. Start the clock once, immediately before exploration. The deadline limits discovery only. Keep it fixed while filing issues and finish pending writes after discovery stops. Append the selected options to `start`. Save the printed path for recovery.

```sh
helper=.agents/skills/bug-bash/scripts/bash-run.mjs
run=$(node "$helper" start)
printf '%s\n' "$run"
node "$helper" status "$run"
```

## Verify and file each finding during exploration

1. Run `pnpm qa:bash --concurrency 12` with the chosen concurrency and optional `--product` from the QA contract. The ledger options do not configure the launcher. The standard suite has two scenarios per area. Monitor live `findings.jsonl` and check final reports for additional evidence. Inspect exit status 1 for findings or launcher failure and 2 for incomplete coverage.
2. Use focused local tests for short budgets or remaining coverage. Assign non-overlapping flows to available agents within the same concurrency cap. For 12 Console agents, split shell, Accounts, OwnSand devices and sandboxes, SandRun profiles and queue, SandCrew lists and chat, SandFlow, Gateway access, routing and usage. Narrow this split to the requested scope. Give each agent the shared deadline, a private output path and instructions to append observations promptly, with no further delegation, repository edits, service management or issue writes.
3. For focused browser work reuse the local browser, config and sign-in setup in `apps/console/e2e/{browser,config,bug-bash}.ts`. Exercise navigation, validation, error recovery, keyboard access, responsive layouts and state changes. Check visible symptoms against screenshots or measurements. Recheck shared tenant changes in isolation. Distinguish offline dependencies and fixture limitations from defects.
4. Reproduce each candidate and check the owning contract and source line. Count only observed browser behavior or a repeatable controlled test. Describe mocked inputs explicitly. Exclude speculation, code-only leads and intended behavior. Merge variants of the same defect across workers, locales and viewports. Never pad a target.
5. Only the coordinator writes the register. As soon as you verify a distinct finding, replace `$run/reviewed.jsonl` with that one object in English and run `accept`. Use severity 1 (minor) through 5 (severe), proof `Browser` or `Test`, a tracked source location and a concise verb phrase without the domain prefix. Supply `domain` when the area differs from the contract identifier. Quote non-mention `@` text in backticks. Check for private data before accepting.

```json
{"area":"Console","title":"keep navigation available when a product bundle fails","severity":4,"proof":"Test","steps":"Block one product chunk locally and open that product from the catalog.","expected":"Keep the shell visible and offer a retry.","actual":"The entire shell disappears.","source":"apps/console/src/App.tsx:559","evidence":"With the chunk request intercepted, the root had zero children."}
```

```sh
node "$helper" accept "$run" "$run/reviewed.jsonl"
```

The helper checks the count and deadline on each admission and skips repeated titles within a domain after case and whitespace normalization. It does not judge evidence, merge different titles or stop processes. Check `stop` after each admission and monitor `status` during exploration. Bound waits by the remaining time, including during Linear calls and while the launcher runs. Stop all exploration started by this run when a limit fires. For a custom condition, accept only through the triggering item. If coverage is exhausted or blocked, record that limitation and report the shortfall.

For a full run, immediately [file and verify](references/linear.md#file-each-new-draft) each entry in the `accept` response's `newDrafts` before reviewing the next candidate. An empty array means there is nothing new to file. Include the finding that triggered a stop. Do not wait for the launcher, a batch or `finish`. If Linear is blocked, preserve the findings and resume filing as soon as possible. On cancellation, stop new writes and record any in-flight calls.

## Freeze and verify

Run `node "$helper" finish "$run"`. For a custom stop or early finish also pass `--reason "…"` with the observed reason. This freezes the register and exports `findings.md`, `findings.csv`, `findings.jsonl` and `drafts.jsonl`. Preserve partial results. Stop owned workers and run `pnpm qa:down` only for a stack this run created, including on failure.

For a full run with findings, [reconcile the complete run](references/linear.md#reconcile-the-complete-run) and recover only confirmed omissions. Never replay the full export. Respect cancellation and discovery-only requests. Report the revision, coverage, stop reason, accepted count, number of verified `Triage` issues for <https://linear.app/delinoio/team/AI> and any unresolved writes or omissions. Provide the issue index or links. Keep the run available for recovery within the worktree. Outside T3, deliver the requested outputs before cleaning temporary files.
