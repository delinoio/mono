# @servers/sandcrew-api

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
