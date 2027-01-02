# @servers/ownsand-api

## 0.10.3

### Patch Changes

- 1bc50ae: Fail unfinished snapshot exports after seven days and clean up their uploaded parts. Bind upload URL requests to the attempt ID so a retry can use the same agent channel without interrupting other exports.
- 0e0e7d4: Keep the root file system frozen through Firecracker OUTBOUND pauses and disk-only captures. Reject captures without a confirmed durable pause. Publish the compatible Linux image before releasing this agent. On existing devices, follow the [image rollout and replacement procedure](https://github.com/delinoio/mono/blob/main/docs/cmds-ownsand-linux-image.md#image-rollout-for-firecracker-disk-snapshots) before updating the agent.

  Classify the guest disk control RPCs as non-billable.

- 09663c6: Ignore invalid UUID v7 IDs when revoking late agent state and log an empty grant ID for invalid relay grant reports.
- eb8d9d1: Dispatch new billing pause and resume work while earlier commands wait for agents. Limit each organization's share of ordering slots so an unresponsive organization leaves capacity for other organizations.
- 80aa4f7: Run active data-path authorization checks concurrently with a fixed limit so a stalled directory check leaves capacity for other principals.
- 58de125: Log why an OwnSand directory check failed and why a session or relay grant lost access, with a bounded failure code and no error text or credentials.
- 5eb13aa: Release database connections and locks before checking live organization access with Delino Accounts.
- 1231fa7: Keep device authentication and removal confirmation available after the per-device failure limit is reached. Apply only the trusted client address limit to challenge requests.
- 7bbc5aa: Keep unvisited device delete queues available for retry when the deferred delete worker stops early.

## 0.10.2

### Patch Changes

- 84567c8: Show live host load and let callers queue sandbox creation by priority when capacity is temporarily unavailable. Allow configured SandCrew and SandFlow services to act for users on ordinary organization resources.
- 41986f5: Manage OwnSand warm pools from the CLI or SDKs. Matching sandbox requests can take a running VM with fresh deadlines. Idle capacity yields to ordinary workloads.
- bec1166: Delete sandboxes created for SandCrew when their owner's membership ends or loses OwnSand access. Attaching to an existing sandbox leaves its lifetime unchanged.

## 0.10.1

### Patch Changes

- 1d94d29: Let organization administrators approve remote device enrollment with a short-lived link and a terminal code.

## 0.10.0

### Minor Changes

- c2b47f0: Link OwnSand, SandRun, SandFlow and Gateway Cloud together in Delino Accounts. Existing links keep their payer. To add a missing service, link the organization again. If different accounts pay for the services, unlink the other account first. Directory organizations can no longer change billing through the OwnSand link RPCs. OwnSand checks active approvals in batches so a slow scan of individual organizations does not interrupt paid work.

## 0.9.0

### Minor Changes

- 82a5c82: Remove organization creation, deletion, ownership transfer and membership management from OwnSand and SandRun. Use Delino Console to manage teams and invitations. Remove manual OwnSand link setup from SandRun scripts. SandRun uses the same organization without an OwnSand API key. The hosted APIs return `unimplemented` for retired RPCs.

### Patch Changes

- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.

## 0.8.0

### Minor Changes

- fc6d7f9: Use only the canonical UUID digest for sandbox creation and lookup. Require agents to accept create commands without a maximum lifetime.
- 3a80fcf: Require state report pages on the agent channel. The agent waits for the channel limits and sends a final page even for a small inventory. The control plane rejects unpaged reports.
- eeae19e: Require an explicit export owner, attempt ID and part size limit. Use only the successful attempt's objects for remote snapshot restores.
- 6567d43: Require Delino Accounts for hosted organization access, delegated work and applicable billing checks. Configure the Accounts endpoint and machine credentials before upgrading. Manage teams and grants in Console and remove manual SandRun to OwnSand link setup. Self-hosted Gateway remains independent.
- 5ec6f70: OwnSand no longer accepts `UpdateDeviceLimits`. Use `ReplaceDeviceLimits` with explicit capacities, including zeros. In Go, use `DeviceService.ReplaceLimits`. In TypeScript, use `client.devices.replaceDeviceLimits`.

  Read `effective_vcpu_limit_count` and `allocation.vcpu_total_count` in device responses and CLI output. The server no longer fills the 32-bit fields. The console uses revisions to order limits and agent policy changes.

### Patch Changes

- 93bbbf2: Always record an owner unlink before contacting Accounts so a worker can finish it after a lost reply or restart. Remove the rollout setting `BILLING_WRITE_OWNER_UNLINKS`.

## 0.7.0

### Minor Changes

- c6f6154: Reset the limits revision to zero on new and existing removed-device tombstones.

  If your client discards responses with a lower `Device.limits_revision`, update it before upgrading the server. Treat a `REMOVED` response as newer than any active revision for the same device, even when the cached revision is greater than zero. Compare revisions only between active responses for the same device.

### Patch Changes

- dee062b: Reject undefined enum values in agent sandbox reports.
- 26e868a: Clean up snapshot export parts when the control plane releases a claim after a failed command send or an unknown claim commit outcome. The final sweep waits for issued upload URLs to expire.
- e55ce2c: Log the failure kind for each failed Logto machine token request. For an HTTP rejection, include the status code. Keep credentials and raw upstream details out of the log.
- 26cd382: Keep shared control events, including revocations, moving when agent update evaluation stalls or fails. A dedicated pool of up to two PostgreSQL connections per instance keeps update queries from exhausting the request pool used by heartbeats and relay grants. A failed evaluation can retry on the same channel's next heartbeat.
- 85c35fc: Log the reason for rejected user and managed Logto access tokens without including token or claim values.
- d13b6af: Allow pauses from two organizations to run concurrently on the default shared database pool. Warn at startup when the configured pool has only one caller slot.
- f8d7291: Fix lease handover when the PostgreSQL session defaults to a stricter isolation level. Acquisition and release use Read Committed so they see lease changes committed while waiting for the advisory lock.
- baf1a76: Release the database connection before deleting snapshot data from R2. Retry interrupted sweeps after the claim expires and continue large sweeps across worker passes.
- 9e85fb3: Update the Sentry SDK to v0.50.1, which fixes a shutdown that could wait until its deadline and report an error although the queued error reports were already sent.

## 0.6.7

### Patch Changes

- 3cc7ccf: In shared mode, end open relay calls of a revoked grant at once with `unavailable` and reason `REVOKED`, instead of leaving them open or ending them late with another status.
- ac26e4d: When no device can run a new sandbox now, `CreateSandbox` marks its `unavailable` error with the placement failure reason `NO_DEVICE_AVAILABLE`, so a caller can tell that the request created no sandbox. The code, the message and the retry behavior do not change.
- f403c4a: Reject snapshot export parts larger than the size set for the attempt before
  writing the manifest or charging for storage.
- 8f2243a: Keep every device within 256 revocable relay grants when an agent accepts a
  replacement grant without naming the grant that it replaces.
- b03751b: Keep the final R2 clean-up sweep behind the latest issued upload URL expiry, also when the clock that records the clean-up job is earlier than the clock that signed the URLs.
- 683ac1b: Charge the first 24 hours of snapshot storage when an export completes, including exports deleted between storage samples.
- 921956e: OwnSand suspends an organization immediately when it removes another billing link less than 30 days after the last removal. The first unlink still gives a paying organization 72 hours to link a paying account, and an ownership transfer follows the same rule.
- 7a8f5ee: Report a canceled or expired SandRun request as `canceled` or `deadline_exceeded` when it ends during a signing key lookup, not as an invalid service credential.
- 7a8f5ee: Report a refused Accounts service check of a SandRun request as `unavailable` instead of an organization that does not exist.
- a1e08a3: Accept a signaling answer that spells the session ID in uppercase hex. Before, `OpenSession` failed with `unavailable` after the signaling deadline and the server revoked the session.
- 4557307: Export one OpenTelemetry server span for each HTTP request over OTLP/HTTP when
  `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set.

## 0.6.6

### Patch Changes

- bfbe76a: Complete a relay grant replacement acknowledgement once when the admission deadline passes during the acknowledgement. Before, the second completion could panic the grant registry.
- 3dcc57c: Bound to 10 seconds the wait of a device removal for the first configuration of the device channel. A stalled configuration no longer holds back the control events that follow while the lease is healthy: the channel closes without a clean-up command and the agent learns of the removal at its next connection.
- f16a2f3: Count a `ReportUsage` request that `accounts-api` rejected for the balance minimum in `ownsand_billing_usage_report_failures_total` even when the update that acknowledges the rows before the rejected row fails.
- 8b0a870: Document in `.env.example` that a blank `NONCE_KEY` or `NONCE_KEY_PREVIOUS` counts as unset, while a nonblank invalid value stops startup.
- 2a79c73: Return the lowercase `snapshot_id` in every `SignedUrlGrant`, granted or denied, when the agent sends a valid snapshot ID with uppercase hex digits.
- 13d114b: Delete and log the expired pending revocations when a revocation event (revoked API key, ended membership, deleted sandbox or organization) sends new revocations, instead of leaving them for the next periodic sweep or `OpenSession`.
- f987dc9: Keep error-level log calls from panicking when `SENTRY_DSN` is set and the first error attribute is a value whose `Error` method panics, such as a nil pointer. The error report now uses the same text as standard output.

## 0.6.5

### Patch Changes

- 6576b6e: Use Delino Console as the default browser origin for OwnSand and SandRun. Remove the former app origins from both development launchers.

## 0.6.4

### Patch Changes

- 756b32a: Return the created organization when the lookup after an unknown `COMMIT` outcome finds it but ending the lookup transaction fails. Before, the request returned `INTERNAL`, so a client retry could create a second organization.
- a53e54f: Reword the errors for an organization without a linked billing account.
- 21afe4c: Reword the top-up dispute, macOS guest limit and request requeue messages, and the guides that quote them.
- edbf3b4: Exclude devices that run the nonisolating `process` test runtime from sandbox placement. A test stack can allow them with `ALLOW_TEST_RUNTIME_PLACEMENT=true`.
- a211d62: Fix the billing link presence scan so that it no longer skips an organization
  when the instance loses the lease before the lookup of that organization.
- 1190eb1: Use Accounts permissions for OwnSand in shared mode. SandRun uses devices in the same organization without an API key. Direct OwnSand access excludes SandRun sandboxes.
- 11d600a: Reword the errors for a billing link that is in progress or was interrupted.
- 8946215: Reject a Windows root device UNC path with an empty host or share, such as `\??\UNC\server\\`, as `invalid_argument` before a file read or write reaches the guest.
- 06a2edb: The servers now share the selection of the client address for rate limits.
- 7962eef: The servers now share the Connect code classification of their logs and metrics.
- bf17fac: The servers now share the log level name parser of the command-line programs.
  The accepted `LOG_LEVEL` values do not change.
- 0ddeaa6: The two servers now share the limit of their `api_key_prefix_rate_limited`
  warnings. The behavior does not change.
- 91b12a8: Run browser tests for Accounts, OwnSand, SandCrew and SandRun against each console's API and an isolated Postgres database. Share the test runner and reuse the Accounts and SandRun fixtures outside Go tests.
- 2949d27: Move the enrollment token handlers to their own file. The behavior does not change.
- 22be5a3: Move the sandbox pause and resume code to its own file. The behavior does not change.
- cdb456c: Move the snapshot export code to its own file. The behavior does not change.
- a2d6618: Update `github.com/jackc/pgx/v5` to 5.14.0 (GHSA-w722-7wvf-5whx,
  GHSA-xj8m-whmx-jxhc, GHSA-6h54-xp68-7vc5).
- 0d95751: Update the container base image from Debian 12 to Debian 13.

## 0.6.3

### Patch Changes

- acbbff1: Place new sandboxes using available host memory, CPU usage and local admission settings. Bind device enrollment to the selected organization.
- f76a9b0: Complete the message for a sandbox with too many labels: `invalid labels: must have at most 32 entries`.
- b7c44fa: Refresh agent release policy from the signed distribution manifest.
- c2c44a1: Share the CORS handling of the OwnSand, SandCrew, SandFlow and SandRun APIs. The responses do not change.
- 910f5eb: Move agent command results and agent update decisions out of the agent channel file.

## 0.6.2

### Patch Changes

- 27cf91b: Build with Go 1.26.12, which fixes GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in the standard library.
- c9cfd6d: Update `golang.org/x/net` to v0.64.0 (GO-2026-7051, GO-2026-7052).

## 0.6.1

### Patch Changes

- 6476469: Keep the billing ownership of a paused sandbox when a delayed fence result arrives while the control plane retires a caller pause that never reached the device or that the device rejected, so billing still resumes the sandbox after recovery.

## 0.6.0

### Minor Changes

- c594c56: Add `AgentVersionPolicy.revision`, an ordering token that the control plane increments when it changes the agent version policy, so the console keeps a newer policy with the same update time when a delayed save response arrives.

### Patch Changes

- cf70869: Follow same-origin billing redirects that spell the same TCP port differently, for example with a leading zero.
- 5f1b80a: Name the billing service Delino Accounts in the `BillingService` errors, the `billing_unlink_pending` log record and the help text of the `ownsand_billing_pending_unlinks` metric.
- cdde086: Return lowercase sandbox IDs in the state report and sandbox update acknowledgements on the agent channel, also when the agent sends uppercase hex.
- 5fae194: Record a snapshot copy only for an import result with the matching result variant.
- 79fedf4: Return the new API key secret when the database commit reply of `CreateApiKey` is lost.
- baf80fd: Return `resource_exhausted` with a retry delay when the per-client rate limit denies a failed API key validation.
- 92cc867: Start peer-session retention when the control plane receives the answer, not when it accepts it.
- 7b72b45: Stop startup when `R2_ENDPOINT` carries URL user information. Signed snapshot URLs that devices receive carried it. Remove user information from the endpoint before you upgrade.
- d5b5440: Check the membership of a user again immediately before a new relay stream opens. A membership that ended or changed while the admission waited can no longer open a stream.
- 60aeae8: Reject port zero in `RELAY_ORIGIN` at startup.
- 4c79f53: Keep relay grant replacements within the limit of 32 grants per principal. When an agent accepts a replacement without ending the old grant and no slot is free, `AuthorizeRelay` now fails with `resource_exhausted` and a retry delay.
- 8aefe3f: Keep a pending snapshot unchanged when a device reports a snapshot state that the control plane does not know.
- de75309: Confirm the instance lease in the database before an agent channel is admitted. An instance that resumes after a host suspend no longer accepts channels after its lease expired or moved to another instance.
- 450f4ea: Return the committed enrollment token and its secret from `CreateEnrollmentToken` when the database commit reply is lost.
- f28aed4: Keep the billing pause ownership of a sandbox when the control plane receives an agent's rejection of a caller pause but fails to record it. Billing can then resume the sandbox after recovery.
- 0ca28b7: `OpenSession` now always reports that the agent channel closed when the channel closes before the final decision. Before, the message could instead say that the session ended before it opened.
- 57bc685: Revoke a session or relay grant again when an agent reports that it set one up after the control plane ended it, so the agent does not keep peer state or a grant slot for it.
- 9773573: Check the owner role before the target user ID in `TransferOwnership`, so a caller who is not the owner gets `permission_denied` also for a malformed target.
- 27aeee2: Fail startup instead of hanging on a `STUN_URLS` entry with text after a bracketed host.
- c8b236f: Keep R2 clean-up jobs retryable when the storage endpoint redirects an object deletion.

## 0.5.1

### Patch Changes

- d8d087b: Keep a device `ONLINE` when its agent channel registers while the offline sweep writes. The sweep now holds the device fences from the final channel snapshot to the end of its update and sets a device back to `ONLINE` when a registration waits for it, so the device does not report `OFFLINE`, and its sandboxes do not report `UNREACHABLE`, because of that sweep.
- b76a717: Check the import assignment again when a snapshot download grant is queued for an agent, so an import whose wait expired while the grant waited for room in a full outbound queue gets a `failed_precondition` grant without URLs instead of the signed URLs.
- 906367c: Log the status that the client received for a relay request whose body Connect rejected. The `rpc` and `relay_rpc` records of a body that cannot be read or decoded now carry the Connect code, such as `invalid_argument` or `resource_exhausted`, and no longer record `canceled`.
- fcc7028: Apply a sandbox entry of the epoch that the agent announced last even when that epoch sorts below the stored epoch, so an agent that recovers from lost state after a backward clock step can end its sandboxes and release their reservations.
- 18ae6fc: Return the invitation and its one-time secret from `CreateInvitation` when the database commits the creation but the commit reply is lost. The handler now confirms the commit outcome of the attempt before it reports an error, so the caller no longer needs to revoke a stranded invitation and create another.
- 7fca88b: Reject a billing status page whose `next_sequence` differs from its highest returned sequence (or from the request cursor on an empty page), so the status poll never skips statuses.

## 0.5.0

### Minor Changes

- ae8ea91: Pause a sandbox to the device disk. On a device that offers it, `PauseSandbox` saves the memory of the sandbox and stops its VM. The paused sandbox then uses no vCPU and no memory of the device, does not block an agent update, and is still `PAUSED` after the agent restarts. Its disk allocation includes the saved memory. `ResumeSandbox` reserves the vCPUs and memory again and fails with `unavailable` when the device has no room; the sandbox then stays paused. A saved state that cannot be restored ends the sandbox with the new end reason `RESTORE_FAILED`. The billing suspension uses the same pause. The agent offers the pause with `OWNSAND_AGENT_MEMORY_STATE_PAUSE=true`; it is off by default.

## 0.4.0

### Minor Changes

- 2a3f37f: Accept a sandbox create without `max_ttl`. The sandbox then has no maximum lifetime and ends only by a delete, its `idle_ttl`, a device removal, an organization deletion or a failure. `idle_ttl` stays required and is at most 7 days without `max_ttl`. The control plane places such a sandbox only on a device whose agent supports it. A sandbox without `max_ttl` can hold a pending agent update until it ends.

### Patch Changes

- ebae71d: Log each migration that a startup run committed, also when the read of the final schema version fails afterwards.
- cf9dd62: Log the acknowledgement duration (`duration_ms`) in the `relay_grant_ack` record for a relay grant that the agent acknowledges.

## 0.3.1

### Patch Changes

- fadd00c: Say that no billing account is linked, not that a payment is missing, when a suspended organization has no linked billing account.
- f8aa85e: Return the caller's own cancellation or deadline status when its context ends during a shared Logto signing-key lookup, even when the shared fetch has already failed, so the request no longer logs a false `auth_rejected` record.

## 0.3.0

### Minor Changes

- ea7382b: Add `Device.limits_revision`, an ordering token that the control plane increments when it changes the device limits, so the console keeps newer limits that a read observed when a delayed save response arrives.

### Patch Changes

- d96a383: Bound the wait for background workers during shutdown. A worker that does not stop, for example one blocked on a log output that takes no data, no longer holds back the HTTP drain: after 15 seconds `ownsand-api` logs `worker_stop_timeout`, continues the shutdown and exits with status 1.
- 027964a: Stop a usage report pass that began before a lease handover from sending batches in the new lease period, and check the lease again after 10 seconds when the instance loses it during a report.
- 3c79b8a: Check the remaining logical disk capacity of a device without adding the stored allocation to the requested disk. Before, a sum beyond the signed 64-bit range wrapped negative, and the scheduler could place a sandbox on a device whose disk capacity was already held. Such a request now gets the transient `unavailable` result.
- 2d6b2a6: Return `unavailable` and log the upstream failure when a gateway refuses a repeated billing link with an HTTP error that carries no Accounts RPC status. An explicit Accounts rejection keeps its status.
- 65f4bfc: Close agent channels on lease loss before writing the `lease_lost` warning, so a blocked log output does not keep agents connected to the former lease holder.
- 370c2e4: Describe the usage outbox depth and report lag metrics by the supported-meter rows that lack a local acknowledgement.
- de84590: Return `unavailable` from `PauseSandbox` and `ResumeSandbox` when the agent confirmation is delivered after the confirmation deadline.
- aa2a87c: Do not count a relay stream rotation as a Class A call when the caller cancels while the server closes the stream and no final event was sent.
- 000aa68: Group HTTP server error reports from scoped IPv6 clients (for example `[fe80::1%eth0]:51234`) into one issue by replacing the address and port with `<addr>` in the grouping key.
- 9af88c1: Keep the configuration as the first message of an agent channel when a device removal arrives during the initial configuration send. The clean-up command and the close now follow the configuration, and a failed configuration closes the channel without a clean-up command.
- 0106365: Keep every log attribute in error reports, with the value that the log shows. Attributes whose names contain a dot no longer overwrite grouped attributes (the report key now writes such a dot as `\.` and a backslash as `\\`), durations, times, lists and objects keep their JSON form, and a value such as NaN no longer removes all attributes from the report.
- 8a981ab: Keep the device memory allocation queries readable when active legacy reservations together exceed the largest signed 64-bit value. `GetDevice`, `ListDevices`, device limit updates and sandbox placement now report that maximum instead of failing with a numeric overflow, and placement treats the affected device as having no remaining memory.
- bf3256e: Keep the export owner device when an earlier release retries a snapshot export on the same imported copy. Before, the retry could remove the owner when the original device was gone, and the copy could not get upload URLs.
- 8e74fd0: Keep a snapshot and its templates when its original device reconnects without it but another device holds a registered imported copy. The server detaches the missing original instead of deleting the snapshot. An export attempt that ran on the missing original fails, so you can retry it on the other device.
- e26b86f: Keep server telemetry shutdown bounded when standard output stops taking data. A failed shutdown now waits for its `telemetry_shutdown_failed` record only until the shutdown deadline, plus at most 100 milliseconds, instead of waiting for as long as the write is blocked.
- 72943d4: Keep the record of an undispatched caller pause when an invalid agent result settles nothing, so that billing keeps its pause ownership and can resume the sandbox after recovery.
- 89e7639: Make `RevokeInvitation` lock the caller's membership and read the caller's role again before it revokes an invitation. A removal or demotion of the caller that commits first now rejects the revocation with `not_found` or `permission_denied` and leaves the invitation and its audit events unchanged.
- ee66618: Log `billing_unlink_retry_load_failed` when a retry batch cannot load the due billing unlinks, instead of discarding the error.
- 965197a: Log `attempts: 0` in the `organization_mutation_commit_recovery` record when PostgreSQL rejected the COMMIT of a DeleteOrganization or TransferOwnership transaction, so that a consumer can tell zero audit reads from a missing value.
- e1fb99f: `AuthorizeRelay` no longer returns a relay grant of a replaced agent channel. A retry after a channel replacement gets a new grant on the current channel, or fails with `unavailable`.
- 198795a: Report an organization create as successful when it committed, even if the owner deleted the organization before the lost `COMMIT` reply was resolved.
- bbde27d: Record the `ownsand_data_path_signaling` counter for each successful `OpenSession` (`PEER_TO_PEER`) and `AuthorizeRelay` (`RELAY`) call, labeled by RPC and `DataPathTransport`, so operators can compare the signaling transports in metrics as well as in logs.
- 13f2071: Record an error report delivery that ends with any non-2xx response, and give a
  delivery that gets no response the `transport` error class.
- c3ca470: Stop at startup when `OTEL_RESOURCE_ATTRIBUTES` has an empty attribute key or a value that is not valid UTF-8 after percent decoding. Before, the server started and silently lost the entry or the resource metadata series.
- 8fdfeef: Return `unavailable` from OpenSession when the agent channel closed before the server accepted the signaling answer, instead of returning a session for a closed channel.
- 491ff5e: Relay `ReadFile` and `WriteFile` requests that do not fit in one relay frame, for example because of a very long path, now fail at once with `invalid_argument` instead of `deadline_exceeded` at the request deadline.
- 458cee5: Reject ordinary processing instructions before the R2 listing root element.
- 05610d7: Reject a configured browser origin that has an IPv6 address without brackets (for example `https://2001:db8::1:8443`), even with `GODEBUG=urlstrictcolons=0`, instead of reading the last group as a port. Write the address in brackets.
- f190cf0: Keep the result of a completed audit lookup when OwnSand reconciles an organization deletion or ownership transfer whose COMMIT outcome is unknown. A failure that ends the read-only recovery transaction no longer turns a committed mutation into an internal error that skips its device removal notifications and immediate billing unlink, and it no longer hides a rolled back mutation behind an unresolved outcome.
- 556cdc3: Retire a pending usage flush batch that reaches the flush receipt retention (minus a 1-hour safety margin) with a `billing_usage_flush_batch_expired` error log instead of applying it again, so a committed batch whose acknowledgement was lost and whose receipt the janitor deleted is never counted twice.
- 24d51ea: Retire the marker of an automatic billing resume that the agent queue rejected when the immediate marker clear also fails. The next eligible pass on the same instance clears exactly that command ID and sends one fresh resume, also for an agent without resume fence support.
- a86a856: Delete a detached snapshot, and the templates that reference it, when failed export verification removes its last backing. A snapshot with a registered copy stays. A snapshot also stays while a sandbox is being created from it, and it is deleted afterwards if no copy results. Records that an earlier release left without any backing are deleted on the first verifier pass after the deployment.
- 0ddee1d: Retry the settlement of an automatic resume result after a transient database error, so that a result that the agent sends once does not leave the resume pending.
- 24a69db: Return no deadline error when server telemetry shuts down again after the error
  reports were sent. A repeated or overlapping shutdown with time left no longer
  writes a `telemetry_shutdown_failed` record with the `deadline_exceeded` class
  for them.
- c801111: Judge a relay acceptance or terminal reply by the time the connection received the frame, not the time that connection bookkeeping finished. Before, a reply that arrived before the acceptance deadline could end `Exec`, `AttachExec` or `ReadFile` with `unavailable` when the bookkeeping lock delayed its processing past the deadline. A reply received at or after the deadline still expires.
- 854b769: Keep STUN serving when packet information is unavailable and the log sink is stalled. The `stun_pktinfo_unavailable` warning no longer delays the fallback path or keeps the process from shutting down.
- 198795a: An organization create that fails before `COMMIT`, for example on a lost database connection, returns its error without a commit-outcome lookup or a misleading recovery log.
- 5cef4f3: Stamp the device removal tombstone after the wait for the control event delivery lock, so that a removal or an organization deletion that waits for the lock at commit no longer shortens the 1-year tombstone retention.
- 665942a: Stop error reports when server telemetry shuts down. A shutdown that reaches its deadline or is canceled now cancels the report request in flight and sends no other report, and loggers that the server created earlier no longer submit reports after the shutdown starts.
- 7be5e64: Stop continuous profiling once when server telemetry shuts down more than one time. A repeated shutdown no longer waits for its whole deadline on the stopped profiler or leaves a goroutine behind, and overlapping shutdown calls no longer crash the server.
- 3b84e99: End the usage report pass when the retry time of a report rejected for the balance lower bound cannot be saved, instead of sending the same report again in that pass.
- bc6b154: Return the same status in the response and in the `relay_rpc` and `rpc` log records when a relay call ends before its handler runs and the call deadline passes while the request gate closes the stream, because the gate now decides the cancellation status once, before it claims the call.
- f33dc60: Verify the exports that a verifier pass already claimed when a later claim chunk finds the lease ended, instead of delaying them to a later pass.

## 0.2.0

### Minor Changes

- 3eb51c1: Push continuous CPU and heap profiles to Grafana Pyroscope when `PYROSCOPE_SERVER_ADDRESS` is set. An empty `PYROSCOPE_SERVER_ADDRESS` keeps profiling off. `PYROSCOPE_CF_ACCESS_CLIENT_ID` and `PYROSCOPE_CF_ACCESS_CLIENT_SECRET` set the optional Cloudflare Access service token that the uploads send, and `server_started` records `continuous_profiling`.

### Patch Changes

- 50240d6: Return the context error from the shared retry backoff sleep when the context has already ended, including for zero and short delays.
- c9954aa: Close the PostgreSQL session of the migration lock connection when the advisory unlock fails, so a pooled session never goes back to the pool while it holds the lock.
- 2eb03c0: Keep exponential backoff delays positive when `Max` is omitted or not positive. A nonpositive `Max` now means no cap, so each step doubles with jitter and saturates at the largest duration instead of alternating with zero.
- f834cfb: Log a classification and the HTTP status instead of the error text when a Logto JWKS fetch fails, so the record no longer contains the configured URL, its query values or the key set file path.
- 6e48af7: Cancel the name lookups and dials of the database pools that are still running when a failed startup or a shutdown closes them, so a stalled resolver or database endpoint no longer holds the process for the connect timeout.
- 8fbb066: Count and log each usage row that a reporter acknowledges before a rejected report in `ownsand_billing_usage_reports_total` and `billing_usage_reported`, with a new `unavailable` result because the rejection carries no per-row Accounts result, and report the rows that the attempt actually acknowledged in `acknowledged_before`.
- 68e6312: Wait for a CreateOrganization COMMIT that is still settling before the commit recovery reads the organization row, so a delayed commit returns the original organization instead of an error.
- 5c3e18a: Delete a detached snapshot without a verified export, with its templates, when a state report omits its last registered copy, as the removal of that device does.
- 777d181: End the snapshot download eligibility of an import when its wait expires or the server accepts its terminal result, instead of when the waiting goroutine clears it.
- 41cfb36: Fail the export of a snapshot whose owner device is the removed device when the export row has no owner device, so a surviving imported copy can retry instead of the export staying `EXPORTING` without an owner.
- efb5a98: Return `failed_precondition` for a create on a macOS device whose complete capability report shows a failed virtualization entitlement check, instead of `unavailable`.
- aa3bcc7: Preserve the billing pause when a caller pause was never sent, and fence the deferred delete enqueue at the confirmed lease deadline.
- 09d3db2: Report a canceled or expired context that ends while the final R2 listing page is processed instead of returning a successful listing.
- 54fa789: Record the code of an explicit Connect error in the RPC log, even when the error wraps a context error or carries the unknown code.
- d167491: Keep the agent channel connected and run no claim recovery when PostgreSQL confirmed that the commit of a snapshot export claim failed.
- 3a7c10a: Keep the live relay connection registered and open when a replacement is canceled while its channel generation is checked.
- 0112f5e: Log STUN send failures through a bounded queue so that a stalled debug log sink no longer stops the STUN receive loop or delays shutdown.
- 0c10363: Record the snapshot-deleted control event for the removed device when its removal deletes a detached snapshot whose last copy it held.
- b24dd4e: Measure the lease takeover check and the written expiry after the instance holds the advisory lock, so an incumbent that expired during the wait is taken over on the first attempt.
- 85a2575: Count a Connect relay stream as a Class A call only after the server wrote the complete OK end-of-stream status.
- b0b19ae: Keep a committed delete intent of a sandbox whose create command was never sent (a send error before the queue, an expired import wait or a rejected import) for delete reconciliation, instead of overwriting it with `CREATE_FAILED`.
- 07c86b4: Keep the nanosecond expiry remainder of a sandbox create key equal to the creation remainder of its sandbox when a release from before the remainder column writes or replaces the key.
- 3bc3d17: Read the billing phase after the sandbox row lock wait when the scheduled billing pass records an automatic resume, so a suspension that commits during the wait no longer records a resume marker or sends a resume, even when the database session default isolation is Repeatable Read.
- a75888b: Read the export state, the copy list and the export manifest of the source snapshot from one committed read after the placement device locks, so a create no longer imports from a manifest that the export verifier already deleted.
- cd83ec6: Reject a scheduled billing command whose publication reaches the hub after its lease period's confirmed expiry, so it queues no envelope after the lease ended.
- 0ace042: Log the terminal export event once when the commit reply of an export result is lost, instead of logging the retry of the committed result as a stale result.
- 99a6762: Reject a Windows host placement for a request of the largest signed 64-bit memory with `failed_precondition`, because Hyper-V rounds it up out of range.
- 6c7f708: Reject Unicode whitespace at the edges of a `CORS_ORIGINS` entry at startup instead of silently trimming it, so a malformed origin no longer loads as an altered origin.
- 013b7c7: Stop startup when the host of `ACCOUNTS_API_ORIGIN`, `LOGTO_ISSUER`, `LOGTO_JWKS_URL` or `LOGTO_TOKEN_ENDPOINT` contains Unicode whitespace or a control character, with an error that names the setting and omits the value.
- 85cf2e5: Reject a relay `WriteFile` result that the handler processes at or after the absolute call deadline with `deadline_exceeded`, even when the call context timer has not ended the context yet, so a late result is no longer counted or answered with success.
- db01447: Return deadline exceeded instead of canceled when a request deadline expires before the agent relay connection registers.
- 4807e31: Add migration 0028 that gives a delivery ID to control events that migration 0006 left without one when a previous-release writer committed an event while the upgrade ran under the `REPEATABLE READ` default isolation level, so the lease holder delivers them and the janitor can delete them.
- e83cb34: Report a database connect timeout as an internal error in the log while the request is still live, instead of mapping it to a request deadline.
- bb35d04: Restore default signal handling when the first termination signal arrives during a drain that a public or metrics listener failure started, so a second signal force-stops the process.
- 1cffe4d: Report a listener Close error in the server exit error when a permanent Accept error on the public or metrics listener starts the shutdown.
- 319214e: The control plane keeps the physical disk deduction of a `CREATING` base-image sandbox until a capability report lists the sandbox in the new `disk_setup_complete_sandbox_ids` field, which the agent captures before it measures the free disk. The first `CREATING` update, a full state report and a free-disk sample taken before the disk setup no longer release it, so overlapping creates cannot be admitted against the same free disk. A report without the field keeps the deduction.
- f669b31: Retry a database transaction after pgx reports a closed connection while it reads the reply, which pgx 5.13 no longer marks as safe to retry.
- 024bc65: Retry export verification, instead of deciding on it, when an R2 listing reports one key with different sizes.
- 98f7277: Return the stored `join_time` from `AcceptInvitation`. The response used the clock reading, which has nanosecond precision, while `ListMembers` and `UpdateMemberRole` return the microsecond value that the database keeps, so the same membership showed two different join times.
- b8f0001: Limit the pause and resume commands that one suspension pass runs for one organization to 4 of its 8 slots and start the commands of the organizations in turn, so organizations whose agents do not answer a pause can no longer delay the pauses and resumes of other organizations.
- 35df4ff: Stop sending a queued relay request frame whose forwarding deadline passed or whose request context ended before the connection writer reached it, so the expired frame no longer reaches the agent or counts as egress.
- 88def90: Start the first-sight export verification delay of a legacy export at the claim that first observes it instead of at the start of the verifier pass.
- f3fdd39: Stop logging a janitor job failure for the error a job returns because the worker context ended, and do not read the control cursor after cancellation.
- 9478d6a: Check the alphabet and the decoded length of an API key, enrollment token, invitation secret and device session credential before hashing it or looking it up, so a value with embedded line separators or non-canonical trailing bits is rejected without a database lookup.
- 954628b: Fail a usage report response whose echoed window start is missing or an invalid timestamp, so the report is retried instead of acknowledged.
- e25f133: Validate relay control frames on stream 0 before they change the pending echo or the negotiated frame kinds, and discard a rejected frame without closing the connection.
- 8fbb066: Acknowledge the usage rows before a rejected report only when accounts-api names the balance lower bound as the rejection reason; an unspecified or unrecognized reason now retries the whole batch with the original error and acknowledges nothing.
- a11276d: Wake the lease expiry watcher when the instance acquires the lease, so that a new ownership period with little time left ends at its confirmed deadline instead of after the watcher's current poll sleep.
- 7e45f94: End a relay send that waits for agent credit with a stream-closed error as soon as its stream closes.
- 5e97ef8: Treat a Windows guest disk above the 64 TiB VHDX limit as a permanent placement failure and reject it on the Windows agent before any disk is copied or grown.
- a6bf45e: Accept a billing account page token of up to 2732 characters in `ListLinkableBillingAccounts`, so a user with a long ID can open the next page.
- ebf3f93: Check the billing phase again when a relay stream is admitted, so a suspension that becomes effective while the stream waits for its turn or for outbound queue room rejects the stream before the stream open frame is sent.
- 0905201: Reject an empty bracketed host such as `[]:80` in `ADDR`, `STUN_ADDR` and `METRICS_ADDR` at startup, because it silently bound all interfaces like `:80`.
- 117eaea: Fail an R2 object listing page that has non-whitespace text before the `ListBucketResult` root, so export verification and clean-up retry instead of trusting a malformed page.
- b892480: Reject an internationalized hostname in its Unicode spelling in browser origin settings at startup and ask for the Punycode spelling, because a browser sends the Punycode form in the `Origin` header and a Unicode origin never matched it.
- 1cf245f: Bound the exporter cleanup after a failed telemetry initialization to the shutdown timeout, so a metrics collector that does not answer no longer delays the startup error.
- 1cf245f: Let each concurrent telemetry shutdown call return at its own deadline instead of waiting for the export of another call.
- 1cf245f: Keep the global OpenTelemetry error handler as it was when telemetry initialization fails, so later SDK errors no longer go to the writer of the failed attempt.
- 63abaa7: Fall back to the generic OTLP endpoint when the logs endpoint override has an explicit port outside 1-65535.
- 1cf245f: Stop the error report client when its shutdown flush times out or is canceled, so the SDK releases its workers, and return when the shutdown deadline passes.

## 0.1.0

### Minor Changes

- b5de67b: Add the optional `DIRECT_DATABASE_URL` setting. When it is set, the server opens a second pool on it for the sandbox ordering locks and startup migrations, and `DATABASE_URL` can point to a transaction pooler such as PgBouncer. To use PlanetScale PgBouncer, set `DATABASE_URL` to the PgBouncer endpoint on port `6432` and `DIRECT_DATABASE_URL` to the direct primary endpoint on port `5432`. The `pool_max_conns` of `DIRECT_DATABASE_URL` bounds the ordering locks of an instance. Without `DIRECT_DATABASE_URL`, the server uses `DATABASE_URL` for everything, as before.
- f574a2f: Enforce billing for every organization: an organization without a linked `delino-accounts` billing account, or whose billing account is in non-payment, cannot create sandboxes, snapshots, templates or enrollment tokens, resume sandboxes, export snapshots or enroll devices (`resource_exhausted` with the billing reason `ACCOUNT_REQUIRED` or `BLOCKED`), and after 3 days its running sandboxes are paused and exec, file transfers, data channel sessions and relay grants are rejected too (`SUSPENDED`); a confirmed recovery resumes only the sandboxes that billing paused. Existing organizations are blocked from the deployment until their owner links a billing account. Add `BillingService` (billing status, this month's usage, the linkable billing accounts, link and unlink). Ownership transfers and organization deletions remove the link. Statuses come from usage report responses and a 1-minute poll of `accounts-api`; a linked organization whose status is more than 1 hour old is allowed by the RPC gates. New metrics: `ownsand_billing_organizations`, `ownsand_billing_status_poll_failures_total` and `ownsand_billing_pending_unlinks`.
- 428240c: Meter billable usage and report it to `delino-accounts`: relay egress, exported-snapshot R2 storage, and Class A and Class B RPCs are counted per organization and 5-minute window, sealed into a Postgres usage outbox with their micro-USD amounts, and reported with `ReportUsage` through a Logto machine-to-machine token, with retries until `accounts-api` accepts them. New settings `ACCOUNTS_API_ORIGIN`, `LOGTO_TOKEN_ENDPOINT`, `ACCOUNTS_M2M_CLIENT_ID`, `ACCOUNTS_M2M_CLIENT_SECRET` and `METRICS_ADDR` (internal Prometheus listener with the report lag and outbox depth); without the machine-to-machine credential, usage stays in the outbox and the reporter is idle.
- fb640d1: Record the billing metrics and logs with the OpenTelemetry SDK. `GET /metrics` on `METRICS_ADDR` keeps the same metric names and labels. The Go runtime metrics now use the OpenTelemetry names (for example `go_goroutine_count`), and the `process_*` metrics are removed. When `OTEL_EXPORTER_OTLP_ENDPOINT` is set, the server also exports the metrics and log records over OTLP/HTTP, for example to self-hosted Grafana, with the headers from `OTEL_EXPORTER_OTLP_HEADERS`.
- 142a930: Serve the relay host `ownsand-relay.api.delino.io` next to `ownsand.api.delino.io` from the same deployment. `AuthorizeRelay` returns the new `relay_origin` field from the `RELAY_ORIGIN` setting, so that callers send their relay streams to the relay host, which has no HTTP proxy. The default STUN URL is now `stun:ownsand-relay.api.delino.io:3478`.
- 3f4a823: Send each log record at error level or above to GlitchTip as an error report when `SENTRY_DSN` is set. An empty `SENTRY_DSN` keeps error reports off. `SENTRY_ENVIRONMENT` and `SENTRY_RELEASE` name the environment and release of the reports, and `server_started` records `error_reports`.

### Patch Changes

- 8008934: Abort stalled initial database pool connections when the database closes or startup fails, so shutdown returns promptly.
- a2ca2b6: Answer STUN binding requests on a wildcard UDP listener from the address that the request was sent to, so a host with several addresses sends the response from the contacted address.
- 18a4fe4: Limit control event cleanup to the lease holder's initialized in-memory delivery cursor. Previously, every instance ran cleanup by age alone. Cleanup now runs only on the lease holder and can delete rows older than one hour whose delivery IDs are at or below the current cursor. The cursor starts at the lease baseline and advances as the holder handles later events. Historical rows at or below the baseline can age out even if the holder never replayed them. Rows above the current cursor, such as a `delete_snapshot` event still pending during a long database stall, stay even if they are older than one hour.
- 00991f3: Bound each sandbox lookup of a delete event on the control event worker, so a stalled lookup retries instead of blocking other deferred deletes and events.
- 6e4a9a0: Bound the release of the startup migration advisory lock to 10 seconds, so a stalled database connection no longer blocks startup shutdown. A failed release discards the connection, which frees the lock.
- ddc17ac: Bound the response write of a unary relay `WriteFile` call at its call deadline plus a 5-second allowance, so that a blocked response write cannot outlive the documented call deadline.
- 2cbd85c: Stop sandbox ordering-lock waiters from holding session connections and slots. A pause that waits for a busy sandbox now polls the lock, one organization can have a limited number of concurrent pause requests per instance (more return retryable `unavailable`), and the billing enforcer keeps a reserved slot.
- 009fdcb: Return STUN serve results within a bounded wait when the log sink stalls during a stats record.
- edee7cb: End a unary request whose body is not complete 30 seconds after the request started with `deadline_exceeded`, so a client that stalls or sends one byte per second no longer holds a connection indefinitely. The agent channel, the relay connection and the relay RPCs are not affected.
- bf36834: Build Go binaries with Go 1.26.11 to include the latest Go 1.26 standard library security fixes.
- 4b57be6: Store an IPv4 host of each `CORS_ORIGINS` and `WEB_ORIGIN` entry in dotted decimal, as a browser serializes it in the `Origin` header, so `http://127.1:3000` matches `http://127.0.0.1:3000`. A host whose last label is a number but that is not a valid IPv4 address, such as `1.2.3.4.5`, now stops the server at startup.
- 4b57be6: Store an IPv6 host of each `CORS_ORIGINS` and `WEB_ORIGIN` entry in the compressed lower-case form that a browser serializes in the `Origin` header, so `https://[0:0:0:0:0:0:0:1]:443` is stored as `https://[::1]` and matches the preflight from `https://[::1]`. An IPv6 address with a zone, which browsers reject, now stops the server at startup.
- 323075e: Treat the uppercase and lowercase spellings of a UUID v7 request field as one identifier in every handler: R2 clean-up prefixes, sandbox placement, create idempotency, relay grants, agent commands, audit targets and responses now use the lowercase text. An `exec_id` and the `operation_id` of an `EXEC` or `ATTACH_EXEC` grant stay lowercase-only.
- 0037dcf: Cap the snapshot export part size at the Cloudflare R2 single PUT limit of 5,363,466,240 bytes.
- 43339d9: Report missing snapshot export parts before size mismatches. The verification log identifies the first missing part by part number.
- d584de4: Log a create admission deadline that passes after a successful snapshot import as a create send failure instead of an import timeout, so only an expired import flow reports `import_timeout_create_failed`.
- b19c86a: Remove local snapshot copies that finish after deletion so the device can reclaim the space without reconnecting.
- 6fb207e: Clear pending billing resume IDs when device removal or organization deletion ends a sandbox.
- c1cc610: Close the agent channel of an unsent export claim only while it is still the current channel, and report whether it closed from that same check.
- 55077c0: Close an idle relay connection at the receive deadline, 90 seconds after the last complete inbound frame, and no longer up to ten seconds later at a periodic check.
- 246bef3: Confirm on-time relay transport sends before recording usage so slow accounting cannot cause a forwarding deadline error.
- 44d03d9: Show the exact allocated vCPUs of a device, including totals above 2147483647, from the new 64-bit allocation field, and fall back to the 32-bit count when the server does not send it.
- 75c3fbb: The OwnSand API adds the strict `ReplaceDeviceLimits` RPC. It replaces all four limits together, requires all four fields, and preserves an explicit zero for vCPU, memory, or disk.

  The `ownsand device set-limits` command and the console's device settings use this RPC to save limits. The console reports missing limits before sending a request. The generated TypeScript bindings expose `ReplaceDeviceLimits` on `DeviceService`.

- 37f466f: Keep processing other due R2 clean-up jobs in the same pass when one job fails to settle in the database.
- 14b8bd9: Return the caller's context error, and count no Class A call, when a relay stream rotation ends while the caller cancels or its deadline passes during the stream close.
- 7ff6f46: Defer only the usage report that accounts-api rejects because the billing account balance would fall below its minimum. The reporter acknowledges the reports before it, sends the later reports without it, keeps the rejected outbox row with its original key and amounts, and retries it with bounded back-off until accounts-api accepts it.
- 0ce1d50: Deploy `ownsand-api` to the shared VPS at `https://ownsand.api.delino.io`. The Caddy route proxies HTTP/2 without TLS (h2c) to the container, and the VPS publishes UDP port 3478 for STUN.
- 6c78575: Keep the shared Logto key set refresh independent of the request that triggers it, so a canceled request no longer blocks valid requests during the refresh cooldown.
- a7d36d1: Discard a lease renewal result that arrives after the lease workers stopped, so shutdown cannot acquire or extend the lease.
- 48906c8: Drain active public requests and finish usage metering after a permanent public or metrics listener failure. Preserve the listener error in the exit log.
- ad39217: End the wait for the relay writer with `unavailable` when the stream closes during forwarding, for example at the receive queue limit, instead of waiting for the forwarding deadline and returning `deadline_exceeded`.
- b25b678: Keep a relay frame that arrived inside the idle interval from closing the agent connection with an idle error, and end a window update wait on a saturated outbound queue when its stream closes.
- 67d3ee2: Start the OwnSand relay acceptance window when the agent connection finishes sending the request. Honor timely agent replies when caller writes are slow, and end expired admissions with `unavailable`.
- bb24571: Expire sandbox create idempotency keys at the exact nanosecond of creation time plus 24 hours in the lookup, the replacing upsert and the janitor. A new migration stores the expiry nanosecond remainder and backfills existing keys from their sandbox.
- 8ca49ad: Delete a pending session or relay grant revocation when its session expires or its grant stops being revocable, so an agent that never acknowledges it cannot make the lease holder keep the record while the agent channel stays open.
- 9704dd8: Fail a `CreateSandbox` whose create command is not queued while the device channel stays connected. When the request context ends while a full outbound queue holds the send, the server attempts the move to `FAILED` with `CREATE_FAILED` within a bounded database context that does not depend on the request. When the guarded update succeeds, the sandbox is `FAILED` and its reserved capacity is released, instead of the sandbox staying `CREATING` until the device reconnects, and the RPC returns the reloaded failed record. When only the reload fails, the RPC returns the `CREATING` record that it already held while the persisted state is `FAILED`, and a later replay of the same idempotency key returns the persisted state. When the transition cannot be applied, the sandbox stays `CREATING` with its reservation, the server closes the current channel, and reconnect reconciliation ends the sandbox.
- 55a90b0: Return `internal` to a waiting `PauseSandbox` caller when the control plane cannot record the agent's pause rejection.
- d0c9528: Skip delayed device offline writes after the channel's lease period ends.
- 5ce4031: Stop export verification when the control plane loses its lease. The next holder can retry unfinished exports when their existing deadlines become due.
- e77e97d: Keep control event deliveries within the lease period that admitted them and cancel pending delivery work on lease loss.
- 78cacef: Queue sandbox creation and snapshot import only while the original reservation and agent channel are current. Return the stored sandbox state when reconciliation already ended the reservation.
- fa544f8: Export the final OwnSand API failure log to OTLP before telemetry shuts down.
- 861113d: Flush the OTLP log export in parallel with the metrics export at shutdown. A metrics collector that does not answer no longer uses up the shutdown deadline before the queued log records are sent.
- 4bc5a0c: Refuse agent channels until the control event baseline of the lease period is stored, so a sandbox delete or device limits change that commits while the baseline is being established still reaches the connected agent.
- 0e852d8: Guard the lazy initialization of the control event cursor with the cursor generation. A `LatestID` read that the event processor started before a lease loss or reacquisition no longer replaces or clears the cursor that the later lease transition stored, so the lease holder does not replay control events from before its lease period.
- 07abef3: Keep an OwnSand billing unlink confirmation tied to the linked account selected when the dialog opens. The OwnSand protocol bindings add the optional expected billing account ID on the unlink request and the billing account ID on the owner view.
- 1c260e7: Verify that OwnSand API deployment and rollback images can retry pending billing unlinks with unknown accounts before changing the serving route.
- 5658333: Let a Mac whose capability report omits the hardware model of an exported macOS snapshot import it, and prefer a device that reports the model in automatic placement.
- fb8c4f6: Ship `THIRD-PARTY-LICENSES.txt`, the license files of every third-party Go module that the server binary links, in `/usr/share/licenses/<service>/` of the container image. The image build fails when a linked module has no license file.
- b3d229a: Keep the acceptance window of a forwarded request when a large frame received before the window started is recorded after it. An extension never lowers the deadline.
- 5a6433a: Keep the newest billing status confirmation time when a status with a higher sequence updates the same link. An older observation can no longer make the cached status stale.
- ab37e93: Keep a snapshot that another device still holds as a registered imported copy when its owner device is removed, and delete a detached snapshot without a usable export and its templates when its last holder is removed.
- c916dd8: Keep placement retryable when the first capability report of a device failed to persist. A state report no longer creates a partial capability record, and the scheduler treats a record without guest OSes as not reported.
- ddf17d0: Keep a live agent relay connection registered when a replacement connection arrives with an already canceled request context. The canceled replacement is rejected and no longer evicts the connection that can still serve.
- 04a2a69: Keep receiving agent relay frames while the connection writer is blocked and a keepalive echo is pending.
- b7fa38a: Keep the control event cursor that a new lease period stores. A batch of control events that was still in flight when the instance lost and reacquired the lease no longer overwrites the new cursor, and it delivers no further event.
- 9f7b472: Send the replaced relay grant ID from a snapshot taken under the grant registry lock, and free the predecessor's pending-successor link when a replacement acknowledgement does not name it.
- a386082: Keep the relay acceptance-window extension of a large frame when its source stream closes before the receipt bookkeeping runs.
- fa9c48a: Keep the instance lease through a failed renewal until the expire time of its last confirmed renewal, so that a transient database error no longer closes every agent channel. A refusal from the database still ends ownership at once.
- 37cd6d5: Skip Windows hosts for Linux sandboxes with a disk above 2040 GiB and reject such a disk in the Hyper-V runtime before it allocates a disk.
- edee7cb: Limit every request message to 2 MiB after decompression. A unary request whose body exceeds the limit ends with `resource_exhausted` before the authentication interceptor, a `RelayService` request authenticates at its request gate before the body is read, and a streaming RPC ends with `resource_exhausted` when it reads an oversized message, which includes an agent channel. A compressed message within the limit is processed normally.
- c385333: List the enrollment tokens of one page against a single clock reading, so tokens with equal expiry always show the same state.
- 6f38abc: `ListInvitations` now selects the invitations of a page and derives their state from the same time cutoff. An invitation that expires while the page is read stays out of the page or is reported as pending, where before it could be returned with the state `EXPIRED`.
- a8b98a2: Keep the caller's membership locked until commit when an admin or owner changes another member's role or removes another member. A concurrent demotion or removal of the caller now rejects the change instead of committing with a stale role.
- 9054f15: Stop `CreateSandbox`, `CreateSnapshot` and `CreateTemplate` from deadlocking with a concurrent `DeleteOrganization`. Each RPC now locks the organization row (`FOR KEY SHARE`) before it locks any device, sandbox or snapshot row, so a deletion either waits for the create to commit or makes it fail with `not_found` instead of failing one of them with an internal error.
- b471c51: Stop `AcceptInvitation` from deadlocking with a concurrent `DeleteOrganization`. The RPC now locks the organization row (`FOR KEY SHARE`) before it locks the invitation row, so a deletion either waits for the acceptance to commit or makes it fail with `not_found` instead of failing one of them with an internal error.
- 179ce3d: Return `not_found` instead of an internal error when `CreateInvitation`, `CreateEnrollmentToken`, `UpdateAgentVersionPolicy` or `CreateApiKey` waits for a concurrent `DeleteOrganization` of the same organization and the deletion commits. These calls now take a share of the organization row before their insert, as `CreateSandbox` and the other creates do.
- faed7c8: Serialize snapshot deletion with organization deletion before locking the snapshot row, preventing a deadlock when an imported copy is being removed.
- e9c8427: Lock the affected snapshot rows in one order before a device removal deletes its copy rows, so a removal no longer deadlocks with another removal or a snapshot deletion, and keep a snapshot whose export retry runs on a surviving imported copy when the original device omits it from its inventory.
- 54dae6e: Check the locked membership role before allowing an administrator to update their own role.
- 3206199: Log one `signed_url_denied` warning for a signed URL request that the server refuses before the signing transaction, so a missing storage configuration or an invalid request no longer skips the denial event.
- 8d68ae0: Log the export failure that a device removal or organization deletion causes only after the transaction commits.
- aa8d7f1: Log the epoch rejection warning and close the channel with the first-report cause when the first page of a paged initial state report has an invalid epoch.
- 77e5e3b: Add the `Timing.SandboxWaitPoll` field for the fallback poll interval of the sandbox wait. The default stays at one second.
- 92eba51: The expiry returned with a signed part URL now equals the signing time plus the lifetime encoded in the URL. When the signing clock had a fractional second, the returned expiry could be up to one second later than the expiry the storage service enforced.
- 68a2b20: Return `canceled` or `deadline_exceeded`, the status that the relay gate logs, when a relay RPC handler finds its call already released because the caller context ended, instead of `internal`.
- 8288a99: Trim ASCII whitespace around OTLP log endpoints and use the generic endpoint when the log override contains only ASCII whitespace.
- 837019c: Send no billing pause command for a sandbox that a caller already paused while the billing pass waited. Release a caller pause marker that never reached an agent, after a lost write acknowledgement or a queue rejection with a transient clean-up failure, so billing's resume is not blocked.
- d12b919: Publish the Exec send test probe's enqueue time at queue insertion, before the writer can publish the send time. Production frame handling is unchanged.
- c949efb: Order the lease release after an acquisition that is still settling in the database, so a draining instance leaves no lease row that blocks its replacement.
- d3ad3d2: Lock the device rows of an organization before organization deletion removes the first device, so a snapshot import result that arrives during the deletion no longer deadlocks with it.
- bc6e9bf: OwnSand continues polling billing statuses after cleanup takes over an expired billing link attempt. A failed unlink stays scheduled for retry, and a late reply cannot restore the link.
- c20659c: Keep the current agent channel open when a replacement is canceled before registration. Deliver timely session answers while an earlier command result is still being applied.
- a370872: Return `resource_exhausted` when an oversized agent channel request interrupts initial configuration.
- 6c71f75: Allow OwnSand devices with large retained snapshot inventories to reconnect. The control plane assembles the complete report before it reconciles inventory or makes the device eligible for placement. Deploy the control plane before the agent.
- dc49f4a: The agent channel handler now aborts a blocked transport write right after the writer drain timeout, before the device offline update. Before, it aborted the write only after that update, so an offline update that waited for the device row lock kept the blocked write, the handler and the outbound queue until the lock was free.
- da05ecd: Admit each deferred sandbox and snapshot delete only while the captured lease period still holds the confirmed lease, so no delete is enqueued after the lease deadline before the loss callback runs.
- 2a0e4d7: Apply billing statuses from accepted usage reports when the local outbox acknowledgement fails.
- c5e0172: Return `not_found` instead of a billing `resource_exhausted` error when a billing-gated RPC races with the deletion of its organization and the deletion commits between the authorization and the billing check.
- 4e7b4dc: `LinkBillingAccount` now records a durable link attempt before it calls `delino-accounts` and records the link in a second transaction. Before, it called `delino-accounts` inside the transaction that records the link, so a lost response or a failed local commit could leave an active billing link without any local trace. An unconfirmed attempt is now removed by an explicit unlink, an ownership transfer, an organization deletion or the status worker, and an authorized retry of the same billing account links again. A rejected link leaves no record and sends no unlink. Migration `0010_billing_link_attempts.sql` adds the nullable columns `link_attempt_id` and `link_call_deadline` to `billing_pending_unlinks`.
- b7455c0: The billing status poll of the lease holder now starts every `Poll` interval (1 minute). Before, the interval ran from the end of the previous poll and was checked only at each 10-second step, so a poll that ended after its step began, and a step that ran a few milliseconds early, stretched the interval to 70 seconds.
- 0646e31: Bound database waits after an OwnSand billing link attempt commits. If synchronous cleanup expires, the saved attempt remains available for reconciliation.
- d271d20: Give the billing unlink after an organization transfer or deletion a 10-second budget, including database waits. Cancel the attempt when the public HTTP drain ends. The committed organization change still succeeds, and the lease holder retries any pending unlink.
- 4735ee6: Limit the number of queued frames per relay stream. When an incoming frame would exceed the limit, close the affected stream. Accepted calls can resume from their last received offsets.
- b4213a6: Reject Logto token responses larger than 64 KiB before decoding them.
- 835c213: `WriteFile` now bounds the return of the write result's credit by the call deadline. Before, a credit return that waited for room in a full outbound queue of a stalled agent connection could hold the call, and the queuing of its stream close frame, past the five-minute deadline. The call now fails with `deadline_exceeded` at the deadline, and a caller that canceled first keeps the cancellation.
- 903d538: `PauseSandbox` on a sandbox that billing already paused now removes the billing pause mark before it answers `PAUSED`, so a confirmed billing recovery no longer resumes a sandbox that a caller paused. Before, the mark was removed only when the call sent a pause command. The caller's pause and the billing worker's pause or resume of the same sandbox now run one at a time under a Postgres advisory lock that every API instance shares: a recovery that selected the sandbox before the caller paused it sends no resume, and a pause that starts while a resume is in flight waits for the agent's result and then pauses the sandbox if it resumed. A failure to remove the mark now fails the call with `internal`.
- 480d17d: Let lease waiters return on cancellation or deadline while the expiry transition is blocked.
- ce92c05: Store each `CORS_ORIGINS` entry in the form that a browser sends in the `Origin` header (lower-case host, no default port), so an entry such as `HTTPS://Console.Example.ORG:443` matches `https://console.example.org`.
- c0b1017: Check how long a device has been in `PENDING_IDLE` after acquiring the placement locks. A create request that waits past the 24-hour cutoff can no longer reserve capacity on the draining device.
- 9136192: Log `startup_failure_reason=address_in_use` on the `server_exited` event when the control plane cannot bind its HTTP or STUN address because another socket holds it. The reason comes from the wrapped error number (`EADDRINUSE` on Unix, native Winsock error 10048 on Windows), and the original error stays in the event. Other startup failures are unchanged.
- cd2286c: Close an agent channel whose first full state report fails during database reconciliation, so that the agent reconnects and reports again instead of leaving the device unplaceable behind heartbeats.
- 93f4d74: The 2-minute retention window of unanswered agent commands is now measured in elapsed (monotonic) time. A forward or backward wall-clock correction no longer expires a record early or keeps an expired one, and the result handling and the sweep use the same window. Persisted timestamps and lease timing are unchanged.
- 7841a0c: Compare allocated resource shares exactly when selecting a device for a new sandbox. Use the device ID to break ties between equal shares.
- 1ad6312: Keep the newest committed device limits as the last configuration that reaches an agent. A per-channel lock now covers the read of the limits and the queueing of the configuration message, so a limits change that commits while the channel opens is no longer overwritten by the older limits.
- 3832321: `UnlinkBillingAccount` now always confirms with delino-accounts that the organization has no billing link, also when `ownsand-api` has no cached link and no link attempt record, and fails with `unavailable` when delino-accounts cannot confirm it. `TransferOwnership` and `DeleteOrganization` now record a durable pending unlink by organization ID even when the former billing account is unknown, so a link that delino-accounts holds without a local trace is removed. Migration `0012_billing_pending_unlink_optional_account.sql` makes `billing_pending_unlinks.billing_account_id` nullable and keeps the existing rows. Before, such a link could not be removed by the owner, a transfer or a deletion.
- e1d3402: Reject a CORS origin with a trailing `?` or user information at startup.
- 64ab808: Count and log each committed usage acknowledgement once across reporter lease handovers. Log the attempt number stored with the acknowledgement.
- 4bef24e: `CreateSandbox` now decides the expiry of an idempotency key with one time sample for the locked lookup and the key write. Before, a key that expired between the two samples made the request fail with an internal error instead of reusing the key. Replay, conflict and the 24-hour retention are unchanged.
- 76a8b3d: Use a fixed startup diagnostic for malformed database connection strings so the startup log omits their contents.
- 855b063: Report `deadline_exceeded` instead of `canceled` when a unary request fails because its deadline passed. A canceled caller still gets `canceled`.
- 3f1e1b1: Acknowledge incremental sandbox cleanup progress without sending another delete command. Full reports can still retry pending deletes after an agent reconnects.
- 13478d1: Apply one wait deadline to DeleteSandbox state reads and return the last observed state if the deadline expires between reads. A state read that uses up the remaining time returns deadline_exceeded and preserves the committed delete intent.
- 6219b7f: Wait for the billed requests that are still running before the final usage flush at shutdown, close the usage recorder with that flush, and report an incomplete drain.
- 163aacc: Wait for pending relay WriteFile egress accounting before the final usage flush.
- 1dd0bfc: Enforce the peer signaling deadline when accepting an agent answer.
- 7aff3dd: `CreateSandbox`, an idempotent replay, `GetSandbox` and `ListSandboxes` now return the exact `idle_ttl` and `max_ttl` of the request. Before, the server stored both TTLs in whole milliseconds, so a TTL below one millisecond or with a fraction of a millisecond, which the API accepts, was truncated and no longer matched the TTL in the create command that the agent received. Migration `0011_sandbox_ttl_nanoseconds.sql` adds the nullable columns `idle_ttl_ns` and `max_ttl_ns` to `sandboxes`; a row that an earlier release wrote keeps its whole-millisecond TTLs, and the millisecond columns are still written for a previous release that serves during a rolling deployment.
- 52008fa: Report the exact vCPU figures of a device at full precision. `DeviceAllocation.vcpu_total_count` (`int64`) carries the exact allocated vCPUs and `Device.effective_vcpu_limit_count` (`int64`) carries the exact effective vCPU limit. The `int32` fields `vcpu_count` and `effective_vcpu_limit` stay for v1 compatibility and are capped at 2147483647 for a larger value. `GetDevice` no longer fails with an internal error when the allocation exceeds the `int32` range, and placement and capacity checks use the exact total.
- 99d9e8e: Report the export verification outcome when a COMMIT reply is lost after PostgreSQL committed.
- 1aa1179: Claim export verification rows in chunks of 5 so the shared lease row lock is held for a bounded time and a lease renewal is no longer starved by a full batch.
- 0992543: Exit with status 1 when the final usage flush fails during shutdown.
- da08ef7: Keep a usage flush batch under one receipt ID so that the retry of a flush whose commit response was lost no longer counts the batch twice. Adds migration `0015_billing_usage_flush_receipts.sql` (new `usage_flush_receipts` table, additive) and a janitor job that deletes receipts after 7 days.
- 046fdc6: Apply the database migrations with goose instead of the embedded migration runner. goose records the applied versions in `goose_db_version`. A local database that the earlier runner created (with `schema_migrations`) must be dropped and created again.
- 541e0f2: Use the new 72-hour billing grace period after a confirmed recovery, even if Accounts reports a block start equal to or earlier than the previous one.
- 60b5193: Honor caller cancellation while a command waits for room in the agent channel queue. A sandbox create canceled before queue admission releases its reservation if the agent channel remains open. Commands admitted before cancellation can still complete.
- e1d3402: Reject a hostless URL such as `https://:443` in the CORS, accounts, Logto and R2 settings at startup.
- 85bd4ca: For Hyper-V placement on Windows devices, the control plane adds 1 MiB to odd memory requests below 9223372036854775807 MiB. A request of 9223372036854775807 MiB reserves exactly that amount. Placement checks the resulting reservation against the device memory limit.
- 409c2f3: `AcceptInvitation` now checks the invitation expiry again after it locks the invitation row. Before, an invitation that expired while the acceptance waited for the row lock was still accepted, because the expiry check used a timestamp taken before the wait. Now such an acceptance fails with `not_found` and writes no membership, acceptance or audit event.
- 32ca687: Run the retries of pending billing unlinks in their own batch apart from the other steps of the billing status worker. A slow `UnlinkOrganization` call no longer delays the status poll, the poll after a lease handover or the recording of time-based suspensions. One retry batch runs at a time, in `next_attempt_time` order; a batch stops at the next row when the instance loses the lease, and the worker waits for a running batch when it stops. The back-off bounds and the billing phases do not change.
- e9d12a6: Compute the audit event, ended sandbox, reported usage outbox and storage sample retention cutoffs as elapsed durations in Go, so the database session time zone and daylight saving transitions no longer shift them by an hour. Run each janitor job under its own timeout, so one stalled statement no longer blocks the later jobs.
- 1dcc0d4: The Logto key set refresh no longer holds the validator lock during the fetch. A token with a cached key validates without waiting for a running or hung key set fetch. A token with an unknown key ID waits for the fetch or for its own request context, whichever ends first, and a canceled request leaves the fetch running.
- 399849b: `ownsand-api` now keeps a pending command when a device other than the command's device reports its result. Before, the rejected result removed the record, so the right device could no longer complete the command and its result was dropped as unknown. A valid result still consumes the record exactly once.
- b62e4ae: Keep a `FAILED` snapshot record when a state report omits it. A snapshot whose create failed (never reported by the agent, or ended by the create-enqueue compensation) stays `FAILED` and readable through `GetSnapshot` until `DeleteSnapshot` removes it, instead of disappearing at the second report that omits it.
- 31c97e8: Lock the snapshot rows of a device before `RemoveDevice` reads their export state, so that a snapshot whose export finishes during the removal is kept without a local copy instead of being deleted with its R2 objects.
- b42d2d1: Accept valid API keys when their display prefix has reached the failed-validation rate limit.
- 1b8f407: Remove the local copy of an imported snapshot when the snapshot record was deleted before the import result arrived. The server now records the copy under a lock on the snapshot row, and a result for a deleted snapshot makes it send `delete_snapshot` to the reporting device instead of failing on a missing parent row.
- 642814b: Decide the instance lease takeover and write its `expire_time` with the database clock only, so that a wall-clock step of one instance cannot let it take a valid lease or delay its takeover of an expired one.
- 4184bcf: The lease wait now returns only while the instance holds a current lease. Before, it could report readiness for an acquisition whose expiry had passed but whose loss the watcher had not recorded yet, because it returned on the closed acquisition channel.
- 56c8e7f: Start the LinkOrganization call of a billing link attempt only while the call can end before its persisted call deadline, so the cleanup worker cannot remove the attempt row while the call can still commit a remote link.
- f1f0469: Log `billing_status_changed` and run the change hooks when an ownership transfer or an organization deletion removes the billing link of a blocked or suspended organization. Before, the removal wrote no record because the phase stayed the same.
- 970c2b5: Log committed database migrations when a later migration fails at startup.
- 3ce9b8a: Log export verification schedules and outcomes after their PostgreSQL transactions commit.
- 7f63705: Log R2 cleanup completion after PostgreSQL confirms the cleanup job deletion. A failed deletion or commit produces no completion event.
- e49a2e0: Report how many active streams each relay connection close affected.
- 1770d8f: Include STUN outcomes in minute logs even when the interval contains no new requests.
- afd97f0: `UpdateMemberRole`, `RemoveMember` and `TransferOwnership` now return `invalid_argument` for a `user_id` that contains a NUL byte, instead of an internal error from PostgreSQL.
- 99c2fbf: The scheduler no longer adds the memory that a device reports as allocated to the memory of a request when it checks the remaining capacity. Before, an allocation near the largest 64-bit integer wrapped the sum to a negative number and the device passed the check. Now the check compares the allocation with the device limit minus the request, so an allocation that leaves too little memory fails with `unavailable` ("running sandboxes hold the memory capacity") for every valid value, an exact fit still passes, and a request above the device memory limit still fails with `failed_precondition`.
- 99c2fbf: The scheduler now allows a memory-state restore, and prefers the snapshot device because of it, only when the requested `disk_gib` equals the disk size of the snapshot, in addition to the vCPU count, memory size and network mode. Before, a sandbox created from a snapshot or template with a larger disk was still pinned to the snapshot device and got the memory-restore permission, although the agent boots such a sandbox cold. Now it is placed on the eligible device with the lowest allocated share (lowest device ID on a tie), gets an import when that device has no copy, and carries no memory-restore permission. A snapshot that is not exported still runs only on the devices that hold it, and a smaller disk is still rejected with `invalid_argument`.
- 31bcfbe: Count WriteFile relay bytes in the billing window when the relay writes them, including bytes from partial writes.
- ab584db: Use UTC for database migrations even when the connection URL specifies a time zone with a mixed-case parameter name. Request connections keep their configured time zone.
- 4e61dbd: Measure relay acceptance deadlines and large-frame extensions with monotonic time so wall-clock corrections do not change when the wait ends.
- afd97f0: Display names now accept the Unicode replacement character U+FFFD as ordinary text and reject the C1 control characters U+0080 to U+009F, in addition to the C0 range and DEL. Malformed UTF-8 is rejected with its own `invalid_argument` message.
- 6dad6d3: Stop an import result that is handled after a device removal from registering a snapshot copy row for the removed device. The result now locks the device row before it inserts the row and writes nothing when the device is removed.
- 86a0500: Enforce the device nonce deadline again at the locked validation point, so a nonce that expired while the request waited for the device row lock is rejected and not consumed.
- cba4d3f: Acquire device locks in ascending device ID order during sandbox placement to prevent deadlocks between concurrent creates.
- e82931d: Keep the agent version policy update time from moving backward during concurrent changes or clock corrections.
- bd540c1: Send the remaining peer session lifetime to the device agent and reject offers whose sessions have already expired.
- af9436b: Start the retry back-off of a failed pending unlink when the `UnlinkOrganization` call failed, so the wait for the organization lock and the call itself no longer consume the delay.
- 56c8e7f: Keep the post-takeover cleanup guard of a pending billing unlink in an explicit column, so an owner-triggered unlink or replacement link cannot send the remote unlink or delete the recovery row while the old link call can still commit.
- 7e697c8: When an organization pins the agent version that a device already runs, `ownsand-api` now sends the pin to the device once per channel and decision. Before, it sent nothing, so a device that held a queued newer update kept it and installed it when idle, against the pin. The agent drops the queued update on the command and reports `UP_TO_DATE`.
- cef982f: Preserve the sandbox end reason when the agent aborts creation because teardown has started.
- a0060f5: Preserve retries of unexpired sandbox create requests across upgrades that change UUID canonicalization.
- 407dfc7: Keep relay authorization IDs bound to their original requests after admission expires. An identical retry can still reserve a fresh grant.
- 739db49: Preserve usage report retry delays across lease handovers and log the retry schedule stored for each failed report.
- bd4da60: Use Read Committed for ordinary OwnSand API transactions so concurrent storage samples for the same window succeed without counting usage twice.
- dba2b06: Use a consistent view of snapshot export metadata during placement. This prevents remote imports with an empty manifest when export verification fails.
- 8251e80: `OpenSession` and `AuthorizeRelay` now check an API key and its organization in the database again after they register the pending session or grant. Before, the second authorization read no key state, so a key that was revoked (or an organization that was deleted) after the request was authenticated and before the registration was not rejected: its revocation event found nothing to end, and the call sent an offer or a grant to the agent. Such a call now fails with `unauthenticated` and leaves no session or new grant.
- d77d896: Reject an `ACCOUNTS_API_ORIGIN` that contains user information (`user@`, `user:password@` or an empty `@`) when the server loads its configuration. The error names `ACCOUNTS_API_ORIGIN` and does not include the value. An existing deployment that embeds credentials in `ACCOUNTS_API_ORIGIN` now fails to start until they are removed from the variable.
- 4a21dea: Reject empty, whitespace-only, and delimiter-only `STUN_URLS` values at startup. Omit `STUN_URLS` to use the default STUN server.
- 7d59cce: Remove a pending relay grant when the agent acknowledges it at or after its admission deadline (expiry plus the 30-second admission tolerance) instead of installing a grant that can no longer be admitted. A waiting `AuthorizeRelay` call now returns `unavailable` without a retry delay, and the `authorization_id` is released.
- e0d1471: Fail a snapshot export whose reported part numbers do not form the contiguous set 1..N (a gap, or a first number above 1) as `EXPORT_FAILED` with reason `invalid_part` and a clean-up job for the attempt, instead of marking the snapshot `EXPORTED` although it cannot be restored. A contiguous manifest still reaches `EXPORTED` in any reported order.
- bf25952: Stop a relay stream from queuing ordinary frames after it closed: a request frame or window update that waited for room in the agent connection's outbound queue while its stream closed is now rejected instead of being queued behind the stream close frame, so it no longer wastes queue capacity and relay bandwidth.
- 3f4c0c7: Reject STUN datagrams that exceed 1500 bytes or differ from the length declared in the STUN header.
- a243907: Return `deadline_exceeded` when a sandbox state read finishes at or after the delete wait deadline. The delete stays committed and can still finish.
- e5aab81: Reject a `WriteFile` result that is already queued when the call deadline passes. The call now fails with `deadline_exceeded` and sends the stream close frame before it counts the result in the `relay_rpc` record or returns the result's credit to the agent; before, the call failed with the same code only after it had counted the result and tried the credit return. A caller that canceled first keeps the cancellation.
- fa9445a: Treat a successful Logto token response with a malformed body, for example `expires_in` as a string, as a token request failure instead of caching a token with a fallback lifetime. The error carries no response content.
- 7632a9b: Reject outbound HTTP endpoint ports above 65535 at startup. The configuration error names the environment variable and omits its value.
- a206a4d: Reject a `STUN_URLS` entry whose port is outside 1 to 65535 at startup, instead of publishing a URL that agents and callers cannot use.
- d77d896: Reject an `R2_ENDPOINT` that has a path other than an empty path or a single `/` when the server loads its configuration. The error names `R2_ENDPOINT` and does not include the value. An existing deployment that sets a path, such as `https://<account>.r2.cloudflarestorage.com/storage`, now fails to start until the path is removed from `R2_ENDPOINT`.
- 27063e6: Require at least two Postgres pool connections at startup so sandbox pause and resume can finish while an ordering lock holds one connection. If `DATABASE_URL` sets `pool_max_conns=1`, raise it to at least 2 before deploying.
- 99096e8: Reject STUN URLs that contain a path during startup. The error names `STUN_URLS`.
- b9d742c: Reject R2 presigned upload and download URL lifetimes shorter than one second.
- b106287: Start the 30-second relay acceptance timeout when the connection writer has sent the request frame to the agent, not when the frame entered the outbound queue. A request frame that waits behind a blocked writer now stays under the forwarding deadline and no longer ends with `unavailable` before the agent could see it.
- 094e10a: Reject relay stream admission when the RPC ends before the stream open is queued. Release any reserved slots immediately.
- c932b6d: Report a server-side deadline that passes while a relay call waits for the device's relay connection or for its stream to open as `deadline_exceeded`, and a cancellation as `canceled`, instead of `unavailable`. A missing or closed relay connection, and the expiry of the 10-second connection wait while the call is still active, stay `unavailable`.
- d93e49b: Honor the acknowledgement deadline for each relay authorization call. An identical retry can use a grant that the agent acknowledged after the original call expired.
- cfe2f7c: `AuthorizeRelay` now treats the requested `replaces_grant_id` as part of the request that an `authorization_id` identifies. Before, a retry with the same `authorization_id` that added, dropped or changed the predecessor returned the existing grant. Now it fails with `invalid_argument`, and an exact retry still returns the existing grant, also after the predecessor was released.
- 61ffaea: Log `deadline_exceeded` when the caller's RPC deadline expires during a relay upload.
- 27f4c9c: `ownsand-api` now closes the agent channel that owns an export when the application of its result fails with a permanent database error, but only while that channel is still the device's current channel. The permanent error is still not retried. Before, the export stayed `EXPORTING` and owned by the live channel, so neither a repeated `ExportSnapshot` nor a state report released it. The state report of the replacement channel now fails the abandoned attempt, and a later `ExportSnapshot` sends a new command.
- abf643c: Close the STUN UDP socket and stop its helper goroutines when the STUN worker returns after a read error, instead of keeping them until the process exits.
- 8da6641: Restart the 3-day suspension period when an organization linked to a billing account recovers and is blocked again before the control plane polls, so that the new non-payment interval does not inherit the earlier block start. The control plane now stores the block start that `delino-accounts` last reported for the link (the new nullable column `organization_billing.remote_blocked_since`, added by migration `0016_billing_remote_blocked_since.sql`) and treats a later reported block start as a new interval. Continuing non-payment, links, unlink-then-link, retries and repeated polls still keep the earlier start, and the 3-day grace period is unchanged.
- 2ffd8f4: Reclaim expired peer-session records on idle agent channels and allow revocation retries for the full time an answered session can remain live.
- d6f1d91: Billing now keeps its pause mark of a sandbox for the rest of the sandbox's life, until a caller's `PauseSandbox` takes it over or the sandbox ends. Before, a confirmed recovery cleared the mark of a sandbox that was still `RUNNING`, and a successful automatic resume cleared it as well. A pause command that billing had sent could still finish on the agent after the API stopped waiting for it and report `PAUSED` for a sandbox without a mark, and no recovery resumed it. The recovery now leaves a marked `RUNNING` sandbox alone (no command, write or log), resumes every marked `PAUSED` sandbox, and clears the mark only of an ended (`DELETED` or `FAILED`) sandbox. `billing_sandbox_unmarked` is logged only for that cleanup. A mark that an earlier version already cleared cannot be reconstructed, so such a late pause stays paused until a caller resumes it.
- 83c7f80: Report permanent metrics listener failures that occur during shutdown. Include the original error in the logs and exit with status 1.
- 675edec: OwnSand API now reports a permanent public listener failure that overlaps a termination signal. The process logs the listener failure and any cleanup or final usage errors, then exits with status 1.
- 1f85936: Retry agent update policy delivery after a transient evaluation error. Replay uses the latest committed policy and skips commands already queued on the same channel.
- 8b5343a: Let callers retry a pending sandbox delete after an agent error. Reuse the original delete intent and share the outstanding command on the current agent channel.
- 27f4c9c: `ownsand-api` now retries the database write of a create-snapshot result after a transient database error, for up to the export result retry window (15 seconds). A recovered retry ends in the state that the agent reported (`READY` or `FAILED`) without a second create command. When the window ends or a permanent error occurs, the server closes only the agent channel that owns the result, while it is still current, so the state report of the replacement channel reconciles the snapshot. The write now acts only on a `CREATING` snapshot, so a late or repeated result no longer overwrites a deleted or already settled snapshot. Before, one failed write left the snapshot `CREATING` for as long as the channel stayed connected.
- 27f4c9c: `ownsand-api` now retries the database update that ends an unsent or rejected create (a sandbox create, a failed import, an expired import wait, or `CreateSnapshot`) after a transient database error, for up to `Timing.CreateFailTimeout` (5 seconds). When a permanent error or the end of the budget leaves the record `CREATING`, the server closes the agent channel that was meant to receive the command, but only while it is still the device's current channel, so the state report of the replacement channel settles the record. Before, a single failed update left the reservation held for as long as the channel stayed connected.
- 4ab341c: Reject `RevokeInvitation` with `failed_precondition` if the invitation expires while the request waits for its database lock. Leave the revocation timestamp and audit history untouched. Successful revocations store the time used for the expiry check.
- d6a9242: Let later snapshot exports verify while earlier exports retry after storage listing or database errors.
- 821171d: Return the canceled or deadline-exceeded result, not OK, when a relay stream reaches its rotation after the caller canceled the request or its deadline passed. The call meter no longer counts such a stream as a completed Class A call, and the relay log records the real code. A rotation with a live request still ends with OK and no final event.
- 983d8cb: Keep Windows sandbox memory allocations within the signed 64-bit range so device reads, limit updates, and sandbox placement can use a reservation of 9223372036854775807 MiB.
- dd74187: Schedule billing status polls from the previous poll's start time. A slow billing maintenance step no longer delays the start of a due poll.
- 16921ad: Wake the usage reporter at the stored retry deadline of an outbox row, also when the deadline is less than one second away, instead of rounding the wait up to one second.
- 2de5b75: The usage reporter now skips outbox rows whose stored meter is not an OwnSand meter. Before, it sent them as an unspecified meter, `accounts-api` rejected the whole request, and the supported rows of the same batch were not reported while the retry back-off grew. The skipped rows stay in the outbox unchanged, are logged as `billing_usage_unknown_meter_unsent` and are counted by the `ownsand_billing_usage_outbox_unsupported_depth` gauge.
- f2b6eaf: Raise the minimum STUN response burst to 800 bytes so that the largest 420 error response fits in a fresh byte budget. If you set `STUN_RATE_LIMIT_BURST_BYTES` below 800, raise it to at least 800 before deploying this release. Startup rejects smaller values. The default remains 4096 bytes.
- 66bd695: Let a caller that waits for the `delino-accounts` machine-to-machine token return as soon as its own context ends, and let `Invalidate` return without waiting for a token request, instead of holding one lock across the request.
- 1d76117: A background retry of a pending unlink now reads the clock after it obtains the organization lock. A retry that waited for the lock while the deadline passed sends the call at once, where before it compared the deadline with a clock reading from before the wait and left the row for the next round. A retry whose row another transaction removed or moved into the future during the wait still sends nothing.
- 4a7be1b: Validate agent channel fields independently so an invalid version or enum does not discard valid capability or heartbeat updates.
- ee50e25: Reject a consumed enrollment token that is retried with another public key or without a recorded device as an invalid enrollment token before the billing check, so a caller that cannot use the token no longer sees the organization's billing error. An eligible same-key retry still returns the original device, or the billing error while billing blocks it.
- 3021dea: Discard STUN Binding requests with an invalid, duplicate, or misplaced fingerprint. Requests may still omit the fingerprint.
- ee2113a: `ownsand-api` now verifies each exported snapshot against R2. The control plane bills snapshot storage from the part sizes that the agent reports. After the upload URLs of an export attempt expired (15 minutes), a lease-holder worker lists the attempt prefix and compares the objects with the part manifest. A matching export is marked verified. An export with a missing part, a size difference or an unlisted object becomes `EXPORT_FAILED`, loses its part manifest (so the storage usage stops) and gets an R2 clean-up job. An R2 failure never fails an export. A forward migration adds `snapshots.export_verified` and `snapshots.export_verify_after`; snapshots exported before the migration are verified once, at least 15 minutes after the worker first sees them. No RPC or agent change.
- d2bc564: Wake the sandbox watchers of waiting `DeleteSandbox` calls at once when an agent sandbox update or command result spells the sandbox ID in uppercase, instead of at the next one second poll.
- 07be386: The control plane now sends a withdrawal of a queued agent update on each entry into the HOLD policy. Before, a HOLD that followed a FOLLOW_DEFAULT period without a newer target sent no withdrawal, because the earlier withdrawal marker stayed on the channel. A repeated evaluation inside one HOLD period still sends one withdrawal.
- 996af26: Refresh billing status on the first worker step after each control-plane lease acquisition.
- 4c2a23b: Keep billing suspensions, pending unlink retries, and metrics running during slow Accounts status polls.
- dd82736: Reject nonempty billing status pages that do not advance the cursor without marking the poll complete. Preserve the latest successful poll start time when workers finish out of order.
- c7351e7: Honor billing caller cancellation and deadlines when a shared token refresh completes or a cached token is available.
- 5dbf7dc: Keep new billing link calls within their persisted dispatch window. An ownership lookup that finishes at or after the cutoff returns `unavailable` without calling Accounts. A lookup that finishes earlier leaves the full 15-second Accounts grace before reconciliation can start.
- a534cb0: Log billing pause success only when the sandbox reports a displayed state of PAUSED.
- 46898e5: Deliver sandbox and snapshot deletes committed while the control plane applies an agent's first state report.
- bb7ecb6: Close an OwnSand agent channel at its heartbeat deadline even when a database operation is waiting. Stop routing commands to the expired channel immediately.
- a3751ea: Log snapshot export outcomes after PostgreSQL commits the corresponding transaction.
- c42fe18: Keep the billing pause mark while an automatic resume may still finish. Return a retryable error for a caller pause until the control plane receives and reconciles completion from the device.
- e83a94e: Stop a superseded offline sweep from taking devices offline after the control plane loses its lease.
- c983c5f: Keep usage flush receipts for at least 168 elapsed hours in every database session time zone.
- 11d2214: Store snapshot export manifests in one database insert to reduce the time needed to complete large exports.
- 35e526d: Keep a pending Accounts token refresh when Accounts rejects the cached token. Later callers share the refresh and reuse its replacement token.
- fd69960: Recheck the metering lease after storage sampling and skip sealing usage if the instance has lost the lease.
- c35996c: Keep caller pause ownership when a sandbox pause completes after the API wait. Defer automatic billing actions while a caller pause is pending, and reconcile the outcome after reconnect.
- 6c02e7f: Preserve billing status updates that arrive while OwnSand records a first billing account link. After the link completes, the next poll can apply the newer status and update billing access.
- fc1973e: Check invitation expiry after locking the rows during member removal or demotion. Invitations that expire while the membership change waits receive no revocation timestamp or audit event.
- 32d7cb9: Send recovery to agents already running the platform default when their pinned version is revoked. This lets them discard the queued update to the revoked version.
- f662232: Reject agent state reports with invalid UUID v7 epochs before reconciliation. Close the channel if its first report is invalid, and continue acknowledging heartbeats if the channel has already reconciled a report.
- b996b3f: Reject Logto issuer URLs that contain a query or fragment at startup.
- 259f496: Retry snapshot export verification and object cleanup when an R2 listing omits an object size.
- 3db4f18: Honor stream rotation while returning relay credit for Exec, AttachExec, and ReadFile.
- 775e974: Enforce the relay forwarding deadline at transport send completion and keep the agent connection open when a stream times out.
- b88325b: Honor caller cancellation and deadline expiry before processing queued relay replies.
- 36a8c66: Return `unavailable` for outstanding relay RPCs when a new agent relay connection replaces their connection, even if the old connection already received a result. The control plane can still deliver terminal notices after a normal agent half-close.
- de15b61: Bound stalled relay response writes and final status delivery for `Exec`, `AttachExec` and `ReadFile` while preserving normal stream rotation.
- f9d4e68: Release sandbox capacity when a create reservation commits but the control plane loses the database reply before it can send a command to the agent.
- 00b81f7: Retry a failed initial agent update policy evaluation on the same connected device. A committed HOLD policy can withdraw a queued update after the lookup recovers.
- 5fdf8a8: Revoke a user's pending invitations in an organization when the user leaves, is removed, or loses permission to manage members. Record an audit event for each revoked invitation.
- 376fb9a: Preserve nanosecond precision for sandbox creation and deadlines. The API and agent receive the exact maximum deadline for new sandboxes, including when the maximum TTL is one nanosecond.
- 48b2505: Recheck billing unlink retry times under lock after organization deletion to prevent duplicate Accounts calls during backoff.
- 6afbe27: Recheck the device removal deadline after locking the row for Authenticate and ConfirmRemoval. Return `not_found` at or after expiry and leave the nonce and tombstone untouched.
- a59bb67: Start sandbox TTLs and create key retention after placement reserves device capacity.
- ead207d: Stop canceled startup before activating workers or serving traffic. Close any sockets already bound and finish database and telemetry cleanup.
- f808540: Stop database retries when the retry context ends during backoff and report the last attempt's count and error.
- 8d952b6: Stop queued billing enforcement when the control plane lease ends. The next lease holder checks current billing and sandbox state before it acts.
- e68bb92: Wake the OwnSand usage reporter when the control plane acquires the lease so that due usage can be sent without waiting for the previous idle timer.
- 610769f: Return the caller's deadline or cancellation error when a pause or resume request ends while its command waits for queue space on the agent channel. The channel stays open, and a closed channel still returns the unavailable error.
- 28708a8: Report an earlier caller cancellation or deadline instead of unavailable when a relay forwarding wait ends together with a connection failure or a failed send.
- 5b6b455: Keep the billing link recovery deadline after a timeout or lost response so cleanup can remove a link that Accounts commits after the call ends.
- 8c90863: Record Accounts recovery sequences so OwnSand can start a new 72-hour grace period after a missed recovery, including for links upgraded from the prior billing schema.
- 47faef1: Preserve caller cancellation and deadline errors when a session offer or relay grant cannot enter the agent queue.
- 24b35f9: `ownsand device set-limits` preserves the vCPU overcommit percentage in effect when the API writes the new limits if you omit `--vcpu-overcommit`. Deploy the API before publishing the CLI so both support preservation.
- 21acc2e: Preserve enrollment token creation and expiry times to the nanosecond. Use the exact expiry time when listing tokens or enrolling a device.
- 071f5f2: Keep agent channels closed until the current lease period has a control event baseline. Deliver later device limits updates on the connected channel.
- a5976df: A late `unauthenticated` answer from `accounts-api` no longer drops a newer machine-to-machine access token. The billing token source now invalidates only the token that the rejected call sent, so a replacement token, or a replacement request in progress, survives a late rejection of the old token and the next usage report does not depend on the token endpoint. Token lifetime, issuer behavior and the billing retry policy do not change.
- 175bb10: Return the relay decoder's resource limit status to agents when the connection can send its final response. Preserve clean relay closure and reset streams whose writes stay blocked.
- 0ab0344: Publish the copy row and the confirmed macOS hardware model of an imported snapshot in one transaction, so a concurrent create never gets a permanent model mismatch from a copy that is visible without its model.
- 688ae72: Publish the confirmed relay send result before the acceptance bookkeeping and start the acceptance window at the transport completion instead of at the later lock acquisition.
- 5860a23: When the rate limiter reaches its key cap and no bucket has refilled, it now forgets the buckets charged longest ago instead of a random half, so recently limited keys stay limited.
- 9eab0b9: Recheck that an accepted relay grant is still admittable before `AuthorizeRelay` returns it. A grant that ended after its acknowledgement now gets a retryable `unavailable` error, so the caller retries with the same `authorization_id`.
- 13b4b22: Reserve a freed outbound queue slot once more when the queue-full wait ends, so a send no longer closes the agent channel when the writer made room at the deadline.
- ab9117b: Re-read the live channel set and the staleness cutoff after the offline sweep takes its locks, so a device that reconnected after the snapshot stays online.
- 75f4cea: Record the macOS hardware model of a snapshot in the stored device capabilities after a successful import, so a second create on the same Mac reuses the local copy before the next capability report.
- 67553cb: Reconcile a lost COMMIT reply of organization deletion and ownership transfer against the audit event of the attempt, so a committed mutation returns success and runs its follow-up work, and a rolled back one returns the failure.
- a7acc14: Confirm the sandbox runtime state on pause and resume after a failed rollback.
- 875a87d: Allow snapshot exports to retry after the API loses the database commit acknowledgement before sending the export command.
- b521dfa: Keep the snapshot export owner device in step with the current attempt when an earlier application release claims the export. A rollback followed by a re-upgrade no longer leaves an export stuck in `EXPORTING`.
- 31e80b7: Record the importer copy in the state report when an import result was lost and the export verification then failed the parent snapshot, so a later snapshot deletion cleans up the importer.
- 083f219: Return the created organization when the COMMIT reply of `CreateOrganization` is lost after PostgreSQL committed, so a client retry no longer creates a duplicate organization.
- b765a08: Recover stale billing links and finish authorized owner unlinks after a failed Accounts reply or local commit.
- 10b3d36: Recover OwnSand snapshot creation when PostgreSQL loses the commit acknowledgment so an unsent snapshot can transition to failed.
- f0df0a5: End a snapshot or export attempt whose command could not be queued, for example because the request was canceled while the agent channel was full. `CreateSnapshot` now moves the record to `FAILED` and `ExportSnapshot` to `EXPORT_FAILED` with a database context that does not depend on the request, so a canceled request no longer leaves a snapshot in `CREATING` or an export in `EXPORTING` that blocks retries.
- 27024ce: Re-read the source snapshot location after the device locks in CreateSandbox. A create from an exported snapshot now imports it first when a concurrent state report detached the local copy.
- 548e76a: Refuse redirects to another origin in the default delino-accounts token and usage HTTP clients, so the client secret, the access token and the request body are never forwarded to another origin.
- dd3dac1: Reject an `ACCOUNTS_API_ORIGIN` that ends in a bare `?`, with or without a preceding `/`, at startup.
- 8760224: Reject a closed agent channel in the update and configuration locks even when the lock is free.
- 32fe268: Reject R2 listing pages that include a continuation token with a missing or false truncation flag. Retry snapshot verification and clean-up when the listing fails.
- 51ce5f4: Reject CORS_ORIGINS entries that contain a fragment at startup, because browsers never send one in the Origin header.
- a31d9d7: Reject explicit CORS origin lists that contain no origins before OwnSand API or SandRun API starts listening.
- 0f18324: Reject a blank or delimiter-only `STUN_URLS` list at startup. The server no longer advertises an empty STUN server list to agents and `GetIceServers` callers.
- d51b37b: Reject configured browser origins with forbidden hostname characters during API startup.
- ea693d2: Stop startup when an `OTEL_RESOURCE_ATTRIBUTES` value contains invalid percent encoding. The startup error names the variable and omits its contents.
- 007b565: Reject unexpected XML roots and repeated continuation tokens in R2 listings so cleanup and export verification can retry.
- ea5332f: Reject R2 listings with empty object keys or negative sizes before prefix cleanup starts.
- f947944: Reject malformed dotted-decimal IPv4 hosts in listen settings at startup. The error names the setting and quotes the host.
- 43bab39: Reject malformed hostnames and IP literals in `STUN_URLS` at startup.
- 49eaeda: Reject a malformed or hostless STUN URL in `STUN_URLS` at startup. The server no longer publishes a URL such as `stun:` to agents, where it made peer connection setup fail.
- f4b7187: Reject a `pool_health_check_period` of zero or less in the database URL at startup with a clear error. Before, the pool panicked in a background goroutine.
- 179ce3d: Reject a U+0000 character in an `Enroll` device name or agent version, in a pinned agent version and in a sandbox label key or value with `invalid_argument` that names the field, instead of an internal error from the database. The check runs before the `Enroll` transaction, so the enrollment token stays usable. Other control characters stay valid.
- 149a744: Reject Unicode whitespace in decoded hostnames in `CORS_ORIGINS` and in Accounts API's `WEB_ORIGIN`. Correct affected settings before upgrading. Use Punycode for internationalized hostnames.
- 13191c1: Reject Logto JWKS responses larger than 1 MiB instead of truncating them, so an oversized response keeps the cached keys and starts the refresh cooldown.
- 3034fe1: Creating a sandbox with a `disk_gib` above 8589934591 now fails with `invalid_argument` that names `resources.disk_gib`, on the control plane before scheduling and on the device agent before its capacity check, because the byte count of a larger disk overflows a signed 64-bit integer. The OwnSand CLI rejects `--disk 8589934592` locally with a usage error and sends no create request.
- c719ad6: Reject configured browser origins with a percent sign in the decoded hostname at startup.
- b9b4500: Reject an `R2_ENDPOINT` whose host name contains whitespace or control characters, including percent-encoded ones, at startup.
- 53693c8: Reject query and fragment delimiters in R2 account endpoints at startup, including bare delimiters.
- 524b1aa: Reject R2 listings that contain a key outside the requested prefix so that prefix cleanup deletes nothing and stays retryable.
- 3dea327: Fail an agent channel send whose request context already ended instead of queuing the envelope when the outbound queue has room. A canceled request no longer sends a command that its handler then treats as failed, so `CreateSnapshot` and `ExportSnapshot` end the attempt as `FAILED` or `EXPORT_FAILED` without a command reaching the agent.
- 456b447: Reject STUN URLs in `STUN_URLS` whose explicit port has a plus sign, so startup fails instead of advertising a URL with a non-RFC 3986 port.
- e8b6a1f: Reject STUN_URLS entries that contain a query or fragment delimiter.
- 73db632: Reject new Windows guest sandboxes during placement when the request selects `OUTBOUND` or omits the network mode. Set the network mode to `NONE` for Windows guests.
- 1bcabcb: Honor caller cancellation before queueing a relay stream open. Release the reserved capacity so the next open can proceed.
- 6baaa4f: Reject an agent relay connection whose agent channel is no longer current, so a delayed registration cannot close the live relay connection of a reconnected device.
- af02baa: The agent relay connection now measures its idle close and keepalive thresholds with elapsed monotonic time. A forward or backward step of the wall clock no longer closes a healthy connection early, keeps a silent one open, or moves a keepalive. `LastReceive` and `LastLargeReceive` still report wall timestamps.
- a78b90c: Delete the instance's own lease row when it drains, also when an acquisition that the database committed was never confirmed locally, so that the replacement instance acquires the lease at once instead of waiting for the TTL. The release never deletes the row of another holder.
- 957a2c6: Serialize concurrent device removals and a removal that races an organization deletion, so each removal writes one audit event and one control event and keeps its first tombstone timestamps.
- bb3bcc0: Count STUN responses whose write fails in a distinct `send_failed` field of the `stun_stats` record instead of dropping them silently. A failed write is not counted as a response, and the server keeps answering later requests.
- 222daed: Check the instance lease every 10 seconds in the usage reporter of an instance that does not hold it, so a new lease holder reports the due outbox rows within about one tick instead of after the 5-minute idle interval when no new window was sealed.
- b320215: Give a replacement snapshot export its own verification deadline when an earlier release retries it after a rollback.
- cad6fc7: Keep billing pause ownership when the API cannot queue a caller's pause command, so automatic recovery can still resume a sandbox that billing paused.
- e9604b9: Keep the billing link attempt and its original reconciliation deadline when a gateway rejects the Accounts request. Return `unavailable` so the caller can retry.
- 08f98db: Keep the relay stream close frame when the agent relay connection's outbound queue is full. Each admitted stream reserves a place for its close frame, and the stream keeps its connection and grant slots until the writer has sent it.
- 596f12d: Retire an automatic billing resume marker whose write lost its acknowledgement before dispatch, so a later pass can resume the sandbox without agent fence support.
- 5741626: Retry session and relay grant revocations on their original agent channel when the first enqueue fails and the channel stays open.
- fc9eddf: Retry the update that ends an `ExportSnapshot` attempt whose command could not be queued after a transient database error, and close the owning agent channel when the update stays unresolved. A database fault during the send failure no longer leaves the snapshot `EXPORTING` on a live channel that nothing releases.
- 77755b5: The control plane now retries the write of the copy row for a successful snapshot import result after a transient database error, so the importing device stays in the fanout of a later snapshot deletion. When the write cannot be applied, the server closes the channel that is still current, and the state report of the replacement channel recovers the copy.
- 4460cf2: Retry a database call after a connection attempt times out on its own connect timeout while the retry context is still live.
- 727fe61: Retry due pending billing unlinks at every 10-second step of the status worker on the lease holder instead of only at the 1-minute status poll, so an unlink that `accounts-api` could not confirm is retried at its back-off time.
- 9c85612: Retry the control event of a sandbox delete when the sandbox lookup fails with an error other than a missing row. The event processor now stops the batch at that event, keeps the cursor at the event before it, and delivers the delete command to the connected agent on a later poll instead of skipping it.
- 926b757: Retry a failed snapshot export from a surviving imported copy when the original device is gone.
- f592afb: Retry the application of a snapshot export result after a transient database error, and fail an export result that repeats a part number as an invalid part. A result that cannot be applied within the retry window closes the owning agent channel, so the replacement channel fails the abandoned export and a retry sends a new command.
- b7fdff4: Retry the clear of the update offer after a successful agent update withdrawal when the database fails transiently. The clear still leaves a newer offer in place.
- 125a953: Return `canceled` or `deadline_exceeded`, not `unauthenticated`, when a caller's own context ends while it waits for the Logto signing key refresh.
- 6d4ee77: Return agent rejections promptly during relay file writes and enforce the call deadline for queued terminal responses.
- a9a5463: Return the stored microsecond `create_time` from `CreateOrganization`, so Create, Get and List report the same creation time.
- f8ad610: Revalidate the billing status of a queued sandbox pause or resume before it acts. A recovery that commits before a queued pause reaches its slot no longer marks or pauses the sandbox, and a new suspension that commits before a queued resume no longer resumes it.
- b7ec25c: Revoke a peer-to-peer session whose `OpenSession` the caller canceled or whose signaling wait timed out after the offer was sent. The control plane sends the revocation on the agent channel that signaled the session, with a bounded enqueue that does not depend on the canceled request context. The agent remembers a revocation of a session ID that it has not registered yet (at most 1024 session IDs, each for 1 hour) and answers the matching offer with `FAILED_PRECONDITION` instead of creating a peer connection.
- 9144c09: Revoke the peer session if an `OpenSession` request is canceled or expires before the server accepts the agent's successful signaling answer.
- 5f7de2d: Add an organization-scoped OwnSand lookup for a committed sandbox. SandRun uses it to clean up a sandbox whose create response was lost before billing became restricted.
- 92db0ec: Preserve OwnSand sessions and relay grants authorized under a replacement membership when a delayed event revokes the previous membership.
- 16bd02f: `ownsand-api` now orders agent versions with a stricter shared `internal/semver` parser. A version that has a sign (`+1.2.3`), a zero-padded component (`01.2.3`) or an empty pre-release suffix (`1.2.3-`) no longer parses, so it is no longer treated as equal to the plain version. When the platform default or the running version of a device is such a string, the server sends no ordinary default target and logs `agent_update_skipped` with `version_not_comparable`. The `ownsand-agent` update path rejects the same target versions.
- 043a265: `ownsand-api` now orders pre-release agent versions by SemVer 2.0.0 section 11 precedence. Numeric pre-release identifiers compare by value, so a device on `1.9.0-rc.10` no longer gets an update command when the platform default is `1.9.0-rc.2`, and a device on `1.9.0-rc.2` gets one ordinary update to `1.9.0-rc.10`. A numeric identifier of any length is compared without integer conversion.
- bf00d75: Reject a malformed pre-release suffix when parsing a version. Each dot-separated identifier must be non-empty, use only ASCII letters, digits and `-`, and an all-digit identifier must not have a leading zero, so `1.2.3-rc.` and `1.2.3-rc.01` no longer parse and `1.2.3-rc.` no longer compares equal to `1.2.3-rc`. A malformed `revoked_versions` or release entry in the agent update manifest can no longer match a valid version, and the server skips the default update when a version is malformed.
- 4715f76: Send the clean-up command before closing the channel when a heartbeat or first state report observes a removed device, once per channel.
- ed58756: Queue the device configuration before a create command when the agent has not received the limits that placement used. A create that fits a just-raised limit no longer ends as `CREATE_FAILED` because the agent still holds the previous limits.
- 7bc39ba: Send the sandbox labels of a create request to the database as text instead of a byte slice. Previously, a connection that uses the simple query protocol rendered the byte slice as a bytea hex literal, and the insert failed with an invalid JSON error. The stored labels do not change.
- 6ef9bd4: Send `Vary: Origin` on every response, including responses to requests without an allowed origin, so shared caches no longer reuse a response without CORS headers for an allowed origin.
- 2a59f2a: Add jitter to OwnSand database retries, SandRun vendor reconnects, and Claude hook accept retries.
- 37eb89f: Reject an `ADDR` or `STUN_ADDR` value whose host is not empty, an IP address or an RFC 1123 hostname, such as `not a host:80`, at startup. `ownsand-api` now validates listen addresses with the same rule as `accounts-api`.
- eb5f185: Share Logto token validation and signing key refresh across the three APIs. Cached keys remain available while the key set refreshes.
- 5658333: Skip a device that reports a failed `outbound-network` check when the scheduler places an `OUTBOUND` sandbox.
- e9233a1: Skip an R2 storage sample whose window another instance sealed before the sample took the seal lock, so the next open window keeps exactly one storage quantity.
- 2ee4273: Start the removal tombstone lifetime of a device after the removal waits for its cleanup locks, so a lock wait no longer shortens the retention after the removal commits.
- 7ea1f07: Start the billing link call deadline after the pending-unlink cleanup, so a slow cleanup no longer uses up the call window of the new link attempt.
- eb1a6bf: Cancel an in-progress lease acquisition callback when the lease workers stop, so the lease release and the loss callback do not wait for the control event cursor read.
- 6e54cd1: A usage reporting pass now checks the instance lease immediately before each batch RPC. An instance that lost the lease during a pass sends no later batch and leaves the unsent outbox rows due and unchanged for the new lease holder; a batch RPC that already started finishes as before.
- e067709: Stop a metering report pass at its next batch when the instance lost the lease and acquired it again. The next pass reports the rows that stay due.
- a462531: Stop a billing unlink retry batch when the instance loses the lease and reacquires it in a new lease period. The batch leaves the rows that it did not reach due, so the next batch selects them.
- 06e04db: Answer STUN binding requests that carry unknown comprehension-required attributes with a 420 error response that lists them, as RFC 8489 requires.
- e197ed5: `ownsand-api` now sweeps the legacy `parts/` prefix when it abandons an export that has no export command ID. Such exports come from before migration 0004. Before, the clean-up job got the malformed `attempts//` prefix, so the legacy parts stayed in the bucket. An export with a command ID still gets a job for only its own `attempts/<id>/` prefix.
- 3146d43: Keep collector response text out of telemetry failure logs. Report export and shutdown failures with a fixed error class on standard output.
- d942c43: Send OTLP logs to the generic collector when its URL has surrounding whitespace and the logs-specific override is malformed.
- b4e7917: Use google/uuid to generate UUID v7 identifiers. Within a process, new identifiers still sort in generation order.
- 89874e6: Use the time the relay receives a frame to decide acceptance and extend the acceptance window.
- d2348b4: Reject R2 list pages with empty or invalid object sizes, an empty or invalid truncation flag, a body over 16 MiB or content after the root element.
- a5909d1: Verify and download retained snapshot exports from their original object keys.
- 3685548: End a streaming relay RPC at its forwarding deadline instead of at the next wake tick of an idle stream.
- e9ae246: Withdraw an earlier agent update when the device follows the platform default and has no eligible target. Preserve revocation recovery and leave installations that already started running.
