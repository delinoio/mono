# @servers/sandflow-api

## 0.1.2

### Patch Changes

- d1b5980: Defer runs and scheduled starts for one minute when their membership or billing check fails. Continue processing other due work immediately.
- 63aa8ae: Reject malformed `ADDR` and `METRICS_ADDR` values at startup before any service work starts.
- 0f7d28d: Discard unknown fields from saved workflow definitions and defer undecodable stored definitions so one bad schedule cannot block other scheduled starts.
- 62c58a4: Resolve a relative `TMPDIR`, `TMP` or `TEMP` against the invoking directory in the SandFlow API development launcher so its Go build and server use the same temporary directory.
- 4a01e6f: Accept SandCrew transcript pages of up to 16 MiB so that agent and manager steps no longer pause on a valid page above 8 MiB.
- e05e293: Skip scheduled SandFlow starts while an earlier run of the same workflow is unfinished. Existing paused or waiting runs block their workflow's schedule until they finish or are cancelled. Workflow responses include the last skip time and total skip count. The SandFlow guide explains how skips affect scheduled, manual, and event starts.
- bb9e081: Log the failure stage and the selected run or workflow ID in `sandflow_worker_failed` events from the SandFlow worker, distinguishing timeouts, and forward the stage through the API log bridge.
- 8d27f7e: Share PostgreSQL pool initialization between the server packages.

## 0.1.1

### Patch Changes

- 1b51adc: Submit and watch durable TypeScript programs with membership-bound personal keys. Manage OwnSand sandboxes, start or attach SandCrew sessions, send follow-up messages and deliver named events to waiting runs. The console identifies the new operations in run history.

## 0.1.0

### Minor Changes

- 6567d43: Require Delino Accounts for hosted organization access, delegated work and applicable billing checks. Configure the Accounts endpoint and machine credentials before upgrading. Manage teams and grants in Console and remove manual SandRun to OwnSand link setup. Self-hosted Gateway remains independent.
- ef82335: Use a lowercase UUID v7 for each SandFlow delivery. Update custom clients that send random UUIDs. Select the organization in Console to list its Linux profiles. Console shows the complete JSON for results that do not match the command or agent format.

  Finish active runs before you update the worker. The worker now sends manager evidence as an array and limits each result to 16 KiB. A command or agent attempt fails if the executor returns no result. The archive meter counts only verified archives with a stored organization ID.

### Patch Changes

- bda119d: Replace unpaired UTF-16 surrogates in TypeScript workflow operations so SandFlow can dispatch the operations and replay saved history.
- f1bf2ce: Accept an optional UUID v7 when creating a SandRun dev session. Retries with the same owner, organization, profile and label return the existing session. SandCrew and SandFlow send stable IDs. The CLI and MCP tool accept caller-supplied IDs.

## 0.0.6

### Patch Changes

- 3f72a31: Keep every latest batch result visible to the SandFlow manager.
- e55ce2c: Log the failure kind for each failed Logto machine token request. For an HTTP rejection, include the status code. Keep credentials and raw upstream details out of the log.
- a460c60: Log authentication rejection reasons and safe error classifications for SandFlow API requests.
- dac1a5e: Trim surrounding ASCII whitespace from the SandFlow worker's Logto machine client secret and reject empty results at startup.
- 9e85fb3: Update the Sentry SDK to v0.50.1, which fixes a shutdown that could wait until its deadline and report an error although the queued error reports were already sent.

## 0.0.5

### Patch Changes

- c1a7e3d: Move completed and cancelled SandFlow run histories to private R2 storage. Keep summaries and resumable runs in Postgres.
- c4a2b2f: Log Prometheus exposition errors through server telemetry and return HTTP 500 when metric collection fails.
- a01b3c9: Keep active attempts pending through transient SandCrew and SandRun polling errors and retry supported rate-limited operations with the same saved execution state.
- c0dfa40: Charge 30 credits per GiB per 730 hours for verified SandFlow run histories in R2. Exclude inline history and failed uploads.
- c0dfa40: Charge one credit for each successful command or agent step in a shared organization. Exclude replay and waiting.

## 0.0.4

### Patch Changes

- c4b7a0a: Update the SandFlow worker to SQLx 0.9.1. This removes rsa 0.9.10 (RUSTSEC-2023-0071) from `Cargo.lock` and updates libsqlite3-sys to 0.39.0 (RUSTSEC-2026-0459).
- 55fdd49: The SandCrew and SandFlow APIs now share the code of their health check and listeners. The behavior does not change.
- f987dc9: Keep error-level log calls from panicking when `SENTRY_DSN` is set and the first error attribute is a value whose `Error` method panics, such as a nil pointer. The error report now uses the same text as standard output.

## 0.0.3

### Patch Changes

- e7f8c84: Call the workflow manager by the same name as the console in the error for a missing decision.

## 0.0.2

### Patch Changes

- a53e54f: Fix punctuation and spelling in API error messages.
- 624f3d9: Let product services list only the organizations that a user can access in that product. Check delegated execution separately from direct access.
- 5c9b181: Allow Delino Console as the default browser origin for SandCrew, SandFlow and Gateway Cloud. Remove the old web app origins from development and production defaults.
- da01045: Run scheduled and pending workflows in a Rust worker that can resume existing runs and scale separately from the Go API.
- 56e5947: Load the SandFlow editor in Console with the selected organization. Support Accounts authorization for private workflows and background execution. Report first use after a workflow save commits.
- a2d6618: Update `github.com/jackc/pgx/v5` to 5.14.0 (GHSA-w722-7wvf-5whx,
  GHSA-xj8m-whmx-jxhc, GHSA-6h54-xp68-7vc5).
- 0d95751: Update the container base image from Debian 12 to Debian 13.

## 0.0.1

### Patch Changes

- d20cdd7: Author and monitor durable TypeScript and goal workflows, recover failed steps and manage workflow memory.
- c2c44a1: Share the CORS handling of the OwnSand, SandCrew, SandFlow and SandRun APIs. The responses do not change.
