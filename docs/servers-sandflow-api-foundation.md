# SandFlow control plane

## Scope

`servers/sandflow-api/` owns the hosted workflow service. It stores private workflow definitions, triggers, memory and runs. The [engine](servers-sandflow-engine.md) decides each next step. The [executor](servers-sandflow-executor.md) sends work to public sandbox and agent APIs.

## Runtime and Language

The Go service runs behind Caddy on the shared VPS at `https://sandflow.api.delino.io`. It serves Connect RPC, HTTP/1.1 and h2c on `ADDR` (development default `127.0.0.1:8095`), `GET /healthz` and optional Prometheus metrics on a separate `METRICS_ADDR`. The image listens on port 8080 with the deployment settings. Use Infisical folder `/servers/sandflow-api`.

By default the API starts the sibling `sandflow-worker` executable after migrations and waits for its PostgreSQL connection before serving traffic. An unexpected worker exit stops the API. Use `-worker <path>` to select the executable. To scale the processes separately, start the API with `-api-only`, then start one or more Rust workers with the same database and execution settings. Workers have no inbound listener. Each runs one scheduler and four execution loops. A turn has a 50-second deadline within a one-minute lease. An interrupted worker leaves the lease for recovery.

Set `DATABASE_URL`, `LOGTO_ISSUER`, `LOGTO_TOKEN_ENDPOINT`, `LOGTO_M2M_CLIENT_ID` and `LOGTO_M2M_CLIENT_SECRET`. The issuer's `/jwks` path supplies signing keys. `LOGTO_JWKS_URL` overrides it. `CORS_ORIGINS` lists comma-separated browser origins and defaults to `https://console.delino.io`. `SANDRUN_API_URL` and `SANDCREW_API_URL` default to the public service origins. Use the standard telemetry settings. The server applies embedded goose migrations at startup.

### Schedule overlap rollout

Before enabling schedule overlap protection on an existing database, pause concurrent deployments and disable any process manager that could restart an older worker during the transition. Stop every worker that can start scheduled runs without checking for unfinished runs, including workers supervised by bundled API containers and workers deployed separately. Confirm those processes have exited before starting any new workers against the database. An older scheduler can obtain the workflow lock and start an overlapping run even when the new scheduler has already started.

The [bundled VPS deployer](repository-workflow-contract.md#sandflow-schedule-overlap-compatibility) starts the scheduler before switching the API route. It cannot perform the first protected rollout while an incompatible bundled container is running. If the operator approves a maintenance window, stop the incompatible containers and retain them for the route switch. API traffic resumes when Caddy switches to a healthy replacement. If the replacement fails, keep the old schedulers stopped and deploy a compatible image to restore the API.

For separate processes, an older API that supports the database and archive format can keep serving with `-api-only` while the workers are replaced. Apply the new migrations before starting the new workers. Execution loops recover interrupted turns after their leases expire. A phased VPS rollout would need the deployer to start and route to a healthy `-api-only` replacement first, confirm all old schedulers have exited, then enable the protected workers. The current deployer passes no API arguments and has no separate worker activation step. An operator must choose a rollout path and confirm API availability and rollback requirements before the first production rollout.

Keep all schedulers on a version with overlap protection after the rollout. Use a compatible bundled image for rollback. Rolling the API back to an older compatible reader requires separate `-api-only` processes and workers with overlap protection. Starting a bundled legacy image or a legacy standalone worker restores its old scheduling behavior and forfeits the guarantee.

### Run archive configuration

Use a private Cloudflare R2 bucket for each environment. Set `R2_ENDPOINT` to the HTTPS S3 account origin, `R2_BUCKET` to the bucket name and `R2_ACCESS_KEY_ID` and `R2_SECRET_ACCESS_KEY` to credentials with read and write access to that bucket. Only the API needs these settings. A loopback HTTP endpoint is valid for tests. The API rejects partial settings.

For an existing installation, deploy the archive reader to all API replicas before enabling uploads. With all four settings absent, the API logs a warning and keeps new histories in Postgres. Drain unconfigured replicas when enabling R2. Keep all replicas on the same bucket and configuration after the first upload. Earlier API versions cannot read archived rows. Do not expire objects while the database references them. Restore the bucket with the database.

### Shared directory

Set `ACCOUNTS_API_URL` to `https://accounts.api.delino.io` to switch the entire service to the Delino organization directory. Before switching, drain the previous workers, configure the SandFlow machine client for `accounts:product-access` and register it as `sandflow` in Accounts. Switch the console, SandRun and SandCrew execution organizations together. Do not mix replicas with different directory settings. When unset, only the standalone API and its original records are available. Neither mode reads or schedules records from the other. The migration does not delete or assign existing records.

In shared mode, check the selected organization and authenticated subject with Accounts on each request. Use the current membership ID and owner together for private definitions, history and memory. Even a product administrator cannot read another user's workflows. Do not reuse a previous membership on rejoin. The profile list and definition must use the selected organization. Recheck the saved membership before each scheduled start and execution turn. On failure do not dispatch work. Retry a blocked timer after one minute and a blocked claim after lease expiry. Never hold a database transaction while waiting for Accounts.

Save a pending activation with the local workflow transaction. The API activation loop notifies Accounts only after commit. Retry an unavailable directory after 30 seconds. Remove acknowledged entries and discard entries for memberships that no longer have a grant. Opening a workflow or listing profiles does not activate SandFlow.

## Users and Operators

Each Logto user manages their own workflows. Organization membership and permission to use the selected Linux dev session profile are enforced by the downstream services on the user's behalf.

## Interfaces and Contracts

The [Connect contract](protos-sandflow-api-contract.md) defines `WorkflowService`. Every operation requires a Logto user access token for the API resource `https://sandflow.api.delino.io` with scope `sandflow:use`. Never accept an acting-user header at this API.

- ListRunnerProfiles without an organization returns the caller's SandRun organizations. An organization ID selects its Linux dev session profiles. The service forwards the SandRun page token. SandCrew checks eligibility before it creates a session.
- SaveWorkflow creates a workflow or replaces a specified revision. Choose a TypeScript module or a goal, constraints, an organization, a runner profile and an agent vendor. Unattended delegation needs explicit opt-in. Edits affect future runs. ListWorkflows returns the owner's definitions.
- StartRun accepts a manual request or an authenticated event matching the workflow's event name. The caller supplies a unique request UUID per delivery. Retrying that delivery returns the original run. An interval from 60 seconds to 365 days enables scheduled runs. A delayed scheduler coalesces missed intervals into one due start. It skips that start when any run of the workflow is unfinished, including running, waiting and paused runs. The next due time advances by one interval from the check. Only succeeded and cancelled runs count as finished. Manual and event starts remain available while a run is unfinished.
- ListRuns returns recent summaries. GetRun returns the complete execution history. It accepts run UUIDs in any letter case and returns the same history before and after archival. Intervene targets a run and, where required, a specific step. Retry, manual resolution of paused commands or agents, approval, rejection, event delivery and cancellation follow the engine's state machine. A worker currently advancing a step may briefly prevent an intervention.
- ListMemory returns revisions newest first and supports PostgreSQL full-text search. SaveMemory replaces the current Markdown document at the expected revision. An empty document deletes the revision history and leaves an empty revision marker. Runs pin their starting memory. A successful manager can publish a nonempty replacement for the revision the run started from. Only an owner edit can delete history. Deleting memory does not erase evidence already included in a run.

ListWorkflows, ListRuns and ListMemory return up to 20 entries per page, newest first. Pass the response's `next_page_token` unchanged as `page_token` with the same filters. An empty token ends the list. Workflow names and event names allow 200 UTF-8 bytes. The source allows 128 KiB, constraints 16 KiB and JSON inputs, manual values and Markdown documents 64 KiB each. Search queries allow 512 bytes.

## Storage

PlanetScale Postgres stores definitions, memory revisions, run summaries and the full state of runs that can still advance. New workflow and run IDs use UUID v7. Client delivery UUIDs also support random browser UUIDs. A run stores the exact definition and execution settings needed after restart. Serialized state uses binary columns to preserve JSON values without PostgreSQL numeric conversion. Under the same workflow lock used by StartRun, the scheduler checks for unfinished runs and advances the due time in the transaction that inserts a run or records a skip. A skip increments the workflow's count, records the time and logs `sandflow_schedule_skipped` with the workflow ID after commit. SaveWorkflow and ListWorkflows return the stored skip count and time. Workers claim due runs with expiring, fenced leases and save the engine state after each turn. A crash releases a run for recovery when its lease expires. The worker never holds a database transaction across an external call.

The API and worker store the finish time with each terminal state transition. The API migration backfills finish times in batches from existing summaries, including archived runs. At startup and every minute the API reconciles terminal summaries that older replicas wrote without a finish time. The scheduler reads summaries for runs without a finish time under the workflow lock. A terminal summary stops the run from blocking the schedule as soon as the older writer commits it.

### Completed run histories

The API checks existing and new runs in its directory mode. It archives only succeeded and cancelled runs. Waiting and paused runs stay in Postgres even when they have no wake time. A state change queues them for another check. The API also runs the archive loop in `-api-only` mode.

The API uploads the unchanged execution JSON to `runs/<run_id>/<sha256>.json`. It reads the object back and compares its bytes before it replaces the inline state with the digest and size in one database update. A failed or interrupted attempt keeps the inline state readable. Another replica can retry the same key after one minute. No database transaction spans an R2 request.

`ListRuns` uses only the database summary. `GetRun` and matching `StartRun` retries first check the owner and membership in Postgres. The API reads the archive itself because the execution JSON includes private continuation data. It never returns a signed URL or the raw snapshot. It verifies the size and digest before decoding. Missing, unreadable or corrupt archives return `unavailable`. A delivery retry cannot start a replacement run. Archived runs reject interventions.

## Security

Every user query filters by the authenticated subject. No workflow may supply a machine credential, acting identity or service origin. The service grants the executor only the saved profile, organization, agent vendor and authenticated owner. SandRun and SandCrew receive separate Logto machine tokens with the respective `sandrun:act-for-user` and `sandcrew:act-for-user` scopes. Customer code runs only in a sandbox.

## Logging

Log RPC names, request IDs, statuses, worker failures and run IDs through the shared OpenTelemetry log bridge. If metric collection fails during an internal scrape, `GET /metrics` returns HTTP 500. The service logs exposition errors at error level through the same bridge. Keep bearer tokens, prompts, outputs, memory and database connection details out of logs.

## Build and Test

Run `pnpm --filter @servers/sandflow-api dev` to start development. Run `go test ./servers/sandflow-api/...` and `go vet ./servers/sandflow-api/...`. Archive tests use a local HTTP fixture and check recovery, owner isolation and delivery retries. Database integration tests use `SANDFLOW_TEST_DATABASE_URL` and isolated test databases. Build both executables with `pnpm --filter @servers/sandflow-api build`. For cross-language integration tests, also set `SANDFLOW_TEST_WORKER` to the absolute path of the worker binary. The Linux deployment build targets `x86_64-unknown-linux-musl` for the worker and includes its Rust notices.

## Dependencies and Integrations

The API uses the repository's Connect, pgx, goose, Logto and telemetry packages. The worker uses Tokio, SQLx, prost and Rustls. The API forwards the worker’s structured tracing events to the same telemetry bridge. The public SandCrew and SandRun APIs own authorization for each delegated operation.

## Change Triggers

Update the protocol, execution contracts and console together when behavior changes.

## References

- [Project](project-sandflow.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [Environment](repository-environment-contract.md)

## Execution billing

Map the SandFlow machine client to `sandflow` in Accounts and grant `accounts:report-usage`. Check billing before new manual and event starts, scheduled starts and worker turns in shared directory mode. On blocked, suspended, unlinked or unavailable status, reject starts and defer execution. History and cancellation remain accessible. The worker adds 1,000 micro-USD per newly successful command or agent step in the lease-guarded transaction that saves the run. The API delivers [usage reports](repository-billing-contract.md#usage-delivery), including in API-only mode.

## Archive storage billing

Use the SandFlow machine client and the `sandflow` service mapping for both meters. In shared directory mode, sample the verified R2 size of successful and cancelled run histories once per five-minute UTC window. Do not include inline state, failed uploads, memory, summaries or SandCrew transcripts. Store the organization from the immutable run summary with the verified size. For older verified archives, read the summary and check its run and organization IDs before the first sample. Never charge for past windows. Standalone runs have no directory membership and stay outside the sample.

Claim the window and record all organization totals in one transaction. Multiply stored bytes by 300 seconds. Charge 30,000 micro-USD per GiB per 730 hours and round up once per organization and window. Keep sampling during a billing block. Use the same [report delivery](repository-billing-contract.md#usage-delivery) as execution steps, even if R2 is temporarily unavailable. No history reads or retries add usage.
