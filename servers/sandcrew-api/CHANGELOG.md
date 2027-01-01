# @servers/sandcrew-api

## 0.2.4

### Patch Changes

- d3ce673: Add the Lino assistant runner profile atomically so setup preserves concurrent organization settings changes.
- dba2256: Send the stored origin client with SandRun cleanup, poll and resume calls for delegated sessions.
- ab0d055: Delete delegated creation cancellations when an organization membership ends.
- c4cd0cb: Keep the `WatchSession` viewer heartbeat running while the stream catches up on a transcript, stop the heartbeat before removing the viewer row, and log a failed removal with the session ID and stream ID.
- 8d27f7e: Share PostgreSQL pool initialization between the server packages.

## 0.2.3

### Patch Changes

- 275283e: Fail the pending ACP call when a reply has a missing or unsupported `jsonrpc` version, so a malformed `session/prompt` reply ends the turn with one protocol error and queued prompts can start.
- 86f88c0: Render resource links on their own line in restart transcripts so adjacent text and resource blocks stay separate.
- 1311530: Omit unsupported content blocks and empty message chunks from the restart transcript so they do not create empty turns.
- 0ac4e51: Confirm accepted SandCrew follow-ups until the bridge starts or drops each message.

## 0.2.2

### Patch Changes

- bec1166: Let programs manage SandCrew sessions with revocable personal API keys scoped to one organization and membership. Start sessions directly on OwnSand or attach to running sandboxes, request JSON responses and specify ordered fallback vendors.
- bec1166: Delete sandboxes created for SandCrew when their owner's membership ends or loses OwnSand access. Attaching to an existing sandbox leaves its lifetime unchanged.

## 0.2.1

### Patch Changes

- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.

## 0.2.0

### Minor Changes

- 6567d43: Require Delino Accounts for hosted organization access, delegated work and applicable billing checks. Configure the Accounts endpoint and machine credentials before upgrading. Manage teams and grants in Console and remove manual SandRun to OwnSand link setup. Self-hosted Gateway remains independent.
- 8d66ab4: Start a new session for any bridge older than protocol 1.3. Every permission mode now requires authenticated approval inputs. Use the unsigned exit status for agent exits and specify the type of each agent configuration option.
- cc3e1b9: SandCrew excludes organization Codex sign-in files from credential lists and bridge starts. Save a personal sign-in file or set a shared API key before starting a new session.

### Patch Changes

- afed486: Let session owners pause an idle session immediately. Allow workflow delegates to pause and delete their own sessions and select the owner's session secrets for sessions that allow them.
- f1bf2ce: Accept an optional UUID v7 when creating a SandRun dev session. Retries with the same owner, organization, profile and label return the existing session. SandCrew and SandFlow send stable IDs. The CLI and MCP tool accept caller-supplied IDs.

## 0.1.8

### Patch Changes

- 5d3cf81: Throttle recovery work from repeated stdout-only bridge diagnostics.
- 2682fe9: Bind the public HTTP listeners to IPv4 on Fly so traffic on the private IPv6 network cannot bypass Fly Proxy.
- dd875d0: Confirm that a macOS agent process group is empty with a second scan so the SandCrew bridge can clean up tools that appear during the first scan.
- 6355b00: Limit organization listing, runner profile listing and organization settings updates to a shared budget of 60 calls per minute per user, with a burst of 30.
- e55ce2c: Log the failure kind for each failed Logto machine token request. For an HTTP rejection, include the status code. Keep credentials and raw upstream details out of the log.
- e3d1ea5: Read and flush stored transcript events from newer SandCrew releases. Keep known event content and represent unknown events at their original sequence. Preserve the original event bytes in uploaded chunks.
- d382dec: Reject sparse tar entries during OwnSand snapshot imports and SandCrew's pinned Node.js installation. Sparse entries can expand beyond the size of the tar data.
- 7b7c79a: Include the selected ACP permission option ID even when the ID is empty. SandCrew bridge replies use this encoding for automatic approvals.
- f4f0bcf: Authenticate SandCrew approval inputs and the bridge start configuration. Save a new permission mode only after the bridge confirms the accepted control-plane request.
- 7ca1f80: Keep canceled prompts from running after the SandCrew bridge restarts, even when the agent did not confirm the prompt write.
- f245c35: Keep Linux agent process groups in shutdown while a tool still has running threads after its main thread exits.
- 6c057e0: Log safe causes for Postgres event listener failures and invalid notification payloads.
- 9e85fb3: Update the Sentry SDK to v0.50.1, which fixes a shutdown that could wait until its deadline and report an error although the queued error reports were already sent.

## 0.1.7

### Patch Changes

- d99c25b: Read only one transcript chunk from PostgreSQL per flush attempt so large backlogs transfer fewer bytes while the session is locked.
- ff5f9ea: Limit concurrent push deliveries per owner and combine repeated notifications for the same session and reason.
- 6a5899b: Reconcile hybrid MODE replies with later ACP updates in wire order.
- c4a2b2f: Log Prometheus exposition errors through server telemetry and return HTTP 500 when metric collection fails.
- 65bddbc: When `SANDCREW_SECRET_KEYS` has an invalid entry, the startup error now names the position of that entry and the kind of problem, without any part of the entry.
- 68bb309: Keep the agent mode and model choices of a vendor in the new-session form when at least 20 newer sessions of that vendor advertised none. `GetAgentOptions` returns the options of the newest session that advertised any, however old it is.
- 2434db1: Keep the diff and the tool title of a permission request in the restart transcript.
- ddd81b2: `ListSessionEvents` returns `next_sequence` 0 when a page of 8 MiB or more holds the last stored event.
- 133ce2f: Log `push_notification_failed` when a database error drops a notification before any delivery attempt.
- 9ee451e: A shutdown after a lease acquisition that returned an error now releases the lease of the instance, so the next instance does not wait for it to expire.
- a042a5a: Keep deleting the object key of an upload with an unknown outcome, so that a late R2 write cannot leave transcript data untracked.
- 532c181: Keep the collector of a running session when the database fails to record an attach. The collector now waits and attaches again instead of restarting at once and replaying the guest event log.
- d0706bc: Check the agent version that Node.js resolves from the real path of a linked preinstalled adapter in `sandcrew-bridge`, so a linked adapter whose workspace holds another agent version falls back to the locked local installation.
- d0706bc: Install the optional native agent package of `sandcrew-bridge` even when npm omits optional dependencies, and reinstall an adapter cache that lacks the native package of the target at its locked version instead of reusing it.
- 6a0dbee: Process each organization settings mask path once and reject runner profile lists as soon as they exceed 1000 distinct IDs.
- cc2af02: Report a failed first read of the Codex credential file before bridge startup can fail or stop.
- 1449a7b: Keep `sandcrew-bridge` from blocking when the Codex `auth.json` is replaced with a named pipe while the credential watcher opens it.
- 532c181: Keep the service running when SandRun sends an exec stream response without an event. The collector now drops that stream and attaches again.
- 1eab42c: Allow three empty guest file read attempts after a read makes progress, so that the event log replay and the `auth.json` read no longer fail one attempt early.
- 4e149ff: Restrict Codex sign-in files to personal credentials. Legacy organization sign-in files stay visible and can be deleted or replaced by an organization manager.
- 296d71f: Record safe failure causes and attempt counts for dropped Web Push deliveries.
- 4a9584a: Make `sandcrew-bridge` report an input without a known case as `UNSUPPORTED` instead of `MALFORMED` in a `READ_ONLY` session.
- e034901: Serialize decoding and storage of bridge lines over 1 MiB across live and replaying collectors so other sessions can keep processing smaller lines.
- 6a5899b: Track agent mode changes reported by the `MODE` configuration option so SandCrew switches back to the asking mode on `ASK` and stops sessions whose adapter leaves `READ_ONLY`.
- 60edfe7: Deliver the changes that commit while the event listener reconnects. An open `WatchSession` stream reads again once the listener is back, and ends with `not_found` for a session that was deleted in between.
- 65bddbc: The daily re-encryption of stored secrets no longer stops at a value that it cannot open. It logs the table and row ID of that value, leaves it unchanged and re-encrypts the other values.

## 0.1.6

### Patch Changes

- 68ffdca: Include the original line size in the `sandcrew-bridge` warning for an event that it drops because no string cap brings its line under the event line limit.
- eae705c: Make `sandcrew-bridge` write `CREDENTIAL_WATCH_FAILED` when the credential check before `agent_exited` is the first failed read of a failing period.
- 5ece5f0: Keep the cleanup of an attempted session creation after the membership of its user ends, so a dev session that a lost create reply left behind is deleted and never adopted.
- 55fdd49: The SandCrew and SandFlow APIs now share the code of their health check and listeners. The behavior does not change.
- f987dc9: Keep error-level log calls from panicking when `SENTRY_DSN` is set and the first error attribute is a value whose `Error` method panics, such as a nil pointer. The error report now uses the same text as standard output.

## 0.1.5

### Patch Changes

- 7c0ff76: Stop `sandcrew-bridge` from leaving a blocked standard output writer behind when it cannot open its event log.
- 7c0ff76: Make `sandcrew-bridge` exit with code 1 for invalid arguments when its standard error reader is closed, instead of ending by `SIGPIPE`.
- a53e54f: Reword session, permission request and runner profile error messages.
- 11d600a: Reword session, permission and membership error messages.
- 5c9b181: Allow Delino Console as the default browser origin for SandCrew, SandFlow and Gateway Cloud. Remove the old web app origins from development and production defaults.
- 617e370: Check SandCrew access against the shared organization directory. Keep private data separate across membership changes and record agent setup after it succeeds.
- a2d6618: Fix a session that could stay in `RESUMING` when its event stream was already
  open as SandCrew saw the dev session run again.
- 001f6ce: End a `WatchSession` stream with `not_found`, not `internal`, when its viewer heartbeat runs at the same time as the deletion of the session.
- 7962eef: The servers now share the Connect code classification of their logs and metrics.
- bf17fac: The servers now share the log level name parser of the command-line programs.
  The accepted `LOG_LEVEL` values do not change.
- 91b12a8: Run browser tests for Accounts, OwnSand, SandCrew and SandRun against each console's API and an isolated Postgres database. Share the test runner and reuse the Accounts and SandRun fixtures outside Go tests.
- 7c0ff76: Stop `sandcrew-bridge` from blocking when an inbox entry becomes a FIFO or another non-regular file before the bridge opens it. The bridge now skips that entry and continues with later inputs.
- a2d6618: Update `github.com/jackc/pgx/v5` to 5.14.0 (GHSA-w722-7wvf-5whx,
  GHSA-xj8m-whmx-jxhc, GHSA-6h54-xp68-7vc5).
- 0d95751: Update the container base image from Debian 12 to Debian 13.

## 0.1.4

### Patch Changes

- 51108b8: SandCrew now keeps a Codex sign-in refresh that happens while a session starts, also when the start stops or fails before the session is ready.
- 51108b8: SandCrew now asks for permission as soon as you switch a session to ask mode, also while the agent has not confirmed the switch yet.
- 9646fc9: Do not show an unchanged line as removed and added again in the diff of a text replacement.
- d230657: Store personal memory, run delegated follow-ups, prepare briefings and accept mobile shares for Lino. Recheck retrieved sources before starting a model session. Keep a slot for conversation while specialists work.
- c80ead8: Allow trusted services to start scoped sessions for one user and enforce read-only sessions from the first turn.
- c2c44a1: Share the CORS handling of the OwnSand, SandCrew, SandFlow and SandRun APIs. The responses do not change.

## 0.1.3

### Patch Changes

- 27cf91b: Build with Go 1.26.12, which fixes GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in the standard library.
- c9cfd6d: Update `golang.org/x/net` to v0.64.0 (GO-2026-7051, GO-2026-7052).
- d097c70: Install Node.js 24.24.0 in guests, which fixes CVE-2026-143941,
  CVE-2026-143942, CVE-2026-143943, CVE-2026-143948 and the other issues of the
  Node.js 24.24.0 security release.
- ad30cbe: Update the ACP adapter lockfiles to `cross-spawn` 7.1.1 (GHSA-ghv9-86vm-4v8m,
  GHSA-m6qr-m48x-3xhh, GHSA-w3gc-668g-rf8f) and `hono` 4.13.26
  (GHSA-fchq-xxfc-3c5m).

## 0.1.2

### Patch Changes

- e31a434: Keep the error text of the agent out of the start failure event and log. The message now holds only the JSON-RPC error code or the failure class.
- a6225e5: Deploy Accounts, Gateway Cloud, SandRun and SandCrew on Fly.io in Ashburn while keeping OwnSand and its relay on the existing server. Preserve existing public API domains.
- 4e92a5e: Do not write an ACP request or notification that reaches the writer after the connection closed. The call now reports the closed connection.
- 7e36d75: Finish a database commit that already started when its caller is canceled, so that a session change keeps its log record, its metrics and its push notification.
- bf65472: Release a lease that was acquired while the instance stopped, so that the next instance does not wait for it to expire before it runs the background work.
- dcae799: Do not announce a final credential update when the credential file is empty or holds an incomplete JSON object after the agent ends.

## 0.1.1

### Patch Changes

- 48be7d4: Move the public Go packages of BYOA to `github.com/delinoio/mono/go/byoa`. The import path `github.com/delinoio/mono/oss/byoa` no longer exists. Go programs that import `agent`, `codex`, `claude`, `acp` or `serve` must change the path. The exported API and the `byoa` command stay the same.
- e18b9b1: Keep the files of a SandCrew session out of Git staging when the session workspace is inside a Git worktree.
- cbd9ebd: Share the BYOA ACP client and approval policy with SandCrew guests. Use BYOA to limit unchanged context in restart diffs.
- 6d7abd0: Adding a session secret no longer replaces an existing secret with the same name when the settings page shows an older list. The console now reports that the name is in use.
- da8f941: Do not replace or create the cached Node.js runtime when the install is canceled or times out before the publication starts.

## 0.1.0

### Minor Changes

- 8507be3: Add the complete SandCrew control plane: the public organization, credential, session and notification services, durable session creation, the event collector with guest log recovery, pause and resume, transcripts, credential refresh, membership reconciliation and Web Push triggers.
- 63c3520: Add the SandCrew control plane foundation, including durable storage, encrypted credentials, transcript uploads, notifications and the bridge distribution.
