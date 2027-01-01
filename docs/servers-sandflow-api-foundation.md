# SandFlow control plane

## Scope

`servers/sandflow-api/` owns the hosted workflow service. It stores private workflow definitions, triggers, memory and runs. The [engine](servers-sandflow-engine.md) decides each next step. The [executor](servers-sandflow-executor.md) sends work to public sandbox and agent APIs.

## Runtime and Language

The Go service runs behind Caddy on the shared VPS at `https://sandflow.api.delino.io`. It serves Connect RPC, HTTP/1.1 and h2c on `ADDR` (development default `127.0.0.1:8095`), `GET /healthz` and optional Prometheus metrics on a separate `METRICS_ADDR`. The image listens on port 8080 with the deployment settings. An invalid `ADDR` or `METRICS_ADDR` stops startup before any other service work. Use Infisical folder `/servers/sandflow-api`.

By default the API starts the sibling `sandflow-worker` executable after migrations and waits for its PostgreSQL connection before serving traffic. An unexpected worker exit stops the API. Use `-worker <path>` to select the executable. To scale the processes separately, start the API with `-api-only`, then start one or more Rust workers with the same database and execution settings. Workers have no inbound listener. Each runs one scheduler and four execution loops. A turn has a 50-second deadline within a one-minute lease. An interrupted worker leaves the lease for recovery. Only replicas enforcing membership checks can share the queue.

Set `DATABASE_URL`, `ACCOUNTS_API_URL`, `LOGTO_ISSUER`, `LOGTO_TOKEN_ENDPOINT`, `LOGTO_M2M_CLIENT_ID` and `LOGTO_M2M_CLIENT_SECRET`. The issuer's `/jwks` path supplies signing keys. `LOGTO_JWKS_URL` overrides it. `CORS_ORIGINS` lists comma-separated browser origins and defaults to `https://console.delino.io`. `OWNSAND_API_URL` (https://ownsand.api.delino.io), `SANDRUN_API_URL` and `SANDCREW_API_URL` default to the public service origins. Use the standard telemetry settings. The server applies embedded goose migrations at startup.

### Run archive configuration

Use a private Cloudflare R2 bucket for each environment. Set `R2_ENDPOINT` to the HTTPS S3 account origin, `R2_BUCKET` to the bucket name and `R2_ACCESS_KEY_ID` and `R2_SECRET_ACCESS_KEY` to credentials with read and write access to that bucket. Only the API needs these settings. A loopback HTTP endpoint is valid for tests. The API rejects partial settings.

With all four settings absent, the API logs a warning and keeps new histories in Postgres. Drain unconfigured replicas when enabling R2. Keep all replicas on the same bucket and configuration after the first upload. Do not expire objects while the database references them. Restore the bucket with the database.

### Shared directory

Require the [Accounts and machine settings](repository-environment-contract.md#required-hosted-product-settings) in the API and worker. Use the selected organization for Console, SandRun and SandCrew. Grant `accounts:product-access` and register the client as `sandflow` in Accounts. Records without a membership remain stored but cannot be read or scheduled.

Check the selected organization and authenticated subject with Accounts on each request. Use the current membership ID and owner together for private definitions, history and memory. Even a product administrator cannot read another user's workflows. Do not reuse a previous membership on rejoin. The profile list and definition must use the selected organization. Recheck the saved membership before each scheduled start and execution turn. If the membership or billing check fails, defer the timer or run for one minute and immediately check for other due work. Release the run lease when deferring and preserve the run history and step state. The worker resumes the deferred work when it is due and the same membership has access with billing allowed. Never hold a database transaction while waiting for Accounts.

Save a pending activation with the local workflow transaction. The API activation loop notifies Accounts only after commit. Retry an unavailable directory after 30 seconds. Remove acknowledged entries and discard entries for memberships that no longer have a grant. Opening a workflow or listing profiles does not activate SandFlow.

## Users and Operators

Each Logto user manages their own workflows. Organization membership and permission to use the selected Linux dev session profile are enforced by the downstream services on the user's behalf.

## Interfaces and Contracts

The [Connect contract](protos-sandflow-api-contract.md) defines `WorkflowService` and `ApiKeyService`. Except for the personal keys below, every operation requires a Logto user access token for the API resource `https://sandflow.api.delino.io` with scope `sandflow:use`. Never accept an acting-user header at this API.

- SubmitProgram takes a name, TypeScript source, organization, optional input JSON, optional default vendor and optional runner profile. The API inserts an immutable inline definition, activation and run in one transaction. A unique lowercase UUID v7 identifies a delivery per owner and membership. Concurrent retries return that run, including after archival or a billing block. Reusing the ID with changed parameters returns `already_exists`. Inline definitions stay out of ListWorkflows, editing, memory writes and StartRun. The returned workflow ID works with ListRuns.
- SendEvent uses the intervention lock and lease check. Supply a nonblank event name of up to 256 UTF-8 bytes and at most 64 KiB of valid JSON. A step ID selects one matching current waiter. Without one, all matching current waiters resolve together. No match returns `failed_precondition`. No event is buffered.
- WatchRun sends the authorized history immediately, checks the summary every second and streams changed histories. Every 20 seconds it rechecks membership and the product grant, checks key validity for key callers and sends a keepalive. Success, cancellation, loss of access or rotation after 13 minutes closes the stream.
- ListRunnerProfiles requires the selected organization ID and lists its Linux dev session profiles. The service forwards the SandRun page token. SandCrew checks eligibility before it creates a session.
- SaveWorkflow creates a workflow or replaces a specified revision. Choose a TypeScript module or a goal, constraints, an organization and optionally a runner profile. Omitting the profile selects direct OwnSand execution. Goals require an agent vendor. TypeScript may select vendors per call. Unattended delegation needs explicit opt-in. Edits affect future runs. The service drops unknown fields from the definition before it stores and returns it. ListWorkflows returns the owner's definitions. Both responses include the time of the last skipped scheduled start and the total number of skips for the workflow. Saves ignore supplied skip fields.
- StartRun accepts a manual request or an authenticated event matching the workflow's event name. The caller supplies a unique lowercase UUID v7 per delivery. Retrying that delivery returns the original run. An interval from 60 seconds to 365 days enables scheduled runs. A delayed scheduler coalesces missed intervals. It skips a due start if any run of the same workflow is running, waiting or paused, regardless of how that run started. It records the skip and sets the next due time to one interval later. The first eligible due time after all earlier runs succeed or are cancelled starts one run. Manual and event starts remain available while earlier runs are unfinished.
- ListRuns returns recent summaries. GetRun returns the complete execution history. It accepts run UUIDs in any letter case and returns the same history before and after archival. Intervene targets a run and, where required, a specific step. Retry, manual resolution of paused commands or agents, approval, rejection, event delivery and cancellation follow the engine's state machine. A worker currently advancing a step may briefly prevent an intervention.
- ListMemory returns revisions newest first and supports PostgreSQL full-text search. SaveMemory replaces the current Markdown document at the expected revision. An empty document deletes the revision history and leaves an empty revision marker. Runs pin their starting memory. A successful manager can publish a nonempty replacement for the revision the run started from. Only an owner edit can delete history. Deleting memory does not erase evidence already included in a run.

ListWorkflows, ListRuns and ListMemory return up to 20 entries per page, newest first. Pass the response's `next_page_token` unchanged as `page_token` with the same filters. An empty token ends the list. Workflow names and event names allow 200 UTF-8 bytes. The source allows 128 KiB, constraints 16 KiB and JSON inputs, manual values and Markdown documents 64 KiB each. Search queries allow 512 bytes.

### Personal API keys

Only a Logto user with `sandflow:use` may create, list or revoke their own keys for the selected organization and current membership. Use a name of 1–64 characters and optionally a future expiry. Creation returns `sandflow_` followed by 32 random bytes encoded as unpadded base64url. Persist only the SHA-256 digest and display metadata. Return the secret once. List newest first with active, expired or revoked state and last use. Revocation is idempotent.

Use the key as a bearer credential with the organization header for any WorkflowService RPC. Key administration returns `permission_denied` to a key. Every call checks expiry, revocation, Accounts membership and the SandFlow grant. A denied grant or a different membership invalidates all keys for the original membership on detection. An Accounts outage fails closed without revoking keys. Rejoining cannot restore old keys. A key delegates work as its Logto owner and never reaches a guest or a downstream service.

## Storage

PlanetScale Postgres stores definitions, memory revisions, run summaries and the full state of runs that can still advance. New workflow and run IDs use UUID v7. A run stores the exact definition and execution settings needed after restart. Serialized state uses binary columns to preserve JSON values without PostgreSQL numeric conversion. The scheduler checks for unfinished runs under the same workflow lock as StartRun. It advances the due time in the transaction that inserts a scheduled run or records a skip. When the scheduler cannot decode a due definition, it defers that workflow by one minute, logs its workflow ID and continues with other due workflows. The API and worker store the finish time when a run succeeds or is cancelled. The API backfills historical finish times and reconciles completion records from older replicas at startup and every minute. Workers claim due runs with expiring, fenced leases and save the engine state after each turn. A crash releases a run for recovery when its lease expires. The worker never holds a database transaction across an external call.

### Completed run histories

The API checks runs with a directory membership. It archives only succeeded and cancelled runs. Waiting and paused runs stay in Postgres even when they have no wake time. A state change queues them for another check. The API also runs the archive loop in `-api-only` mode.

The API uploads the unchanged execution JSON to `runs/<run_id>/<sha256>.json`. It reads the object back and compares its bytes before it replaces the inline state with the digest and size in one database update. A failed or interrupted attempt keeps the inline state readable. Another replica can retry the same key after one minute. No database transaction spans an R2 request.

`ListRuns` uses only the database summary. `GetRun` and matching `StartRun` retries first check the owner and membership in Postgres. The API reads the archive itself because the execution JSON includes private continuation data. It never returns a signed URL or the raw snapshot. It verifies the size and digest before decoding. Missing, unreadable or corrupt archives return `unavailable`. A delivery retry cannot start a replacement run. Archived runs reject interventions.

## Security

Every user query filters by the authenticated subject. No workflow may supply a machine credential, acting identity or service origin. The executor pins the organization and authenticated owner. A program can choose resources and vendors only within downstream permissions. OwnSand, SandRun and SandCrew receive separate Logto machine tokens with the respective `ownsand:act-for-user`, `sandrun:act-for-user` and `sandcrew:act-for-user` scopes. Customer code runs only in a sandbox.

## Logging

Log RPC names, request IDs, statuses and worker failures through the shared OpenTelemetry log bridge. Include the failure stage and the selected run or workflow ID in worker failure records, and run IDs and workflow IDs in scheduler deferral and skip records. If metric collection fails during an internal scrape, `GET /metrics` returns HTTP 500. The service logs exposition errors at error level through the same bridge. Keep bearer tokens, prompts, outputs, memory and database connection details out of logs.

Include the Logto user ID in RPC logs after validating a user token, including when the token lacks the required scope. For each authentication rejection, log the API resource and one reason with the RPC name and request ID. Distinguish an unavailable signing key set from an unknown signing key. Keep the unavailable reason through the retry cooldown for uncached keys. Use a separate reason when the request ends while waiting for the key set. Omit machine subjects and unvalidated identities.

Log the error type and PostgreSQL SQLSTATE when available for unexpected RPC failures. For runner profile lookup failures, log the failed step and its Connect code with the request ID. Omit request content and error messages from these records.

## Build and Test

Run `pnpm --filter @servers/sandflow-api dev` to start development. Run `go test ./servers/sandflow-api/...` and `go vet ./servers/sandflow-api/...`. Archive tests use a local HTTP fixture and check recovery, owner isolation and delivery retries. Database integration tests use `SANDFLOW_TEST_DATABASE_URL` and isolated test databases. Build both executables with `pnpm --filter @servers/sandflow-api build`. For cross-language integration tests, also set `SANDFLOW_TEST_WORKER` to the absolute path of the worker binary. The Linux deployment build targets `x86_64-unknown-linux-musl` for the worker and includes its Rust notices.

## Dependencies and Integrations

The API uses the repository's Connect, pgx, goose, Logto and telemetry packages. The worker uses Tokio, SQLx, prost and Rustls. The API forwards the worker’s structured tracing events to the same telemetry bridge. The public OwnSand, SandCrew and SandRun APIs own authorization for each delegated operation.

## Change Triggers

Update the protocol, execution contracts and console together when behavior changes.

## References

- [Project](project-sandflow.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [Environment](repository-environment-contract.md)

## Execution billing

Map the SandFlow machine client to `sandflow` in Accounts and grant `accounts:report-usage`. Check billing before new manual and event starts, scheduled starts and worker turns. On blocked, suspended, unlinked or unavailable status, reject starts and defer execution. History and cancellation remain accessible. The worker adds 1,000 micro-USD (one credit) for each newly successful `COMMAND`, `AGENT` (including crew.run and crew.attach), `CREW_SEND`, `SANDBOX_PROVISION`, `SANDBOX_EXEC` or `SANDBOX_SNAPSHOT` step in the lease-guarded transaction that saves the run. A normal sandbox exec exit returns its code and counts even when nonzero. Legacy command failures do not count. Device listing, file reads and writes, pause, resume, release, script guests and replay, manager turns, waits, approvals, events, polling, failed attempts, manual resolutions and redelivery add no step charge. Downstream resource charges are separate. The API delivers [usage reports](repository-billing-contract.md#usage-delivery), including in API-only mode.

## Archive storage billing

Use the SandFlow machine client and the `sandflow` service mapping for both meters. Sample the verified R2 size of successful and cancelled run histories once per five-minute UTC window. Do not include inline state, failed uploads, memory, summaries or SandCrew transcripts. Store the organization from the immutable run summary in the same update as the verified size. Sample only archives with both values. Never infer a missing payer from a workflow or run summary. Never charge for past windows.

Claim the window and record all organization totals in one transaction. Multiply stored bytes by 300 seconds. Charge 30,000 micro-USD per GiB per 730 hours and round up once per organization and window. Keep sampling during a billing block. Use the same [report delivery](repository-billing-contract.md#usage-delivery) as execution steps, even if R2 is temporarily unavailable. No history reads or retries add usage.
