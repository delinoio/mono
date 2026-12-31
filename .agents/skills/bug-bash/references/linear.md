# Linear publication and recovery

Only the coordinator uses the Linear connector. Follow the [issue tracker contract](../../../../docs/repository-issue-tracker-contract.md). The local helper prepares and checks files. It never contacts Linear. Skip this procedure for discovery only or a dry run.

## Identify the destination

Use `listteams` to resolve the active team at <https://linear.app/delinoio/team/AI>. Match the workspace and team key in the URL. Retrieve the team's `issueStates` with `retrieveentities` and select its `Triage` state. Verify both IDs before writing. If unavailable, keep the findings locally and report the blocker. Never fall back to Backlog, another team or a default state.

## File each new draft

Use the original run directory and one publisher. For a fresh run, [reconcile the complete run](#reconcile-the-complete-run) once before the first write to initialize the snapshot. Keep the resulting `$run/snapshot.jsonl` current with each verified response. On resume, interruption or an uncertain response, repeat the full reconciliation before writing again.

1. Inspect each `newDrafts` entry from `accept` immediately. Apply the same checks to recovered drafts. Check the English title, the seven required sections and the evidence. Exclude private paths, credentials, raw logs and unrelated data. Preserve the complete `<run directory name>/BB-<ordinal>` marker in Evidence on every attempt.
2. Check the snapshot and `$run/attempts.jsonl`. Skip matched markers. If a previous attempt is unresolved, follow the recovery procedure below. For each new or confirmed missing issue, log the marker and pending attempt before sending one `createissue` call with the resolved IDs.

```js
({ team: { id: teamId }, state: { id: triageId }, title: draft.title, description: draft.description })
```

3. Record the returned ID, key and marker immediately in the attempt log. When available, call `link_issue` for the issue. Track linkage failures separately. Never create another issue to repair a failed link.
4. Read the issue back by ID with `retrieveentities`. Verify the exact marker, team, title, URL and Triage state. Append the [snapshot row](#reconcile-the-complete-run) to the cumulative snapshot and run `reconcile` below. Confirm that `linear.csv` contains the mapping before moving on. Keep unrelated issues and optional fields untouched.

On throttling, respect the indicated delay. After a timeout, interruption or uncertain response, check the original call and reconcile the complete run. Retry only when the attempt has stopped and absence is confirmed. If uncertain, hold that marker and report it. Continue with independent confirmed items.

## Reconcile the complete run

1. Check for an active publisher or in-flight calls for this run. Let them settle before another write. Read the local attempt log, saved issue IDs and `linear.csv`.
2. With `listissues`, select the exact team, facet `all`, `includeSubTeams: false`, `archiveMode: "all"` and a description filter containing the run name. Page with `limit: 50` and `skip` until `page.hasMore` is false. Fetch full issues with `retrieveentities` in batches of at most ten as needed. Check known IDs directly if the listing lags. Never infer a match from position, sequential issue keys or title alone.
3. Match the complete marker in Evidence. Confirm the team, title, URL and current state. If this run mistakenly created an issue in Backlog, correct only that confirmed issue to Triage and read it back. Preserve deliberate human changes. Investigate ambiguous matches or unexpected states before proceeding.
4. Write a fresh `$run/snapshot.jsonl` with one JSON object per remote match and string fields `marker`, `key` (Linear identifier), `url`, `title` and `status` (state name). An empty file is valid only after a complete search with no matches. Run the following command and stop on any error.

```sh
node "$helper" reconcile "$run" "$run/snapshot.jsonl"
```

The helper compares the snapshot with all accepted findings, including during discovery. It checks the frozen drafts after `finish`, rejects duplicate or lost mappings, and writes `linear.csv` plus `unmatched.jsonl`. If the `accept` response was lost, the unmatched file recovers the draft. An unmatched marker alone does not prove a previous create failed. During recovery, check attempts and [file only confirmed omissions](#file-each-new-draft).

After `finish` and any recovery writes, read all pages again and reconcile a fresh snapshot. Each frozen marker must map to a distinct verified issue key in `Triage` for <https://linear.app/delinoio/team/AI>. No draft may remain unmatched. Report discrepancies and partial progress accurately. Include the verified index in the handoff.
