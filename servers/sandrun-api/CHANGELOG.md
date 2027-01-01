# @servers/sandrun-api

## 0.7.4

### Patch Changes

- 40a5f81: Keep a newly saved runner profile template when a reopened editor changes the guest OS. Ask the administrator to select a source before replacing the template.
- 9ebe616: Retire a busy GitHub runner and start sandbox cleanup when OwnSand confirms its reserved start exec is unavailable, while a job that already started keeps its request outcome.
- 5ce4e1d: Retry shared-directory membership cleanup when a dev session starts during the request, and return unavailable when the retries run out.
- fb6613d: Write the revoked personal API key audit events in one statement during membership cleanup and organization deletion, so the cleanup duration does not grow with the number of keys.
- 7299ac7: Remove a sent warm runner from open queue watches when a delegated session binds it and keeps its delegated request and session out of the watch events.
- f1b7a21: Log the step, error, organization ID and membership ID of a failed shared-directory sync.
- 582cc6c: List `RESUME_QUEUED` requests by their resume time in `ListRequests`, so visible queue order matches dispatcher order.

## 0.7.3

### Patch Changes

- f9a7650: Count acknowledged dev session upload bytes when a write ends with a caller context error.
- 0127e51: Report delegated device runner counts and show the SandRun Overview device direct runner counts from the live queue while keeping delegated runner counts.
- 1ccd985: End the lease acquisition callback context at the confirmed expiry deadline, so a scheduling delay cannot let acquisition work run past the expiry.

## 0.7.2

### Patch Changes

- a9b7fce: Queue GitHub Actions runners on OwnSand with their request priority and show live CPU, available memory and paused admission in `delino sandrun status`. Existing SandRun dev sessions and MCP clients remain supported during deprecation.

## 0.7.1

### Patch Changes

- 0e0dd20: Preserve a runner's direct or delegated visibility after request retention. Authorized callers can still read direct runners and administrators can delete them and their sandboxes.
- 6d6d278: Deduplicate validated state filters before binding them to list queries.

## 0.7.0

### Minor Changes

- 82a5c82: Remove organization creation, deletion, ownership transfer and membership management from OwnSand and SandRun. Use Delino Console to manage teams and invitations. Remove manual OwnSand link setup from SandRun scripts. SandRun uses the same organization without an OwnSand API key. The hosted APIs return `unimplemented` for retired RPCs.

### Patch Changes

- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.

## 0.6.0

### Minor Changes

- ff82e5e: SandRun no longer takes over OwnSand link removals without a lease. Before upgrading, drain instances and requests that predate removal leases. Use the previous release to finish any removals without a lease, then remove `RECLAIM_LEGACY_OWNSAND_REMOVALS` from the environment.
- 6567d43: Require Delino Accounts for hosted organization access, delegated work and applicable billing checks. Configure the Accounts endpoint and machine credentials before upgrading. Manage teams and grants in Console and remove manual SandRun to OwnSand link setup. Self-hosted Gateway remains independent.
- 21ebf72: Use `base_image` or `ownsand_template_id` in runner profile update masks. SandRun rejects the oneof name `source`.
- 0c212c1: SandRun accepts offset tokens only for lists of ended requests. Restart open or mixed lists with an empty token if a client has an old offset.

### Patch Changes

- 5ec6f70: OwnSand no longer accepts `UpdateDeviceLimits`. Use `ReplaceDeviceLimits` with explicit capacities, including zeros. In Go, use `DeviceService.ReplaceLimits`. In TypeScript, use `client.devices.replaceDeviceLimits`.

  Read `effective_vcpu_limit_count` and `allocation.vcpu_total_count` in device responses and CLI output. The server no longer fills the 32-bit fields. The console uses revisions to order limits and agent policy changes.

- 6538ec0: Map OwnSand device listing errors to SandRun capacity errors. A proxy authentication failure now reports that OwnSand is unavailable.
- f1bf2ce: Accept an optional UUID v7 when creating a SandRun dev session. Retries with the same owner, organization, profile and label return the existing session. SandCrew and SandFlow send stable IDs. The CLI and MCP tool accept caller-supplied IDs.

## 0.5.7

### Patch Changes

- 2682fe9: Bind the public HTTP listeners to IPv4 on Fly so traffic on the private IPv6 network cannot bypass Fly Proxy.
- e55ce2c: Log the failure kind for each failed Logto machine token request. For an HTTP rejection, include the status code. Keep credentials and raw upstream details out of the log.
- a739dcb: Recheck organization membership and integration permissions before linking, updating, or unlinking a GitHub installation. In shared mode, check the current Accounts product grant before the write. If a recheck denies the request, SandRun preserves the installation and its runners.
- 8fb7b8b: Lock and recheck the caller's membership before canceling a request or deleting a runner or dev session. If a membership change commits first, the write uses the new permissions.
- a1fd6e3: Move the runner creation code to its own file. The behavior does not change.
- 9e85fb3: Update the Sentry SDK to v0.50.1, which fixes a shutdown that could wait until its deadline and report an error although the queued error reports were already sent.

## 0.5.6

### Patch Changes

- e7850bf: Organization deletion no longer fails with an internal error when the database default isolation level is `REPEATABLE READ` and another change commits to the organization or a runner while the deletion waits for it.
- 5a0b8a6: Keep the surplus trim of a GitHub job completion when an instance from before migration 00020 writes it over a rename-cleanup-only check.
- 01fa9df: Rate-limit delegated calls per verified service client and acting user so one user cannot spend another user's budget.
- 1df2c53: Write the warnings of a failed or refused lease renewal during the shutdown drain in the background, so a blocked log sink cannot hold the lease worker past its shutdown deadline or delay the public HTTP drain.
- ea3a4c6: Keep the OwnSand link active when a dev session file transfer returns an authentication error.
- 50637a9: Charge 5 credits once per GitHub Actions job on a SandRun runner in a shared organization.
- 0b13455: Log `runner_program_exit_settled` when a program whose reserved start is still pending exits after its runner was deleted.
- b72cd1a: Reject configured endpoint URLs with an empty explicit port at startup. Remove the trailing colon or supply a numeric port before upgrading.
- f54d393: `SANDRUN_SECRET_KEYS` no longer accepts a key with a line break inside it. A deployed value that has such a line break now stops the server at startup, so remove the line break before you upgrade.
- 4557307: Export one OpenTelemetry server span for each HTTP request over OTLP/HTTP when
  `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set.

## 0.5.5

### Patch Changes

- f987dc9: Keep error-level log calls from panicking when `SENTRY_DSN` is set and the first error attribute is a value whose `Error` method panics, such as a nil pointer. The error report now uses the same text as standard output.

## 0.5.4

### Patch Changes

- 6576b6e: Use Delino Console as the default browser origin for OwnSand and SandRun. Remove the former app origins from both development launchers.

## 0.5.3

### Patch Changes

- 70a2c68: Keep the OwnSand link valid when an intermediary answers with an HTTP 401 that has a JSON body without a Connect error code. Before, SandRun took this response as a rejection of the API key and stopped dispatch until an admin set a new key.
- 21afe4c: Reword the top-up dispute, macOS guest limit and request requeue messages, and the guides that quote them.
- a53e54f: Fix grammar in the runner and workspace path error messages.
- 1190eb1: Use Accounts permissions for OwnSand in shared mode. SandRun uses devices in the same organization without an API key. Direct OwnSand access excludes SandRun sandboxes.
- 11d600a: Reword API errors about concurrent changes, duplicate runner profile names, GitHub callback values and workspace paths.
- 1d1efed: Require GitHub admin access to the organization to connect a SandRun GitHub App installation. A user who can only see the installation can no longer link it.
- 5bea8ab: Check live Delino product grants in shared directory mode. Bind sessions and personal keys to the current membership and record first use after runner configuration.
- 06a2edb: The servers now share the selection of the client address for rate limits.
- 7962eef: The servers now share the Connect code classification of their logs and metrics.
- bf17fac: The servers now share the log level name parser of the command-line programs.
  The accepted `LOG_LEVEL` values do not change.
- 0ddeaa6: The two servers now share the limit of their `api_key_prefix_rate_limited`
  warnings. The behavior does not change.
- f80c6e0: Move the idle runner removal to its own file. The behavior does not change.
- 0f428bf: Move the queue watch stream to its own file. The behavior does not change.
- a2d6618: Update `github.com/jackc/pgx/v5` to 5.14.0 (GHSA-w722-7wvf-5whx,
  GHSA-xj8m-whmx-jxhc, GHSA-6h54-xp68-7vc5).
- 0d95751: Update the container base image from Debian 12 to Debian 13.

## 0.5.2

### Patch Changes

- c2c44a1: Share the CORS handling of the OwnSand, SandCrew, SandFlow and SandRun APIs. The responses do not change.

## 0.5.1

### Patch Changes

- 27cf91b: Build with Go 1.26.12, which fixes GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in the standard library.
- c9cfd6d: Update `golang.org/x/net` to v0.64.0 (GO-2026-7051, GO-2026-7052).

## 0.5.0

### Minor Changes

- 633a42e: Retire vendor-initiated agent sessions. Before upgrading, drain external sessions and remove their profiles and integrations using the previous release. SandCrew continues to use dev sessions and GitHub Actions continues to use self-hosted runners.

### Patch Changes

- a6225e5: Deploy Accounts, Gateway Cloud, SandRun and SandCrew on Fly.io in Ashburn while keeping OwnSand and its relay on the existing server. Preserve existing public API domains.
- 18ca7a3: Release the instance lease inside the shared shutdown deadline. Before, a database delete that waited could extend the lease worker shutdown, and delay the HTTP drain, by up to five seconds.

## 0.4.1

### Patch Changes

- 8bd4d9a: Restart a failed Claude Code orchestrator while the log output is blocked. The restart no longer waits for its log records or for spawn hooks that are still running.
- 0ad9d2e: Stop the reconciliation of a vendor admission at once when the watch stream that started it has already ended. Before, a database probe or a vendor release could still run.
- 0106b1f: Keep Cursor API requests on the configured origin. A redirect to another origin now fails the call.
- fc8e972: Keep the waiting work of a runner profile when its deletion is denied. Before, a deletion that the final membership check denied could already have deleted a waiting runner and failed its request.
- 2ce6ebe: Do not send a Devin operator message twice when two SandRun instances release the same ended session claim at the same time.
- 1f6e3a1: Check the caller's membership again when SandRun sets or removes an OwnSand link. Before, a member who was removed or demoted while the call ran could still change the link.
- 1f705d8: Log a daily job failure that happens during a shutdown, also when the job joins it with the shutdown's cancellation. Before, the service did not log that failure.
- 6fdd026: Keep a canceled Cursor or Devin request declined after the service clock moves backward.
- 46f9510: Store an uncertain Devin operator message when the caller cancels a message call that may have reached Devin, so that a retried release does not send it again.
- b159a05: Do not send a Devin operator message twice when SandRun cannot record an attempt whose delivery is uncertain and then retries the session release.
- b7856ca: Keep a runner removal pending when the GitHub runner listing returns fewer runners than it reports.
- 729539f: Confirm an invitation acceptance whose database commit reply was lost, and refresh the organization list in the console after a failed acceptance.
- 107c9ed: Record an invitation revocation only at a time when the invitation is still pending. A revocation that reaches the expiry time now fails and changes nothing.
- f99a612: Do not let a blocked lease acquisition log delay the lease release at shutdown or the lease expiry.
- 9aba988: Bound the shutdown when the log sink blocks on the lease component drain timeout warning.
- 18e1a48: Start no background task after a shutdown starts. Before, a shutdown at the moment the service acquired its lease could still start request dispatch and daily jobs.
- bc26d8e: Reject GitHub installation links that report no account ID, and keep runner removal unconfirmed for a stored link without one.
- f627de2: Reject an extension route that would take over `HEAD /healthz` for every host. The built-in readiness handler always answers this request.
- 06ee8d5: Name GetSnapshot, not ListTemplates, in the OwnSand call warning when the backing snapshot lookup of a template fails.
- fb6f354: Do not start the first lease acquisition when a termination signal canceled the startup after the lease worker was admitted.

## 0.4.0

### Minor Changes

- 41d6959: Create `DEV_SESSION` runner profiles without a maximum lifetime. Leave the maximum TTL empty in the console, or omit `--max-ttl` or pass `--max-ttl none` in the CLI. The dev sessions of such a profile continue until they are deleted or their idle TTL ends, and the idle TTL is at most 7 days. `ListDevSessionProfiles` then reports no `max_ttl`. `GITHUB_JOB` and `AGENT_SESSION` profiles still require a maximum TTL.
- 41d6959: Pause and resume a dev session. The session owner calls `PauseDevSession` and `ResumeDevSession`, runs `sandrun session pause` and `sandrun session resume`, or uses the console. A paused session keeps its files and its running commands, and a resume waits in the queue for free capacity on the device that holds the session. When the maximum queue wait of the resume ends, the session is paused again. `GetDevSession` and `ListDevSessions` report `paused_at`, `resume_queued_at` and the state of the device. Paused sessions count toward the per-user dev session limit. A session whose saved state a device cannot restore ends with `RESTORE_FAILED`.

### Patch Changes

- 2e167db: Return the one-time secret of a SandRun invitation when PostgreSQL committed `CreateInvitation` but the commit reply was lost. A transaction that PostgreSQL reports as aborted returns a retryable error. An unresolved outcome returns an error without the secret.
- 7f51069: Document the Go boolean spellings that `RUN_MIGRATIONS` and the other boolean settings accept, and list them in the configuration error.
- 64e378f: Bound the wait of the development launcher for a phase process group that stays live after `SIGKILL`. The launcher now fails with status 1 and a `sandrun_api_dev_group_still_live` record, keeps the build directory and starts no further phase.
- 4cee82b: Keep the GitHub installation link when a runner removal fails with a `422` that GitHub's busy flag does not confirm. Unlink now returns `unavailable` for such a failure and skips an idle runner only when GitHub reports it busy.
- 6826a7a: Stop SandRun from sending a Devin operator message a second time when Devin confirmed it, the write that stores the confirmation failed and the release is retried.
- 2e19428: Give every due GitHub surplus check an attempt when more checks stay unsettled than the lease holder remembers. Checks that fell off that memory no longer outrank a later due check that no pass has attempted.
- 2a984f0: Return the created personal API key and its secret from `CreateApiKey` when the database commit reply is lost but PostgreSQL reports the transaction as committed. An aborted transaction returns `unavailable`, and an unknown outcome returns `internal` without a secret.

## 0.3.0

### Minor Changes

- 01d5dd4: Allow services with the Logto `sandrun:act-for-user` scope to call dev session RPCs and read organizations for the user in `Delino-Acting-User`. Audit events identify the calling service in `actor_client_id`.

### Patch Changes

- 695e302: Read the stored API key last-use time in a separate statement when another instance's overlapping write made the update skip, so the next write is due one minute after the stored write.
- cb5602d: Write the `lease_lost` log of a lease release in the background after the component drain, so a blocked log sink cannot stall the lease worker shutdown or delay the public HTTP drain.
- ae1f0b5: Mark a GitHub runner busy when its job start event arrives after the request ended, so the runner does not count as idle capacity for other queued jobs.
- d69c8db: Stop telling the caller that a runner profile template is missing when OwnSand reports a `not_found` that does not prove absence. Profile create and update now return `internal` for that case and keep `invalid_argument` for a confirmed absence or a guest OS mismatch.

## 0.2.2

### Patch Changes

- 8273586: Stop an overdue queued request from blocking warm runner creation or holding a warm runner reclamation while the expiry loop checks its source. The warm reservation recheck and the reclamation demand check now skip requests at or past their queue deadline, as the dispatcher pass already does.
- f8aa85e: Return the caller's own cancellation or deadline status when its context ends during a shared Logto signing-key lookup, even when the shared fetch has already failed, so the request no longer logs a false `auth_rejected` record.
- 1e476fb: Report the explicit Connect code in the RPC log, the OwnSand call log and the `sandrun_ownsand_calls` metric when the cause of the error wraps a context error. Before, an `unavailable` error that wrapped a context deadline was recorded as `deadline_exceeded`, which did not match the status that the client received.
- de81cb1: Reapply the mask of `UpdateRunnerProfile` to the current profile when a concurrent update changed the profile after the API read it and the mask failed validation on the earlier read. The API no longer returns `invalid_argument` for a mask that is valid on the current profile. A mask that the current profile still rejects keeps `invalid_argument`, and the three-attempt limit with `failed_precondition` is unchanged.
- 19337f1: Count the lifetime of a Claude Code work order from the start of the spawn-runner hook, not from the insert of the request. A work order whose lease ended while the request waited in the hook or in admission now ends with `EXPIRED` and `MAX_QUEUE_WAIT` before any runner receives it. The hook now sends the time that it ran as `hook_elapsed_ms`.

## 0.2.1

### Patch Changes

- be2c123: Use the processing time when a GitHub job update has a `started_at` value that is not a string, instead of rejecting the delivery.
- 96d246c: Ignore only ASCII white space around `SANDRUN_SECRET_KEYS` entries, as the configuration contract requires. An entry padded with other white space, such as U+00A0, is now invalid.
- d464a05: Answer an OpenAI Codex webhook delivery that has a timestamp and a signature but no `webhook-id` with HTTP 400 and the `invalid_payload` result, as the contract requires, and no longer with HTTP 401 and `invalid_signature`.
- 5387dd9: Bound closing the GitHub surplus check session so a blocked connection cannot stall the worker.
- 248cfea: A Devin claim release no longer follows a redirect that changes its POST into a GET, so SandRun keeps the claim held and retries the release.
- dff4a46: A metrics collection no longer publishes the work gauges of a lease that ends or changes while the collection reads its sample.
- 6deec62: Evict the cached OwnSand client when the reply to the `COMMIT` of an API key replacement is lost, so the instance does not keep a client of the previous key.
- 27088ac: Wait for a still pending unlink `COMMIT` before reconciling the OwnSand client cache after a lost reply, so the instance does not keep the client of a removed link.
- 000aa68: Group HTTP server error reports from scoped IPv6 clients (for example `[fe80::1%eth0]:51234`) into one issue by replacing the address and port with `<addr>` in the grouping key.
- 607c722: Record a GitHub runner removal that GitHub confirmed even when the unlink request is canceled or times out, so SandRun replaces the runner's capacity without another unlink.
- 0106365: Keep every log attribute in error reports, with the value that the log shows. Attributes whose names contain a dot no longer overwrite grouped attributes (the report key now writes such a dot as `\.` and a backslash as `\\`), durations, times, lists and objects keep their JSON form, and a value such as NaN no longer removes all attributes from the report.
- e3f6518: Keep a GitHub runner pending under its reserved exec ID when OwnSand acknowledges the program start without a start time.
- 4a02f2b: Report a plain HTTP 401 from an intermediary during OwnSand link validation as OwnSand being unavailable, instead of saying that OwnSand rejected the API key.
- 0643dac: Check the Cursor worker binding before releasing an ended claim, so that a retried release does not end a later assignment of the same request.
- fb7ce9e: Apply the cold runner startup deadline only to a `CREATING` runner and a bound `WARM` runner, so a temporary `UNREACHABLE` status after the creation deadline no longer fails a `PREPARING` runner.
- 2ef8707: Keep every request reachable when a request ends while you load more of a list that has open and ended requests.
- e26b86f: Keep server telemetry shutdown bounded when standard output stops taking data. A failed shutdown now waits for its `telemetry_shutdown_failed` record only until the shutdown deadline, plus at most 100 milliseconds, instead of waiting for as long as the write is blocked.
- d21c6bc: Keep GitHub runner cleanup pending when a `403` body is too long to classify.
- 6a5268f: Fix a database deadlock that could return `internal` when an owner or admin created a dev session while they updated or deleted its runner profile.
- 5585573: Log failed claim lookups and integration reads of the agent `STARTING` request check.
- 10c2f41: Added an optional wait timer factory to the runner driver, wired through the layer options, so that integration tests can observe and deliver the driver wait timers. The default factory still uses `time.NewTimer`, so the sandbox poll interval, the runner wake and the cancellation behavior do not change.
- 89cd15a: Keep the requested read offset in the OwnSand test fake when it rejects a file read before the sandbox runs, so a resumed read no longer sees the offset rewind to zero.
- d76c844: Return `deadline_exceeded` or `canceled` from `GetCapacity` when the caller's own deadline expires or the caller cancels during the OwnSand device lookup, instead of reporting OwnSand as unavailable.
- 13f2071: Record an error report delivery that ends with any non-2xx response, and give a
  delivery that gets no response the `transport` error class.
- 4dbf053: Name an invalid `SANDRUN_SECRET_KEYS` entry only by its position, so startup errors and logs contain no part of the entry.
- 8729b5f: Reject invitation and personal API key text that contains line breaks before the database lookup.
- 73a9fdb: Make the OwnSand test fake return `not_found` for a sandbox create request whose explicit organization differs from the client organization, as the OwnSand API does.
- c3ca470: Stop at startup when `OTEL_RESOURCE_ATTRIBUTES` has an empty attribute key or a value that is not valid UTF-8 after percent decoding. Before, the server started and silently lost the entry or the resource metadata series.
- d21c6bc: Request no GitHub webhook redelivery from a scan in which a delivery page is `null`.
- 05610d7: Reject a configured browser origin that has an IPv6 address without brackets (for example `https://2001:db8::1:8443`), even with `GODEBUG=urlstrictcolons=0`, instead of reading the last group as a port. Write the address in brackets.
- 70fb6b4: Answer `ListRequests` with `invalid_argument` when a `q1:` or `m1:` page token carries a priority that is not a defined request priority, such as `0` or `32767`. The server previously accepted any 16-bit value and could return an empty page while queued requests remained.
- 9110dce: Ignore GitHub jobs whose `sandrun-<profile name>` or `self-hosted` label has surrounding whitespace, instead of trimming the label and creating a runner request.
- 100c48b: Release the Cursor claim of a completed request whose start no status poll observed, instead of reporting it as failed.
- 2b398ce: The Codex bootstrap now reports a guest without `sha256sum` or `shasum` as a missing prerequisite instead of a Node.js archive checksum mismatch.
- 6be68cb: Cap the workspace path of a macOS dev session profile at 959 UTF-8 bytes on create and update, so the sync files next to the workspace fit the 1,024-byte pathname limit of the macOS guest. The console form and mock report the same limit. Linux and Windows keep 1,024 bytes, and an administrator can replace a saved over-limit macOS path in one update.
- 1d30927: Resolve a Windows path that starts with `\??\` and has no rooted drive against the dev session workspace for file reads, file writes and command working directories.
- 24a69db: Return no deadline error when server telemetry shuts down again after the error
  reports were sent. A repeated or overlapping shutdown with time left no longer
  writes a `telemetry_shutdown_failed` record with the `deadline_exceeded` class
  for them.
- ce138f8: Return the stored `create_time` and `update_time` from `CreateRunnerProfile` and `UpdateRunnerProfile`, so the responses equal what `GetRunnerProfile` and `ListRunnerProfiles` return.
- 3860cac: Run dispatcher passes of different organizations concurrently, so that a slow queued claim check of one organization does not delay dispatch for the others.
- 4142e65: Reject a recovered OwnSand sandbox whose network mode, idle lifetime or maximum lifetime differs from the stored runner create request, so recovery stays unresolved instead of binding the runner to it.
- ce655c6: A successful sandbox creation reply without a sandbox ID is now logged as a missing ID, not as a runner storage failure. The runner stays pending and SandRun replays the original create request.
- 9b7e6c2: A deleted runner no longer blocks a rollback to an image without start reservations: completed deletion clears its program start marks, and the rollback check ignores the marks of ended runners without pending sandbox cleanup.
- 913f795: Keep acting on the open agent request after the server clock steps backwards: a pending Cursor or Devin entry renews the open claim instead of queueing a second request, a lost claim settles the open request, and an OpenAI Codex session failure ends the open request and retires its runner.
- c32c62a: Give every organization with overdue queued requests a queue expiry round: free slots now go to the organizations that have waited the longest, so eight continuously busy organizations no longer keep a ninth one out.
- d3f9773: Keep the usable GitHub runner when the surplus check finds an idle runner whose registration was removed before its runner ID was stored.
- a3c62bb: Keep the only eligible warm GitHub runner when a job queues during a warm reclaim. An idle runner registered in a former runner group or with a former profile label no longer counts as spare capacity.
- 0192d16: Defer warm runner reclamation for the dispatcher pass when a profile priority cannot be read, so that a temporary read error no longer makes SandRun delete a higher priority warm runner first.
- 695e1ab: Send the final exec event and the file read end message before logging the completion, so a stalled log write no longer loses a known result when the stream rotates and OwnSand stops retaining it.
- 64e1baa: Skip a matching Devin outpost row that has no ID and keep reading outpost pages, so an incomplete row no longer stops SandRun from watching the outpost.
- 9244fba: Do not start a Claude Code orchestrator when its watcher stops during local setup.
- 665942a: Stop error reports when server telemetry shuts down. A shutdown that reaches its deadline or is canceled now cancels the report request in flight and sends no other report, and loggers that the server created earlier no longer submit reports after the shutdown starts.
- 9cae566: Stop `WatchQueue` from sending `snapshot_complete` or any other event after the stream context is canceled. A ready initial read result can win the select over cancellation, so the send boundary now returns the context error. Rotation still ends the stream with an OK status.
- ef726c3: `WatchQueue` no longer starts an event write at or after the stream rotation cutoff when the deadline timer has not fired yet.
- 7be5e64: Stop continuous profiling once when server telemetry shuts down more than one time. A repeated shutdown no longer waits for its whole deadline on the stopped profiler or leaves a goroutine behind, and overlapping shutdown calls no longer crash the server.
- 3642186: Reserve the runner program exec ID for Claude Code and OpenAI Codex runners, so a paused attach that only admits the exec no longer marks the runner ready before the guest starts the program. Apply database migration `00032_claude_codex_program_start.sql` after the old lease workers stop.

## 0.2.0

### Minor Changes

- 3eb51c1: Push continuous CPU and heap profiles to Grafana Pyroscope when `PYROSCOPE_SERVER_ADDRESS` is set. An empty `PYROSCOPE_SERVER_ADDRESS` keeps profiling off. `PYROSCOPE_CF_ACCESS_CLIENT_ID` and `PYROSCOPE_CF_ACCESS_CLIENT_SECRET` set the optional Cloudflare Access service token that the uploads send, and `server_started` records `continuous_profiling`.

### Patch Changes

- 50240d6: Return the context error from the shared retry backoff sleep when the context has already ended, including for zero and short delays.
- 15c972c: Complete shutdown within the configured drain deadline when lease-loss cleanup is still running, and keep in-process lease reacquisition from overlapping unfinished cleanup.
- b371f98: Cancel a pending public or metrics listener bind when a stop signal arrives, so SandRun exits promptly instead of waiting for hostname resolution, and keep reporting listener failures that are not the cancellation.
- c9954aa: Close the PostgreSQL session of the migration lock connection when the advisory unlock fails, so a pooled session never goes back to the pool while it holds the lock.
- 2eb03c0: Redact the whitespace-trimmed form of the API key in SDK errors, as well as the form the caller gave, because Go's HTTP/1.1 transport trims whitespace at the end of a header value that a server or proxy may echo.
- 2eb03c0: Keep exponential backoff delays positive when `Max` is omitted or not positive. A nonpositive `Max` now means no cap, so each step doubles with jitter and saturates at the largest duration instead of alternating with zero.
- df4adf2: Log a daily job failure that is not a cancellation error once, even when it coincides with a shutdown, and keep job errors that are the cancellation itself silent.
- f834cfb: Log a classification and the HTTP status instead of the error text when a Logto JWKS fetch fails, so the record no longer contains the configured URL, its query values or the key set file path.
- 2eb03c0: Check an elapsed caller deadline before a peer request sends its first data channel message. The request now returns `context.DeadlineExceeded` without writing a torn frame or retiring the session.
- 2eb03c0: End the sandbox lookup of a peer exec when the handle closes. A reply that arrives after `Close` is discarded and the exec returns the handle-closed error.
- 2eb03c0: End relay exec recovery at the recovery cutoff when a stream that the agent did not accept ends cleanly, with a data path error that wraps the last failure. A peer-served attempt now resets the capacity-rejection window, and bytes that arrive after the idle deadline are dropped.
- 2eb03c0: End an operation with a data path error that wraps the last failure when the recovery window ends on a local relay timeout and the caller context is still live, instead of a bare Connect error.
- 2eb03c0: End the peer setup deadline wait with the handle-closed error as soon as the sandbox handle closes, instead of waiting for the caller deadline.
- 2eb03c0: Keep the create sandbox request stable across retries of one idempotency key. The request now owns copies of the labels and the host OS and architecture values, so a caller that changes them after the first attempt no longer makes the control plane reject the retry.
- 2eb03c0: Log a relay exec, attach or file read stream that ends at its terminal event once, with the RPC name and duration, instead of logging only streams that end with an error or EOF.
- 2eb03c0: Keep the first failure of a relay file read when an unaccepted continuation ends cleanly at the recovery cutoff. The read now ends with the recovery deadline error that wraps that failure instead of `errNotAccepted`.
- 2eb03c0: Read the failure error of a peer stream only after its failed signal closes. This fixes a data race and a stale nil that could trigger recovery for a stream that had already recorded an invalid frame.
- 2eb03c0: Reset the count of consecutive failed peer sessions of an exec when it handles a paused event, so failures before a pause and after the resume no longer add up to a data path error.
- 30dc54c: Return permission_denied for a guest file system permission denial during a dev session file transfer instead of reporting a rejected OwnSand API key.
- 4e00a61: Confirm a member removal or leave whose COMMIT reply was lost by its own audit event, so a committed removal returns success and runs the membership end clean-up.
- 0905201: Reject an empty bracketed host such as `[]:80` in `ADDR`, `STUN_ADDR` and `METRICS_ADDR` at startup, because it silently bound all interfaces like `:80`.
- b892480: Reject an internationalized hostname in its Unicode spelling in browser origin settings at startup and ask for the Punycode spelling, because a browser sends the Punycode form in the `Origin` header and a Unicode origin never matched it.
- 4e00a61: Return the owner self-leave error when a concurrent ownership transfer makes the leaving member the owner before the locked membership check.
- 1d76e9a: Keep the profile name, guest OS and workspace path of a dev session that was canceled while queued after its runner profile is deleted. `CreateDevSession` now stores them on the request, and migration `00029_dev_session_profile_snapshot.sql` fills them for existing dev sessions whose profile still exists.
- 0f2d5a8: Record the last use of a personal API key one minute after the stored write when another instance already wrote it less than a minute earlier. An instance no longer waits a full minute after its own skipped update, so the stored time no longer lags behind continuous use.
- a2285d3: Cancel the host lookups and dials of the database pool that have not returned a socket when the pool closes, so a stalled initial preconnect no longer delays shutdown until the connect timeout.
- ca655d4: Check the unsupported Windows guest OS before any other runner profile field or integration check on create and update, so a Windows profile always gets the guest OS guidance.
- 9b0d584: Confirm a GitHub runner removal under the current organization login, resolved by installation ID, and with an authenticated organization listing before the removal marker advances, so a renamed organization no longer looks like a removed registration.
- 7a895c5: Let `SetOwnSandLink` create a link only when none exists with `create_only`, so a stale first-link form cannot replace the key of a competing link, and mark a blocked replacement of a link that SandRun is removing with a typed `OwnSandLinkRemovalInProgress` detail.
- d550dcc: Reset the shell's command hash before the Cursor installer script probes the newly installed `agent` launcher, so that a broken launcher that is later on `PATH` no longer hides the new one.
- ad64eff: Keep the Claude agent exit signal and restart backoff independent of a stalled output sink so a blocked log write can no longer delay shutdown.
- bb941dd: Discard a work gauge sample whose query finishes after its own deadline and keep the last complete counts, instead of publishing the stale sample.
- c444949: Keep the finished-write cache at its 4096-record limit immediately after each insertion instead of holding one extra record until the next lookup.
- 9b0d584: Stop the surplus check from counting an idle runner whose GitHub registration is already removed as spare capacity, so it can no longer remove the only usable runner of a pool.
- 345b37c: Leave out runners with a removed GitHub registration and the reclaim candidate itself when the warm reclaim recount decides whether queued demand needs the candidate.
- 6b042ce: Recheck the relay cutoff after the file read completion log so a read whose log returns after the cutoff closes with OK and no end message, and the client resumes with the same read ID.
- 1e04f08: Start no components when the lease worker is canceled while the lease acquisition is logged, and end the context of the lease acquisition callback with the worker, so a shutting-down instance no longer starts components that nothing stops.
- 1ad27a9: Run the queue expiry of each organization in its own bounded goroutine and keep dispatcher passes from waiting for it, so a stalled Devin status check before an expiry no longer delays the dispatch or expiry of other organizations.
- c16808a: Keep surplus checks that another worker holds or that cannot be acknowledged from filling every batch, so later due pools are checked.
- b127216: Expire overdue queued requests in a dispatcher loop of its own, so one organization's long sandbox creates no longer delay the queue expiry of other organizations beyond the 15-second pass interval.
- 318a4d8: Keep a warm runner when the only queued request is canceled while a sandbox create is rejected for capacity.
- a0d7fe9: Log the debug event `runner_program_exit_settled` after the exit transaction of a runner program commits, including when the runner already left its active states.
- 43f6482: Prevent a failed runner start from deadlocking with runner profile deletion. The settlement of a failed exec or a rejected cold sandbox creation now locks the runner profile before the runner and request, in the order that profile deletion uses.
- ec33e01: Return a settings revision with every organization and advance it when an organization setting changes, so a client can tell which of several settings responses is newest.
- 91d5ed5: Follow GitHub webhook delivery next-page links whose cursor contains a comma.
- aa98e9e: Keep the built-in `GET /healthz` readiness route for every host. App construction now fails with an error that names the pattern when an extension route, such as `GET example.com/healthz` or `example.com/`, would take precedence over the readiness route for a host. Unrelated host-qualified routes still register.
- cff4e1b: Keep the error chain of a vendor event stream callback error that wraps a `*url.Error`, and redact URLs only from connection and response-body errors.
- 93b9e62: Start the organization deletion intent transaction at read committed, so a database or role default of repeatable read no longer makes an overlapping deletion fail with a serialization error instead of the failed-precondition result.
- 1ad27a9: Read the GitHub job details of each queue watch batch in the same snapshot as its requests, so an organization deletion that commits during a batch no longer sends a request without its job details.
- d5c25fc: Treat a GitHub webhook delivery whose COMMIT reply was lost but that PostgreSQL committed as processed, so SandRun answers 204 and runs its follow-up work once.
- 788c8db: Stop startup when the hostname of `LOGTO_ISSUER` or `LOGTO_JWKS_URL` contains Unicode whitespace, including percent-encoded whitespace. Correct a malformed hostname before upgrading.
- 91d5ed5: Report an incomplete GitHub installation or runner-group list at the page limit as unavailable instead of a successful partial list.
- b902cab: Return the created organization when PostgreSQL confirms the commit of CreateOrganization even if the recovery lookup finds no rows, and ask the caller to retry only when PostgreSQL confirms that the transaction aborted.
- e7e6f08: Resume the vendor watchers of an organization after an organization deletion attempt with an unconfirmed final outcome ends without a commit. The hold of that attempt is released once a fresh read shows the organization gone or its deletion intent cleared or taken by another attempt; a failed read or a newer attempt's hold keeps the watchers stopped.
- 9b0d584: Commit the removal marker of a first JIT attempt whose runner ID could not be written once GitHub confirms the compensating removal, so the GitHub label is no longer reserved until the runner row is purged.
- fdf73a5: Admit a newer Cursor pending request observation that arrives while an older observation of the same request is being admitted, instead of dropping it until the request is listed again.
- 69c4f51: Return the stored microsecond member join time from `AcceptInvitation`, so it matches `ListMembers` and `UpdateMemberRole`.
- 0e48664: Run the claim poller's admission recovery in its own tracked round, with at most one round in flight, so a slow vendor lookup of a pending admission no longer delays the startup checks of unrelated agent requests.
- 9b0d584: Make warm reclaim decide again under the profile and pool locks and keep the pool lock through its bounded GitHub removal call, so a job that queues after the first demand check cannot lose its runner, and finish deleting a runner whose removal GitHub already confirmed.
- 678fe17: Skip starting a lease component when the lease is lost or draining while its startup log record is blocked.
- e33e9ec: Stop a Devin release retry from sending the operator message again after an uncertain reply to the first message.
- 2e0e51a: Confirm a lost `TransferOwnership` COMMIT reply by the audit event of the attempt, so a committed transfer returns success.
- d21625f: Wait for an in-flight final organization deletion transaction to settle before the recovery read classifies its outcome. A deletion that was still committing is no longer treated as a rollback, so its abort steps no longer run. A recovery read that times out stays unconfirmed and runs no abort steps.
- b032dee: Count the GitHub App webhook secret minimum length in characters instead of UTF-8 bytes.
- 8b89aaa: Bound the inline cleanup of an earlier pending Devin admission by the watch stream's rotation deadline, so a slow transaction status lookup or vendor release no longer delays the next queue list. The poller settles the unfinished marker.
- 1cf245f: Bound the exporter cleanup after a failed telemetry initialization to the shutdown timeout, so a metrics collector that does not answer no longer delays the startup error.
- 1cf245f: Let each concurrent telemetry shutdown call return at its own deadline instead of waiting for the export of another call.
- 1cf245f: Keep the global OpenTelemetry error handler as it was when telemetry initialization fails, so later SDK errors no longer go to the writer of the failed attempt.
- 63abaa7: Fall back to the generic OTLP endpoint when the logs endpoint override has an explicit port outside 1-65535.
- 1cf245f: Stop the error report client when its shutdown flush times out or is canceled, so the SDK releases its workers, and return when the shutdown deadline passes.

## 0.1.0

### Minor Changes

- b5de67b: Add the optional `DIRECT_DATABASE_URL` setting. When it is set, startup migrations and the dedicated connections for organization deletion, GitHub surplus checks and GitHub unlink retirement connect to it, and `DATABASE_URL` can point to a transaction pooler such as PgBouncer. The `ownsand-rollback` command reads it too. Startup rejects a PlanetScale PgBouncer endpoint in `DIRECT_DATABASE_URL`, and in `DATABASE_URL` only when `DIRECT_DATABASE_URL` is unset. Without `DIRECT_DATABASE_URL`, the server uses `DATABASE_URL` for everything, as before. The deployment rollback guard also compares `DIRECT_DATABASE_URL` between the SandRun containers.
- 3f4a823: Send each log record at error level or above to GlitchTip as an error report when `SENTRY_DSN` is set. An empty `SENTRY_DSN` keeps error reports off. `SENTRY_ENVIRONMENT` and `SENTRY_RELEASE` name the environment and release of the reports, and `server_started` records `error_reports`.

### Patch Changes

- b511ced: Abort stalled initial database pool connections when the database closes, so shutdown and `ownsand-rollback` return promptly.
- e1cbf9e: Exit successfully when a stop cancels automatic database migration after the migration transaction was already rolled back. The service no longer reports this shutdown as a startup failure.
- e8dcde6: Decide from the locked installation state whether a GitHub `workflow_job` delivery is admitted. A queued job that arrives while a verified unsuspend commits now creates its request instead of being ignored.
- a002ae8: Apply the create recovery RPC budget to each OwnSand sandbox list page so a long listing no longer fails on one shared deadline.
- 38f8b28: Bind OwnSand key replacement to the link selected when the form opens. If the link changes, ask the admin to reopen the form.
- 293ff22: Bind OwnSand unlink confirmation to the selected link. Deploy the API before the console.
- 31a0968: Label the image as supporting Cursor start reservations and reject a VPS rollback to an image without that label before it starts, so a lease handoff cannot start a second program for the same claim.
- 637c484: Bound the output drain after the Claude Code orchestrator exits so inherited output pipes cannot block watcher shutdown or restart.
- aa9cb3d: Bound terminal Claude runner startup updates so a blocked request row cannot hold up lease shutdown indefinitely.
- 4df04a8: Bound the handling of a Devin watch event by the scheduled watch rotation. A slow admission no longer delays the next list, and the next list or the queued-claim reconciliation resolves the canceled admission.
- 6e4a9a0: Bound the release of the startup migration advisory lock to 10 seconds, so a stalled database connection no longer blocks startup shutdown. A failed release discards the connection, which frees the lock.
- 14d061c: Stop claim release when the dispatcher loses its lease. Keep expired requests and retry unsettled claims on the lease holder.
- c25e81d: Limit each SandRun API instance to four concurrent organization deletion sessions. If all sessions are in use, owners can retry later.
- 7828eb0: End each OwnSand sandbox status read of an active runner after 15 seconds. An unresponsive OwnSand no longer blocks the driver from reloading its runner or processing a deletion while it holds the lease.
- ecc1ff8: Cancel a pending OwnSand status lookup at the runner startup deadline so SandRun can fail the runner, clean up the sandbox and retry the request.
- 249b270: Apply the sandbox deletion timeout when deleting a runner profile, removing an OwnSand link, or deleting an organization. A timed-out deletion keeps its runner, teardown target, and OwnSand credential available for retry.
- 0c671b2: Ignore vendor retry delays that exceed the supported duration range in JSON requests and event-stream handshakes.
- f4c84c8: End an organization's dispatch pass when a template lookup reaches its timeout, so stalled templates delay the next organization by at most one budget.
- be6e43e: Bound the surplus-check acknowledgment statement so a locked row no longer stalls the check pass.
- c105270: Limit each Cursor and Devin watch event to 1 MiB of data and reconnect if an event exceeds the limit.
- bf36834: Build Go binaries with Go 1.26.11 to include the latest Go 1.26 standard library security fixes.
- aa1826a: Cancel the lease components before the `lease_lost` log record, so a blocked log sink cannot keep them running after the lease is lost.
- c48a2fa: Cap open dev session file writes at 64 per sandbox on each SandRun API instance.
- 20338cb: Check the exact worker binding before retrying an unconfirmed agent claim release, so a retry cannot release a later assignment of the same vendor entry.
- 7158b99: Check the GitHub Actions runner launcher and listener before reusing a cached installation. Reinstall when either path is a directory or either Unix file lacks execute permission.
- 69b023d: Treat a failing `claude --version` as an unusable Claude Code in the guest install script, even when it prints a supported version.
- b7f2444: Report failed Cursor installer downloads on Linux and macOS before running the installer.
- 27419a1: Check STARTING agent session requests on every poll interval while a vendor release of an ended claim is slow. The claim poller now runs the release of ended claims next to the startup check.
- 4d8a64a: Clear the deletion intent of a cancelled organization deletion through its own session, so a busy connection pool no longer leaves the intent in place.
- 7551ed8: Confirm the outcome of the final organization deletion transaction on a new session when its COMMIT reply is lost. A committed deletion now runs the after-commit steps and returns success, and an unconfirmed outcome no longer runs the abort steps.
- c29c655: Show the billing banner of blocked and suspended organizations to every member, the linked billing account, balance and this month's usage to owners and admins, and let the owner link and unlink a billing account from the organization settings. The OwnSand CLI shows billing, the SDK stops retrying billing errors, and the sandrun API ships with them.
- 5c36b85: Continue checking Cursor workers in the same poll when an earlier status batch fails.
- 8c64943: Count an alternate OwnSand client template lookup in `sandrun_ownsand_calls_total` as one `ListTemplates` call with its result code.
- 2542420: Stop a waiting GitHub runner that registered under the former profile label from covering queued jobs after a profile rename, so the dispatcher starts a runner with the current label even while the removal of the old runner is pending or refused.
- 112865f: Count each OwnSand device listing page in the SandRun RPC metrics.
- 4135758: Store the newest observed Cursor demand marker when a newer observation of a queued request ID arrives before its admission.
- 1a387f0: Recover pending Cursor runner starts after a lease handoff. Confirm sandbox retirement before retrying a claim whose original exec is unavailable.
- b401f0d: Keep Cursor pending-request relists on schedule while a claim is in progress.
- 9d97f3c: Decode vendor event stream lines as WHATWG UTF-8, so event names, IDs and data are always valid UTF-8, and count the decoded bytes against the event payload limit.
- 231c953: Keep the sandbox and the job of a GitHub runner whose registration GitHub refuses to remove during a start retry because the runner took a job. The retry no longer fails the start, deletes the sandbox or sends a second runner program, and the delayed `in_progress` and `completed` events settle the existing runner. Cleanup after a failed start keeps the sandbox of a busy runner until the registration disappears or the give-up time passes.
- 7d37098: Defer a GitHub runner start retry quietly when a webhook already bound the runner to its job, instead of logging a start failure.
- ec4b62e: Create a sandbox for a missing runner profile template only when OwnSand confirms the absence. A not_found that OwnSand did not send now defers the request to a later pass.
- a3bf2c4: Wait for the sandbox poll interval or a runner wake when a write to enter PREPARING or WARM fails.
- 6b265c5: Wait for the sandbox poll interval between runner retries when OwnSand creates a sandbox but SandRun cannot store its ID.
- e2c2c74: Wait one poll interval before retrying after a rejected start-timeout write.
- bb77df7: Delete the sandbox of a runner whose bound request retention already purged when OwnSand unlink, organization deletion or another runner deletion runs. Teardown no longer mistakes the missing request for a missing runner and skips the sandbox.
- 0ce1d50: Deploy `sandrun-api` to the shared VPS at `https://sandrun.api.delino.io`. The Caddy route proxies HTTP/2 without TLS (h2c) to the container. A deployment run that also deploys `ownsand-api` deploys it before `sandrun-api`, because `sandrun-api` calls the OwnSand API.
- 572d822: Name the deleted runner profile and the removed OwnSand link in the Devin operator message of a session that SandRun gave up. Before this change, both cases showed the generic stop message.
- 52f6c0f: Keep processing the queue while the claim poller releases expired requests' vendor claims.
- 3d359a1: Preserve queued GitHub Actions capacity during surplus runner cleanup and reconcile interrupted registration removals.
- 1718b95: End a queue watch with OK when its rotation deadline fires during the initial membership lookup.
- 952f1a1: Finish deleting a runner when OwnSand rejects its API key. Keep the runner's end reason and let OwnSand expire the sandbox at its idle TTL.
- 8e90c61: End a request with the profile-deleted reason when its runner fails to start after the runner profile was deleted, instead of requeueing it without a profile.
- e26723e: Evict the cached OwnSand client after an unlink or organization deletion whose final COMMIT reply was lost, while a rollback or a newer link keeps its client.
- bfe652d: Stop counting a GitHub runner whose removal GitHub refused as spare capacity during a surplus check. A refusal no longer causes removal of the last idle runner that the warm reserve or queued requests need.
- 35a54e5: Stop dispatch from counting an idle GitHub runner as capacity after GitHub removed its registration during unlink and the retirement commit failed.
- 2e254bd: Expire bound Claude Code work orders before guest preparation when they reach their spawn deadline. SandRun clears the expired work order and cleans up the sandbox.
- 39e96e1: Expire queued dev sessions and agent sessions at their deadline before reserving a cold runner.
- c01eea0: Release idle dev-session upload handles after 20 minutes without waiting for another write request.
- 69ddfb2: End a queued request with `EXPIRED` and `MAX_QUEUE_WAIT` when GitHub reports that its job started at or after the queue deadline, even if the `in_progress` event is processed before the expiry sweep. The runner that serves the job still changes to `BUSY` and is cleaned up as usual. A job that started before the deadline is unchanged.
- 3c1d331: Return an error when a database read fails partway through loading dev sessions. Roll back member removal if it cannot read the member's open sessions. After a successful removal, log cleanup read errors and still delete the sandboxes already found.
- 8f4f515: Fail SandRun agent runner preparation when an OwnSand step times out, even if the command exits with code zero.
- e8a5b34: Fail GitHub Actions runner preparation when OwnSand reports a timeout, even if the installer exits with code zero.
- 40cd0a1: Find an open request of a pushed vendor demand among all its claims, so that a backwards clock step cannot admit a second open request for the same OpenAI Codex session.
- f3057a6: Report the correct SandRun organization ownership when GitHub installation link requests contend.
- 68a56a9: Recover pending Cursor and Devin claims after a restart. Prevent claim renewal during organization deletion.
- 861113d: Flush the OTLP log export in parallel with the metrics export at shutdown. A metrics collector that does not answer no longer uses up the shutdown deadline before the queued log records are sent.
- fec3df1: Forward a Windows guest path that starts with `\??\` (a root local device path such as `\??\C:\docs\readme.txt`) to OwnSand unchanged for dev session file reads and writes. Before, SandRun joined it to the workspace directory.
- 0fb43d6: Keep the current SandRun API route when unfinished OwnSand removals make a rollback to a pre-lease image unsafe.
- 3a742d0: Reject a SandRun rollback to an image that cannot recover a pending Cursor program start or a retained GitHub surplus claim, before the target starts.
- 83fe9c4: Keep the queue watch admission slot until the response, including its final status, has finished. A replacement watch is rejected with `resource_exhausted` while an earlier response is still ending, and is admitted afterwards.
- e8dcde6: Stop storing the account login from the payload of installation actions other than a verified suspension action. A redelivered old `created` or `new_permissions_accepted` payload no longer overwrites the login after an organization rename.
- 5a85bdd: Ignore a repeated GitHub `in_progress` delivery for a running request before it looks up or locks the bound runner, so it cannot wait on a runner that teardown holds.
- fb8c4f6: Ship `THIRD-PARTY-LICENSES.txt`, the license files of every third-party Go module that the server binary links, in `/usr/share/licenses/<service>/` of the container image. The image build fails when a linked module has no license file.
- 17fd29b: Wait for program followers before a runner driver returns. Reconciler shutdown and the lease release now wait until each follower leaves AttachExec.
- 79cac70: Keep the former GitHub label reserved when a runner start retry cannot confirm its earlier registration attempt and the profile label changed. The start fails instead of releasing the label.
- a9c6b37: Fail organization deletion with a retryable error when a late GitHub registration leaves runner cleanup pending, so the registration removal can still be retried.
- 653cca2: Send queue watch keepalives on their own timer so a slow database read no longer delays them.
- 60f3121: Keep a reserved Cursor or Devin program start pending when the initial exec reports a start without a guest start time. The pending follower promotes the same exec ID after a timestamped start, and no second program starts.
- 5b5e7d1: Keep a deleting runner pending when a create replay succeeds without a sandbox ID, so the original sandbox is deleted by a later attempt.
- 17873a8: Keep sandbox cleanup pending and the OwnSand key valid when an intermediary answers with a plain HTTP 401; only an OwnSand wire rejection ends cleanup through the sandbox idle TTL.
- 9c73cdb: Delete audit events and ended requests and runners at a cutoff of 2160 and 720 elapsed hours. The cutoff no longer shifts by an hour when the database session time zone has a daylight-saving transition.
- 0c7105e: Return an error from OwnSand unlink and runner profile deletion when ending a deleted runner fails, so the link or profile stays and a retry finishes the runner. A runner that is already being deleted keeps its original end reason.
- 4c0b4af: Keep a GitHub label reserved while a failed runner's registration is unresolved, so another profile cannot claim the label until GitHub confirms the deletion or no JIT attempt exists.
- 16b9915: Keep a warm runner available for the next queued request when cancellation wins the race to bind it.
- 76d0bb2: Keep an idle GitHub runner during a warm reclaim when queued jobs of its own pool now need it.
- cc08485: Keep the agent watcher sync running while one watcher drains, so unrelated Cursor and Devin watchers start and update on the ordinary cadence.
- 9f99d23: Discard Go SDK relay grants returned after the authorization window expires.
- d68a296: Keep Claude Code spawn hooks within the orchestrator shutdown budget.
- dcee0ad: Lock the sponsor request before the runner when SandRun records a definitive no-device result for an unbound sponsored runner. This removes the deadlock with the deactivation of a GitHub installation.
- 75e788a: Log `ownsand_link_removal_claim_lost` when an OwnSand link removal claim loses its link to a deletion or replacement, not only when the claim expires.
- 908cab4: Log every migration that a run committed, even when Goose fails to read the final schema version. The run still returns the original error.
- b7d5ef8: Log `server_shutdown_completed` only after the public and metrics listeners both end without an error. A metrics listener failure or a failed drain no longer produces the completion record.
- 893ec53: Make the migration startup time zone consistently UTC for any casing of the configured time zone option.
- 8288a99: Trim ASCII whitespace around OTLP log endpoints and use the generic endpoint when the log override contains only ASCII whitespace.
- 71d7b18: Order an agent claim renewal with the end of its request in the database. A cancellation on another replica can no longer leave a vendor claim active while the stored claim is released.
- fc69382: Reject a finished OwnSand write when the reported file size differs from the requested total. The SDK returns a data path error on either transport without retrying.
- a06afaf: The OwnSand Go SDK bounds sandbox state lookups during relay recovery for `Exec` and `AttachExec`. If the recovery window expires, the SDK cancels the lookup and returns the last relay failure in a data path error. An earlier caller cancellation takes precedence.
- 73c0d04: The Go OwnSand SDK sends the relay requests of each grant to the `relay_origin` that `AuthorizeRelay` returns, or to the API origin when the field is empty. It rejects a relay origin with another scheme than the API origin, a path, a query, a fragment or user information.
- 46ca9cf: Record OwnSand credential timestamps in link write order so concurrent key updates cannot move the timestamp backwards.
- 43860a8: Update the OwnSand Go SDK file read path used by SandRun. On local request validation failure, `ReadFileFrom` returns the requested nonnegative offset with the validation error. It sends no request and calls no writer.
- 9c1228f: Reject successful relay authorization responses with an empty grant ID in the Go and TypeScript SDKs.
- 17323be: Wait one poll interval after a rejected runner startup failure write, and bound each status read of a creating runner by its per-call limit instead of the whole remaining startup time.
- 7d61134: Mark a runner `BUSY` as soon as its agent session is confirmed, without waiting for the lookups of later requests in the same agent integration. A stalled or failed later lookup no longer delays the earlier transition.
- 617c967: Refuse an organization deletion for a pending vendor claim before the work layer deletes any runner sandbox.
- bd287e5: Preserve Cursor and Devin claims while SandRun confirms whether the admission transaction committed.
- fd5a3c2: Return the caller's cancellation or deadline error when it interrupts reading a successful GitHub API response body. The partial response is discarded, and other invalid bodies keep the generic error.
- e567f9d: Prevent a delayed link request from saving an active GitHub installation after GitHub suspends or removes it.
- abd7f27: Keep idle GitHub runners when the profile read for surplus cleanup fails after a job completes.
- f4dca9d: Preserve cached Logto signing keys when the issuer sends a key set with missing or null keys.
- cc655fc: Return `canceled` or `deadline_exceeded` when the caller's request ends while it waits for a Logto signing key, instead of `unauthenticated`. Invalid tokens still return `unauthenticated`.
- f9c84c4: Preserve permanent public and metrics listener errors during shutdown so SandRun reports the cause and exits with a failure status.
- 8788a78: Read agent credentials inside the admission recovery transaction so recovery completes with a one-connection database pool.
- ffb9f49: Read agent integration settings and credential state from one database snapshot in Get and List responses.
- f2a75a4: Read the agent credential of a cross-integration renewal inside the admission transaction so the vendor claim completes with a one-connection database pool.
- 2ba99d1: Read the request rows and their GitHub job details of ListRequests and GetRequest in one snapshot, so a retention delete between the two reads no longer returns a GitHub request without its job.
- 9d11a8e: Recheck the caller's membership under a row lock when a runner profile is created, updated or deleted. A member who was removed or demoted at the same time can no longer write a profile. Each update retry uses the current membership.
- 9d11a8e: Recheck the caller's membership under a row lock when an invitation is revoked. A member who was removed or demoted at the same time can no longer revoke an invitation.
- 8688a4b: Recheck invitation expiry after the row-lock wait when a membership change revokes the creator's pending invitations, so an invitation that expired during the wait is no longer revoked or audited.
- a277402: Reconcile queued Devin claims after a watch disconnect. Cancel a request when Devin confirms that its claim is gone, and check current ownership before dispatch.
- 50cc2a7: Hand a pending agent admission to recovery when PostgreSQL no longer retains its transaction status. Before, the poller kept the local entry for the whole lease and deferred recovery of the durable pending row.
- c06a9c3: Return the created organization when the COMMIT reply of `CreateOrganization` is lost after PostgreSQL committed, and report a retryable failure when the lookup proves that nothing was created, so a client retry no longer creates a duplicate organization.
- a31d9d7: Reject explicit CORS origin lists that contain no origins before OwnSand API or SandRun API starts listening.
- 5b72882: Reject empty vendor responses when the operation requires JSON. Retry Devin claim release after an empty queue-entry lookup and continue checking other sessions for startup.
- ac009ce: Reject Logto endpoints and OwnSand, public and GitHub origins that have no hostname during startup.
- d51b37b: Reject configured browser origins with forbidden hostname characters during API startup.
- 457f44d: Reject invalid Claude Code spawn identities before reading the work order file.
- 62dc748: Reject malformed Codex webhook secrets when creating an integration or rotating its credentials. Keep the previous secret when rotation fails.
- ea693d2: Stop startup when an `OTEL_RESOURCE_ATTRIBUTES` value contains invalid percent encoding. The startup error names the variable and omits its contents.
- 6abb292: Return the caller's context error, and do not advance progress, when a write acknowledgement arrives after the caller's context ended.
- 5dba95a: Reject a Linux dev session workspace path with a parent component over 255 UTF-8 bytes when a runner profile is created or updated. Preparing such a workspace failed with a file name error after dispatch. Windows paths and the final component limit do not change.
- a3631db: Reject a macOS dev session workspace path with a parent component over 255 UTF-16 code units when a runner profile is created or updated. Preparing such a workspace failed with a file name error after dispatch. Linux and Windows paths and the final component limit do not change.
- f947944: Reject malformed dotted-decimal IPv4 hosts in listen settings at startup. The error names the setting and quotes the host.
- f4b7187: Reject a `pool_health_check_period` of zero or less in the database URL at startup with a clear error. Before, the pool panicked in a background goroutine.
- 149a744: Reject Unicode whitespace in decoded hostnames in `CORS_ORIGINS` and in Accounts API's `WEB_ORIGIN`. Correct affected settings before upgrading. Use Punycode for internationalized hostnames.
- 13191c1: Reject Logto JWKS responses larger than 1 MiB instead of truncating them, so an oversized response keeps the cached keys and starts the refresh cooldown.
- c719ad6: Reject configured browser origins with a percent sign in the decoded hostname at startup.
- c84a34c: Label the image with `io.delino.sandrun.renewal-recovery=durable-v1` and add the `ownsand-rollback pending-renewal-recovery` probe, so the VPS rollback rejects a target without durable vendor renewal recovery while a persisted renewal marker exists.
- b6120ba: Reject surplus Base64 padding in `SANDRUN_SECRET_KEYS` at startup.
- 17d9414: Reject whitespace in the hostname of `GITHUB_WEB_ORIGIN`, `GITHUB_API_ORIGIN` and `OWNSAND_API_ORIGIN` at startup, as `PUBLIC_ORIGIN` already did. Before, a value such as `https://github%C2%A0.example.test` was accepted.
- be1ecc0: Reject Windows base-image runner profiles on create and update. OwnSand requires no networking for Windows guests, and SandRun requires outbound access. Select a Linux or macOS guest and its matching source.
- 853408b: Reject a runner profile whose OwnSand template has a Windows guest OS when the organization has an ACTIVE OwnSand link. OwnSand creates Windows guests only with NONE networking, so SandRun could never provision a runner for these profiles.
- 91500b2: Reject a Windows dev session workspace path that points to a file. Preserve the file and use the existing runner start-failure path.
- b01ef55: Release vendor claims for each OwnSand unlink after its cancellation transaction commits, even when another unlink is in progress.
- e9fa715: Treat a Devin request that ended `COMPLETED` without a recorded start as served work. Release now waits for the session status or the release grace and sends no unused-session operator message.
- ccf17c4: Rename the tide project to SandRun. The server, console, CLI, SDKs and Connect RPC package (`delino.sandrun.v1`) use the `sandrun` name, the `SANDRUN_` environment variable prefix, the `sandrun_` API key prefix and the `sandrun.delino.io` and `sandrun.api.delino.io` origins.
- 4c0575d: Replay announced events after the list cursor in the Cursor and Devin test fakes.
- eb1bc6b: Let the final chunk of a finished dev session file write replay its retained result while the sandbox has the maximum number of open writes. A new write at the limit is still rejected.
- 5521bc9: Return `deadline_exceeded` or `canceled` when the caller's own deadline or cancellation ends the OwnSand template lookup in `CreateRunnerProfile` and `UpdateRunnerProfile`. A provider deadline while the request is still live keeps returning `unavailable`.
- 9a89cff: Report Devin installer download failures on Linux and macOS and run the installer only after the download succeeds.
- b48cc37: Report a metrics listener bind failure even when startup is canceled at the same time.
- 7d1a610: Name the terminating signal in the error of a runner guest step that a signal ended without an exit code.
- ebd835b: Report missing Windows runner executables as runner failures. Preserve exit codes and log output from runner programs that start.
- 5b70223: Cancel a queued request only when its start-attempt count still matches the count that the user confirmed. A stale confirmation of an earlier attempt no longer cancels a request that returned to the queue.
- f0ae732: Retire a runner sandbox only on an OwnSand wire not_found. A not_found that an intermediary such as a gateway returned no longer ends the runner or clears its sandbox cleanup, and the driver retries it.
- 9fe8c7a: Delay a GitHub surplus check through the connection pool when its claim session closes, so a timed-out check no longer stays first in line and starves healthy due checks.
- 1c7a133: Reserve the exec ID of a GitHub runner program before it starts. A successor can follow the original exec after the first holder stops, even when the `in_progress` webhook already moved the runner to `BUSY`, and the program starts once.
- 0e70f0a: End the warm-fill rejection streak when OwnSand reports no capacity, so alternating rejections and no-capacity replies no longer stop warm fill.
- f9b83e9: Resolve the POSIX guest user's home from the account database when HOME is unset or empty. An explicit HOME stays authoritative.
- 46e827f: Resume the sandbox deletion of a bound runner that an earlier runner-profile deletion attempt moved to DELETING, so a retry after a nonterminal OwnSand response targets the same sandbox.
- 3ee59ab: Resume dev session uploads after an administrator replaces the linked OwnSand API key.
- e5891c7: Keep expired requests while their vendor claims are held so SandRun can retry release.
- 88dd0ab: Keep Cursor and Devin credentials available while a vendor claim is pending. Any replica can refuse integration or organization deletion until the admission settles or the original lease holder confirms release.
- b2ebb2c: Retire a pending program start when OwnSand confirms that its sandbox ended during a billing block, so the request is retried instead of staying in STARTING.
- 5ee6a61: Retire idle runners as SandRun removes their GitHub registrations so dispatch can replace lost capacity if unlink fails.
- c096a33: Clean up starting runners when retention has removed their bound requests. Preserve sandbox IDs returned by in-flight creates so cleanup can delete the correct sandbox.
- ee1ed92: Retry Claude Code hook socket accept errors so the integration can answer spawn requests after the socket recovers.
- 71ee448: Keep sandbox cleanup pending when OwnSand rejects an OwnSand key that an admin replaced during the call, so the next attempt deletes the sandbox with the replacement key. A rejection of the current key still ends cleanup through the sandbox idle TTL.
- a5d893c: Keep a Devin claim held when the operator message of a given-up session fails with a 429 or 5xx answer, so a later claim poll retries the message before the release. The retry ends after the release grace.
- f048170: Keep a Devin claim held and retry the release when the release call ends in a redirect that no client can resolve.
- 7a99750: Offer a Cursor pending request again during continued admission queue overflow when its earlier admission failed with a retryable error, instead of bypassing it until the overflow ends.
- f7cff89: Keep GitHub runner registration cleanup pending when the body of a 403 answer cannot be read to the end. The sandbox stays available and the removal is retried, because the answer may be a secondary rate limit.
- 67c7e63: Retry GitHub runner registration cleanup when GitHub returns a rate-limited HTTP 403.
- a58756d: Retry old-label GitHub runner cleanup after a queued job, including after worker restart.
- f0e1420: Keep the current GitHub runner reserve available when removing an old-label runner fails. Retry the same surplus check without waiting for another webhook.
- 610e0be: Keep following an established runner exec when an intermediary's HTTP 404 outlasts the OwnSand SDK recovery window. Only a `not_found` answer from OwnSand ends the follower, so the saved exec ID is attached again and its exit is recorded without starting a replacement program.
- 8b875c4: Retry saving the original runner exec ID after a database error. This avoids launching a second GitHub runner and allows SandRun to follow the original program through sandbox cleanup.
- 675448e: Return a route assembly error from startup when an extension mounts a reserved or conflicting route, such as `GET /healthz`. Before, the server panicked while it built the HTTP handler.
- 9b510e1: Return the stored `create_time` from CreateOrganization so it matches Get, List and UpdateOrganizationSettings at the database's microsecond precision.
- 4e6d7ad: Return `unavailable` when the GitHub label cleanup budget expires while a runner profile create or rename caller is still waiting. Caller cancellation and deadlines keep their own codes.
- c244b76: Sample the request and runner gauges independently, each with its own query deadline. A pending query for one gauge no longer delays the other gauge, which keeps updating on the normal cadence.
- 5f7de2d: Add an organization-scoped OwnSand lookup for a committed sandbox. SandRun uses it to clean up a sandbox whose create response was lost before billing became restricted.
- c0a8ca5: Return the Codex session-failure webhook response after the database commit while the runner reconciler handles sandbox cleanup.
- 171ae83: Continue active request lists in queue order when earlier requests end between page reads.
- eec55ff: Keep the runner group unchanged when a GitHub installation is suspended, deleted, or unlinked during an update.
- a3cfd1a: Accept concrete Protobuf field mask paths for agent integration settings and credentials. Keep the legacy aliases working.
- 7f88e17: Send one Devin operator message when SandRun retries a failed claim release. SandRun stores the confirmed message on the claim, so a retry does not send it again.
- aa82ad9: Exit cleanly when a shutdown signal cancels the initial database connection or automatic migrations. Keep reporting independent database failures.
- bb23b19: Cancel queued requests with the integration removal reason when an administrator removes the OwnSand link, including requests whose runner is still being created. Release their vendor claims after the unlink commits.
- 4f2433d: Exit successfully when a termination signal cancels startup before SandRun begins serving. Close any listeners that already bound and skip lease worker startup when cancellation occurs before the workers start.
- 1b6c0a1: Store configured CORS origins in the form browsers send. Reject invalid origins at startup.
- f267659: Reject invitations that expire while acceptance waits for a database lock. Use the time of the expiry check for the membership join and invitation acceptance timestamps.
- 24d3573: Expire Claude Code work orders that reach their deadline during runner preparation. Delete the prepared sandbox and skip the runner launch.
- 2913c71: Finish retiring deregistered GitHub runners after a lease handover, even when the profile returns to the previous label.
- b64c15e: Expire queued dev and agent sessions that reach their queue deadline before a runner starts. Keep idle warm runners available, delete unused cold sandboxes, and release vendor claims after expiry.
- 6d31c90: Evict the cached OwnSand client after an organization deletion commits. Lookups that overlap eviction cannot restore the cached client.
- 581f2fe: Report exact allocated vCPU counts in `GetCapacity` when OwnSand provides them, including counts above the legacy 32-bit limit.
- ccf17c4: Log a fixed diagnostic when SandRun cannot parse its database connection string.
- 62ecea5: Export the final server error to the configured OTLP log collector before telemetry shuts down.
- 89c2a21: Record Devin claim loss and queued cancellation together. Preserve the request and runner association when dispatch already started the request.
- f4d7381: Install the Codex native package in SandRun guests even when npm is configured to omit optional dependencies.
- af48e63: Reject personal API keys whose expiry passes while the creation request waits for database locks.
- 9581a5f: Use the stored microsecond precision to validate personal API key expiry at creation.
- bbe70f6: Let a lease renewal that is in flight finish (for at most 2 seconds) before a draining instance releases the lease. Before, the abandoned renewal could write the lease row again after the release, and the next instance waited up to 30 seconds for the lease.
- 25f3d51: Use one expiry cutoff for each invitation list page. Every invitation on the page is pending as of that cutoff, even if it expires while the server reads the page.
- ccf17c4: Shut down SandRun API when its configured metrics listener fails permanently. Stop the lease workers and release the lease before draining public HTTP.
- cbff860: Omit free-form text from vendor HTTP status warnings and errors. Keep the HTTP status, typed retry delay and the allowlisted Codex error code.
- 2d665f9: Preserve absolute Windows UNC paths with forward or mixed separators in dev session commands and file transfers.
- b9af997: Keep the last complete request or runner gauge values when a grouped query fails.
- ccf17c4: Restrict access to the Windows runner directory before writing the GitHub Actions JIT configuration, including when SandRun reuses an installed runner.
- cc39ca2: Skip a GitHub pool runner reservation if the job that prompted it has left the queue or no longer exists.
- bf4bdc6: Recheck that the GitHub installation is still active, under a row lock, before reserving a warm runner, so unlink and suspension no longer race with warm reservation.
- e4057ea: Recover Devin queue watches after early stream closes and stalled HTTP responses. Rotate healthy watches before Devin's stream limit and relist pending sessions immediately.
- fa69a1b: Keep requests with cached Logto signing keys responsive during a key set refresh. Requests that need a new key stop waiting when canceled.
- fc72a0c: Reject endpoint settings with a port above 65535 at startup. The error names the setting without printing its value.
- 204e3cc: Reject reserved Windows device names in dev-session workspace paths when saving runner profiles.
- 095b84e: Reject Windows runner profiles until OwnSand supports Windows guests with outbound networking. Create and update reject a Windows guest for both source types. A profile that an earlier release saved stays visible, but it cannot route work: a dev session on it fails with `failed_precondition`, GitHub jobs and agent demand skip it, it creates no warm runner, and its queued requests end without an OwnSand create.
- cfee1bb: Report the malformed path error when a dev session file read path contains a NUL byte.
- 8598301: Reserve the Devin worker exec before it starts, so a successor driver attaches to the original exec instead of starting a second worker after a lease handoff.
- 5557e4a: Retire stale GitHub runner registrations before a different profile can reuse their label. Reserve the label while an old runner is busy or a registration is still pending.
- af79f77: Retry a GitHub runner registration removal that GitHub answers with `401`. A `401` means that GitHub rejected the installation token, for example because the token expired after SandRun checked it. SandRun now keeps the sandbox and the cleanup mark and retries with a new token. Before, it treated the `401` as a permanent answer and deleted the sandbox while the runner registration still existed on GitHub.
- 6b7c172: Retry GitHub runner deregistration when a secondary rate limit is reported only in the response message.
- cf77d4a: Apply the first sandbox creation result before the runner can retry so a duplicate rejection cannot leave a dev or agent session stuck starting.
- d88af1b: Skip lease acquisition and renewal when the lease worker is already stopping.
- 6792ba0: Skip the lease worker when a termination signal cancels startup after the last listener check and before the worker is admitted. SandRun now checks the startup context before it launches the worker and again before the first lease acquisition, so a canceled startup no longer starts an acquisition. Admitted workers still stop before the HTTP drain.
- b9af997: Omit request and runner gauges after the instance loses its work lease.
- 23b4e21: Report a database failure while recording a removed GitHub runner registration during unlink as an internal error. Only a GitHub removal failure keeps the unavailable response.
- 9420734: Fix vendor event streams that use carriage return line endings or start with a UTF-8 byte order mark.
- c7a3e78: Continue filling later runner profiles when OwnSand rejects a warm runner for an earlier profile.
- f9b3aaa: Back off failed warm runner starts and pause warm fill after three permanent OwnSand creation rejections until the runner profile or OwnSand link changes.
- 1be7d7a: End a queue watch with an error if SandRun cannot read GitHub job details. A reconnect can deliver the complete request after the read recovers.
- 975554a: End a queue watch when reading its requests fails, before sending any events from the incomplete batch.
- 131c96c: List audit events by creation time, newest first, across all pages. Restart the list if pagination began before this update.
- 1ae2d9a: Authorize organization deletion before runner and provider cleanup. Block competing deletions and ownership transfers during cleanup, and let the current owner retry an interrupted deletion.
- e2bac6d: Record personal API key use after the request passes authorization. Requests denied access leave the Last used timestamp unchanged.
- e96c53a: Back off SandRun warm fills when OwnSand reports no eligible device. Warm fill resumes after the cooldown when a device becomes eligible.
- 522841a: Bound each OwnSand sandbox deletion attempt for a deleting runner. After a timeout, the reconciler retries deletion of the same sandbox.
- f81b57f: Report which request used the rejected OwnSand API key in capacity errors.
- f3a43c7: Return an internal error from GetCapacity if the database fails while reading runner counts.
- 111a851: Check the current GitHub App installation state before applying a suspension or restoration. Delayed webhooks no longer cancel runner work after GitHub has restored an installation.
- e2879d7: Use the sandbox's creation-time TTL to set when a Claude Code runner retires, even after the runner profile changes or is deleted.
- 24ea8e0: Release sandbox capacity reserved while a runner profile is being deleted.
- 778ac0c: Delete a dev session's sandbox when dispatch assigns its runner during membership removal. Keep session cleanup and API key revocation in the same transaction as membership removal.
- ccf17c4: Clean up pending terminal runner sandboxes before unlinking OwnSand or deleting a SandRun organization. Keep the stored key when cleanup fails so an administrator can retry.
- 9328283: Clear the matching organization deletion intent when the initial transaction returns an error. This lets the owner transfer ownership after a lost commit response.
- 56537ab: Prevent delayed Codex connection deliveries from queuing compute for a session whose failure SandRun already confirmed.
- 2b2116d: Release the assigned sandbox when a Codex session fails during SandRun dispatch.
- 4f2bc8a: Ignore signed Codex connection requests with a malformed or hostless HTTPS remote URL before queueing a runner.
- a1882a4: Publish request and runner transition logs and metrics after the database transaction commits.
- 8346a0c: Preserve the verified SandRun runner in GitHub job history when the completion webhook arrives before the in-progress webhook.
- f870d69: Confirm current Devin ownership before clearing a claim. Clear a matching lost claim after its request ends and preserve the request outcome.
- ccf17c4: Return `deadline_exceeded` when a SandRun API operation times out.
- d0e9ab9: Recover deferred Cursor requests on the next relist when earlier entries move or disappear.
- 9143c0c: Count each dev session command completion once per SandRun API process when clients reattach to the command stream.
- acefa20: Delete runners even when they change to another active state while `DeleteRunner` waits for the runner lock.
- 18abceb: Return `invalid_argument` when OwnSand rejects invalid dev session commands or file requests during SDK validation. Reject file chunks whose end offset exceeds the signed 64-bit range.
- 88cf5b1: Bound response writes for dev session exec, attach and file read streams so stalled clients cannot delay stream rotation past the write deadline.
- 500791c: Stop Devin pagination when a continuation repeats. Start the queue watch from the last advancing cursor and retry unmatched outpost lookups after backoff.
- acf1b4d: Release Devin claims after the grace period when the queue entry lookup fails.
- 6bbf78b: Open the Devin queue watch when a list page has an empty or unchanged continuation cursor. Skip repeated claim requests for pending sessions on that page.
- 38b6b66: Prevent concurrent Claude Code hooks for one order or OpenAI Codex webhooks for one session from creating duplicate requests.
- ccf17c4: Let active SandRun API requests finish within the shutdown timeout after a permanent public listener failure. Close any connections still active at the deadline and report the original listener error.
- 687f999: Return promptly when a dev session file write request is canceled or its deadline expires while another chunk is still running.
- 7fba433: Preserve both resume offsets in dev session exec truncation events when only one stream loses output.
- dfa7b3a: Expire overdue queued requests when OwnSand rejects a cold sandbox create because no device can run the profile.
- ccf17c4: Make SandRun API lease waits require current ownership. After expiry, wait for a fresh acquisition or return the context error.
- 2aafaed: Handle an OwnSand sandbox end before a GitHub Actions runner starts as a start failure. SandRun removes the GitHub registration and applies the runner pool's retry rules.
- ccf17c4: Cancel stalled cleanup when SandRun loses its lease and apply a deadline to each attempt. Retry GitHub registration removal after a failed runner start before deleting the sandbox.
- 0c2e892: Use go-jose to sign GitHub App JWTs. Preserve the token header and claims.
- f44e748: Return `unavailable` when the GitHub HTTP client times out while the SandRun RPC is still active. Preserve caller cancellation and deadline errors.
- 4394046: End a queued GitHub job request with `NO_ELIGIBLE_DEVICE` when OwnSand reports that no device can run its profile. This stops repeated sandbox creation attempts for that request.
- 8824cea: Resume GitHub surplus runner cleanup after SandRun restarts. Retry failed checks while preserving queued demand, the warm reserve, and busy runners.
- c33ab4c: Coordinate GitHub installation unlink with runner registration. Remove an idle runner's registration before deleting its sandbox, and keep the sandbox if GitHub reports the runner is busy.
- ccf17c4: Preserve guest start and end timestamps when SandRun streams or replays dev session exec events.
- 79bc257: Wait for a complete list of IDs before dispatching organizations, expiring queued requests, or starting runner drivers. If the read fails, the scheduler logs the error and retries on a later scheduled pass.
- 1e7d5ee: Check GitHub installation state expiry after acquiring the database row lock.
- ac82d0e: Use the same lock order for GitHub installation webhooks and SandRun organization deletion to prevent deadlocks.
- 8b0e601: Honor lease wait cancellation while an expired lease is pending cleanup.
- e2605b2: Limit each user to 16 open queue watches across all organizations.
- d67dc75: Let OwnSand unlink and SandRun organization deletion finish under the caller’s deadline after the database verifies the removal claim.
- 4898e23: Reject undefined enum numbers in runner profile, request, runner and dev session list filters.
- 890ad3e: Recheck the caller's locked membership before changing another member's role or removing that member.
- 3ee6f82: Prevent GitHub jobs and agent demand from queuing requests for deleted runner profiles. Return vendor claims when profile deletion prevents a request from being queued.
- 541e0a2: Log each committed database migration when a later migration fails.
- 1e0716c: Verify that the session returned by OpenAI matches the signed Codex webhook before queuing work or releasing a runner. A missing or different session ID leaves the delivery eligible for retry.
- b8ae3a2: Return an invalid argument error when a membership operation receives a target user ID containing NUL.
- 1407b87: Omit oversized Claude orchestrator diagnostics so only complete lines go through masking.
- ccf17c4: Return HTTP 500 when SandRun cannot read or decrypt a stored OpenAI webhook secret so OpenAI can retry the delivery. Keep HTTP 401 for missing secrets and invalid signatures.
- 91a1079: Prevent deadlocks between GitHub installation deactivation and runner profile deletion by locking requests and idle runners in the same order.
- 5a27b6e: Retry runner dispatch with the current OwnSand client when the link changes before reservation.
- ccf17c4: Keep dispatch blocked while an OwnSand link is removed or its SandRun organization is deleted. Reject competing teardown attempts before runner cleanup.
- 9905bc2: Preserve apostrophes and typographic single quotes in Windows workspace paths and runner arguments.
- 913246b: Preserve idle GitHub runners when their registered label matches the current profile during rename cleanup.
- fa27ec5: Keep the current GitHub organization login when GitHub redelivers an obsolete suspension event. Use the verified login for runner-group requests and runner registration after a rename.
- 8b4f8b7: Preserve the effective vCPU limit in SandRun Overview when an older OwnSand server sends only the legacy limit.
- d288ed3: Keep a replacement GitHub installation token cached when a delayed HTTP 401 rejects an older token.
- c0f0acb: Keep an older request first in the dispatch pass when its selected warm runner becomes unavailable.
- a688ef7: Accept `base_image` and `ownsand_template_id` in runner profile update masks and keep support for the legacy `source` path.
- 10d8aff: Emit only new queue changes after the initial snapshot. Keep delivering updates that commit late within the watch window.
- ccf17c4: Deliver late-committing SandRun queue updates on the active watch so requests and runners leave the live view when they end.
- 04f68a0: Keep concurrent admissions for the same request working when PostgreSQL defaults to Repeatable Read. Use Read Committed for ordinary SandRun transactions.
- 80e19ac: Keep Codex webhooks from queuing requests after the OwnSand link starts removal or changes to a different link.
- 050c470: Recover runner sandboxes through the OwnSand sandbox list after the create key replay window ends.
- 87a21ff: Let users correct their SandRun organization choice during GitHub setup with the original callback. Deploy the API before the console so the console can recognize the mismatch.
- 49e6ec6: Recover failed GitHub webhook deliveries beyond page 100. Stop with a listing error if GitHub repeats a pagination URL.
- 855ca11: Let administrators retry OwnSand unlinking and owners retry organization deletion after an abandoned link removal lease expires. Keep runner dispatch and key replacement blocked until teardown succeeds or the active attempt releases its claim.
- dfa7b3a: Resolve the originating queued GitHub job when OwnSand rejects a sandbox create retry because no device can run the profile.
- 33a1c70: Stop a dispatch pass when demand uses an outdated runner profile. The next pass uses the current profile for new runners.
- 6307022: Use the active OwnSand credential when retrying a runner program attach so SandRun can record the program exit and delete the sandbox after key rotation.
- 0ee0e88: Reject query and fragment components in the Logto issuer at startup.
- cb0fe81: Reject Unicode whitespace in the public origin hostname at startup so webhook URLs use a valid hostname.
- 21f640c: Release an agent claim after sandbox loss ends a request whose runner was waiting for work. Retry failed releases through the claim poller.
- bd36ee4: Release held vendor claims for open and ended requests before deleting an organization. Keep the organization, its credentials, and unreleased claims available for retry if a claim lookup or release fails.
- a1552a8: Release an OwnSand removal claim when PostgreSQL commits it but SandRun loses the reply. Keep newer claims in place.
- 723ad4c: Release GitHub label reservations when unlink happens before runner registration. Keep labels reserved when the GitHub outcome is unknown.
- ccf17c4: Remove unused GitHub runner registrations when SandRun rolls back the write that stores their runner IDs.
- 8bc1e6c: Stop agent runner startup when the temporary credential file cannot be removed.
- ed1683e: Reject PlanetScale transaction-pooled database endpoints at startup, but only for the effective session endpoint: `DIRECT_DATABASE_URL` when it is set, otherwise `DATABASE_URL`. Use a direct primary endpoint there to keep the PostgreSQL session that holds the organization deletion lock.
- d6bd42b: Require GitHub to return the configured app ID before linking a SandRun installation.
- 0b1fcf3: Reserve a client address token before personal API key validation so concurrent invalid requests respect the burst limit. Return the token for valid keys and storage errors.
- 5adc504: Tell callers to restart a dev-session file transfer with a new operation ID when OwnSand rejects the recorded operation binding.
- 214a8c0: Resume Cursor and Devin watchers when organization deletion fails during agent cleanup, so the organization can accept new vendor requests.
- ad85205: Keep the worker lease during a healthy shutdown until components finish draining. Skip component retries after cancellation.
- 208fa32: Keep the runner and OwnSand link available for cleanup retries when OwnSand reports that sandbox deletion is still in progress.
- 6c96586: Keep expired runner records and their GitHub registration IDs while sandbox cleanup is pending. After cleanup clears the marker, the next daily retention pass can delete the runner using its original end time.
- 56da951: Retry database reads during agent runner preparation and startup without consuming a start attempt.
- 25185c7: Let a later authorized request record personal API key use after a failed timestamp update.
- 89acdcd: Retry GitHub runner registration removal when a JIT response arrives during or after runner deletion.
- ccf17c4: Retry recording runner program exits after transient database errors so SandRun can finish the request and delete its sandbox.
- 0ba6e26: Retry runner startup when OwnSand confirms that the runner command could not spawn. Keep the request's original queue time and start-attempt limit.
- 8907721: Retry GitHub runner cleanup when SandRun cannot obtain an installation token.
- cc422e4: Retry unused Cursor and Devin claim releases after SandRun admission rolls back.
- 7d49949: Reuse an idle warm runner for the next queued request after PostgreSQL confirms the earlier assignment rolled back.
- 4db0b07: Revoke pending invitations when their creator leaves an organization, is removed from it, or loses permission to manage members.
- 5dbdb82: Reject double quotes in Cursor pool names and Windows runner program arguments.
- c363a35: Return `not_found` when the selected agent integration is deleted during runner profile creation.
- 9801b2a: Return `failed_precondition` when OwnSand rejects the organization's API key during runner profile template validation. Map other OwnSand errors to documented SandRun RPC responses.
- 6563ec9: Report the runner profile resource field and limit that caused validation to fail.
- c9c2e18: Preserve omitted runner profile resources during partial updates. Deploy the API with support for individual resource paths before publishing the CLI that sends them.
- 16a16a1: Fail and clean up a starting runner when OwnSand status checks keep failing past the startup deadline. A bound request keeps its original queue time on retry and ends when it reaches the start attempt limit.
- 4f4c6f9: Recheck organization settings authorization after acquiring the organization lock.
- 3496545: Skip GitHub webhook redelivery when any attempt for the same GUID succeeded within the scan window.
- fff90ce: Prevent profile deletion from deadlocking when OwnSand reports that no device can run a sponsored GitHub job runner.
- 0ad6c2e: Stop dispatching buffered Cursor and Devin events when the watch stream context ends.
- 103761b: Stop OwnSand device and template scans when a continuation token repeats.
- 3fb49fa: Use PostgreSQL time to renew the supervisor lease and decide when another instance can take it.
- db5a3d4: Count each OwnSand template-list page and snapshot request under its own RPC and result code during runner profile validation.
- b3c6d80: Use the current GitHub runner label when a runner starts during a profile rename. Retire stale idle runners so jobs that require the new label get matching capacity.
- f706b1e: Reject incomplete, oversized, and malformed successful GitHub API responses that expect JSON.
- e88937e: Keep Devin claims eligible for retry when a queue-entry lookup returns null or incomplete data.
- 61abe13: Accept valid personal API keys when their display prefix has reached its failure limit.
- 5e3c481: Check OwnSand template and sandbox guest operating systems before SandRun prepares runners.
- 9f2dd81: Reject invalid media types on Cursor and Devin watch responses so SandRun applies the error reconnect backoff.
- 4020a1f: Verify that Codex runs after npm installation so SandRun fails runner preparation when the launcher is missing or unusable.
- 9466b5e: Wait for active and draining vendor watchers to finish before deleting their organization's credentials.
- 61ae65a: Stop warm runner assignment when the OwnSand link is being removed.
- 1f02ce1: Stop SandRun background components at the latest confirmed lease deadline, including when acquisition completes during an expiry poll or a renewal is pending.
- 4de87d2: End WatchQueue with OK when scheduled rotation interrupts the first queue snapshot read, so clients can reconnect.
- a3083e4: Enforce the WatchQueue response deadline when a client stops reading. Clients that keep reading receive OK at normal rotation and can reconnect.
- 99d207c: Require a quiesced maintenance upgrade when SandRun first applies migration v9 to an initialized database. This prevents migration locks from deadlocking with older dispatch workers.
- a18858e: Check the selected OwnSand link before queuing Claude Code, Cursor or Devin work. Release unused claims when unlink wins and restart watchers when a replacement link appears.
- e5d2f44: Follow the next page of GitHub webhook deliveries when its cursor appears on a separate `Link` field line.
- 4a6b34e: Limit the final component of a dev session workspace path to 191 UTF-8 bytes, so that the sync file names next to it fit the 255-byte file name limit of the guest. Sync and download of an older profile with a longer component now fail early with a clear error.
- 02fa34c: Send queue watch keepalives while the initial snapshot read is in progress. A stalled first database read no longer leaves an admitted watch silent until a proxy or client idle timeout closes it.
- 6ef9bd4: Send `Vary: Origin` on every response, including responses to requests without an allowed origin, so shared caches no longer reuse a response without CORS headers for an allowed origin.
- a47f5e6: Serialize GitHub queued-request insertion with the surplus runner check so an insertion cannot commit between the locked demand read and the runner retirement.
- 2a59f2a: Add jitter to OwnSand database retries, SandRun vendor reconnects, and Claude hook accept retries.
- 02a7adf: Settle the pending GitHub registration of an unbound deleting runner before unlink removes the installation link. A retryable GitHub failure now fails the unlink and keeps the cleanup retry instead of deleting the sandbox.
- 7654c48: Record request and runner transition telemetry once when a commit succeeds but its reply is lost. SandRun now reads the transaction status after an uncertain commit and drops the telemetry only when the transaction aborted or its status stays unknown.
- 236bfba: Normalize `DATABASE_URL` and `DIRECT_DATABASE_URL` the same way in the server and in `ownsand-rollback`, so the helper connects to the same database target as the running service. The helper no longer trims Unicode white space such as U+00A0 that the server keeps.
- eb5f185: Share Logto token validation and signing key refresh across the three APIs. Cached keys remain available while the key set refreshes.
- 347cd7b: Stop a queued request that a bound runner already covers from also consuming a waiting runner of its pool, so another queued request no longer triggers a spurious runner reservation.
- c333e8f: Stop a lease acquisition that waits for an ownership transition from starting a new period after shutdown began.
- bceb525: Skip starting lease workers when the lease_acquired log returns after the confirmed lease deadline.
- 29c135d: Apply no member display name when the display name source returns an error, so ListMembers returns a roster without display names as documented.
- d11779a: Hold queued GitHub job requests back from runner provisioning while the GitHub App is not configured. They still expire at their maximum queue wait.
- c353a1b: Close a dev session exec, attach or file read stream with OK and no terminal event when the upstream result arrives after the relay rotation time. The client resumes with the same exec or read ID.
- a4fd820: Skip Cursor list rows and Devin queue entries that have no request or session ID before admission. SandRun no longer creates an admission record or sends a claim for them, and valid entries on the same and later pages are still admitted.
- 3cf289b: Accept vendor event stream data lines at the 1 MiB payload limit.
- 8d70319: Record a rejected cold sandbox create and its start attempt in one transaction. If the transaction rolls back, retry with the stored runner and idempotency key.
- 650115f: Restart the Cursor pending-request watch after backoff when a list page points to a page token that SandRun already used in that list.
- 984fcdd: Stop dispatching the remaining daily jobs once the context ends, so a shutdown does not start new jobs.
- 097e0e0: Stop new provider requests during OwnSand link removal after a failed claim renewal, also when cleanup runs on a detached context.
- 2942493: Stop the inline sandbox deletion and registration removal of a lease-scoped task (the surplus check, retirement of an old-label runner and warm reclamation) when its lease or check ends. The runner stays `DELETING` and a successor driver retries the deletion. Request-scoped deletions still finish after the caller cancels.
- 6043524: Stop a waiting GitHub runner that registered under the former runner group from covering queued jobs after the installation's runner group changes, so the dispatcher starts a runner in the new group.
- 628ef89: Stop the inline sandbox deletions of a runner profile deletion when its request ends. The committed deletion stays and the reconciler finishes the `DELETING` runners.
- 259dfb9: Stop sending `CreateSandbox` on every poll while OwnSand billing rejects a runner's create. The runner waits with a growing backoff, recovers a sandbox that an earlier uncertain call committed with the read-only lookup, and creates normally once billing clears.
- cbc237d: End a `WatchQueue` stream with an OK status at its rotation deadline without starting another event write, so a batch that spans the deadline no longer keeps sending until the write deadline.
- 42c01e3: Stop the Windows runner launch with exit code 21 when changing to the profile directory fails.
- c5c854f: Store that a sandbox create may have an unknown result before the first replay after a billing rejection. A later billing rejection then looks up the committed sandbox by its create key instead of hiding it. A failed write sends no replay.
- 3146d43: Keep collector response text out of telemetry failure logs. Report export and shutdown failures with a fixed error class on standard output.
- d942c43: Send OTLP logs to the generic collector when its URL has surrounding whitespace and the logs-specific override is malformed.
- 1bfdc87: Trim only ASCII white space around `CORS_ORIGINS` entries. The server now rejects an entry that has U+00A0 or other Unicode white space, and the error names `CORS_ORIGINS`.
- 7e24d24: Delete webhook delivery IDs older than 168 elapsed hours. A database session time zone with a daylight-saving change no longer moves the retention cutoff.
- b4e7917: Use google/uuid to generate UUID v7 identifiers. Within a process, new identifiers still sort in generation order.
- 8a3c9a3: Keep Codex runners waiting until OpenAI returns a matching session with a non-failed status and no pending environment connection action.
- 5101b09: Return an invalid argument error before querying dev sessions when an explicit owner filter contains a NUL character.
- 9cd61d2: Verify the Windows GitHub runner directory permissions before requesting its JIT configuration. Repair and verify noncompliant permissions on fresh and cached installations.
- 94f75e7: Read the queued demand after the warm profile lock is held, so a request that commits while a warm reservation waits for that lock gets capacity before a warm runner.
- a37040f: End a WatchQueue stream when the membership used to open it ends.
- b120eac: Recheck queued demand in the warm reservation transaction, so a request that was queued after the dispatcher read the queue gets capacity before a warm runner.
