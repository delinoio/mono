# Linear publication and recovery

Use the Linear connector from the coordinator only. Follow the [issue tracker contract](../../../../docs/repository-issue-tracker-contract.md). The local helper prepares and checks files. It never contacts Linear.

## Identify the destination

Resolve the active team with key `AI` in the `delinoio` workspace using `listteams`. Retrieve the team's `issueStates` with `retrieveentities` and select its `Triage` state. Verify both IDs before writing. If unavailable, keep the drafts and report the blocker. Never fall back to Backlog, another team or a default state.

Inspect the frozen `drafts.jsonl` for accurate English issue text, safe evidence and the seven required sections. Each draft contains a title, description and a unique marker of the form `<run directory name>/BB-<ordinal>` in Evidence. Preserve that marker on every attempt. Do not publish private paths, credentials, raw logs or unrelated data.

## Reconcile before creating and after any interruption

1. Check for an active publisher or in-flight calls for this run. Let them settle before another write. Read any local attempt log, saved issue IDs and `linear.csv`. Use the original run path throughout.
2. With `listissues`, select the exact team, facet `all`, `includeSubTeams: false`, `archiveMode: "all"` and a description filter containing the run name. Page with `limit: 50` and `skip` until `page.hasMore` is false. Fetch full issues with `retrieveentities` in batches of at most ten as needed. Check known IDs directly if the listing lags. Never infer a match from position, sequential issue keys or title alone.
3. Match the complete marker in Evidence. Confirm the team, title, URL and current state. If this run mistakenly created an issue in Backlog, correct only that confirmed issue to Triage and read it back. Preserve deliberate human changes. Investigate ambiguous matches or unexpected states before proceeding.
4. Write a fresh `$run/snapshot.jsonl` with one JSON object per remote match and string fields `marker`, `key` (Linear identifier), `url`, `title` and `status` (state name). An empty file is valid only after a complete search with no matches. Run the following command and stop on any error.

```sh
python3 "$helper" reconcile "$run" "$run/snapshot.jsonl"
```

The helper checks the frozen drafts, rejects duplicate or lost mappings, and writes `linear.csv` plus `unmatched.jsonl`. An unmatched marker alone does not prove a previous create failed.

## Publish and verify

For each confirmed missing draft, log the marker and pending attempt to `$run/attempts.jsonl` before sending. Use one `createissue` call per draft with the resolved IDs and these fields.

```js
({ team: { id: teamId }, state: { id: triageId }, title: draft.title, description: draft.description })
```

Record each returned ID, key and marker immediately, even within a batch. When available, call `link_issue` for each filed issue. Track linkage failures separately. Do not create another issue to repair a failed link. Keep unrelated issues and optional fields untouched.

On throttling, respect the indicated delay. After a timeout, interruption or uncertain response, check the original call and repeat the remote reconciliation. Retry only when the attempt has stopped and absence is confirmed. If uncertain, hold that marker and report it. Continue with independent confirmed items.

After writes settle, read all pages again and reconcile a fresh snapshot. Completion requires one distinct verified AI Triage key per frozen marker and zero unmatched drafts. Report discrepancies and partial progress accurately. Include the verified index in the handoff.
