# servers-sandcrew-api foundation contract

## Scope

This contract owns the `sandcrew-api` control plane of [`sandcrew`](project-sandcrew.md) at `servers/sandcrew-api/` (`planned`). The control plane is the system of record for SandCrew organization settings, vendor credentials, session secrets, sessions, transcripts and Web Push subscriptions. It creates, pauses, resumes and deletes the SandRun dev session of each session, installs and starts the [bridge](cmds-sandcrew-bridge-foundation.md) in it, collects the bridge events, stores them as transcripts and serves them to the [console](apps-sandcrew-console-foundation.md).

The control plane runs no agent and no customer code. It is licensed under `FSL-1.1-ALv2` according to the [license contract](repository-license-contract.md).

Layout, following the `sandrun-api` server conventions:

- `servers/sandcrew-api/cmd/sandcrew-api/`: process entry point.
- `servers/sandcrew-api/internal/`: `config`, `server` (HTTP handler, `GET /healthz` and CORS), `api` (Connect handlers, authentication, authorization and rate limits), `auth` (Logto access tokens), `membership` (the SandRun membership cache and the reconciliation job), `sandrun` (the delegated SandRun client), `secrets` (encryption), `sessions` (the session state machine, pause and retention timers), `collector` (exec streams, guest log recovery and the tail), `transcripts` (R2 chunks), `bridgedist` (the embedded bridge binaries), `notify` (Web Push), `analytics` (PostHog), `lease`, `jobs` and `db` (Postgres pool and migrations).
- `servers/sandcrew-api/package.json`, `turbo.json`, `.env.example` and `Dockerfile`: workspace wiring, the `deploy` field and the container image.

## Runtime and Language

- Language: Go in the root module `github.com/delinoio/mono`. Import path: `github.com/delinoio/mono/servers/sandcrew-api/...`. Logging: `log/slog` with the OpenTelemetry log bridge.
- Runtime: one long-running process that serves Connect handlers on `ADDR` and metrics in the Prometheus format on `METRICS_ADDR`.
- Replicas and lease: like `sandrun-api`, the service runs as one replica, and a deployment briefly runs the new container next to the old one. Only the instance that holds the lease row in Postgres runs the background components: the collector, the pause, resume and retention timers, the transcript flusher, the membership reconciliation job, the notification sender, the pending deletion retries and the daily re-encryption job. Any instance serves the public RPCs, including the streams.
- Deployment: a Docker container on the shared VPS through the [deployment workflow](repository-workflow-contract.md#deployment-workflow) with the `deploy` target `vps`, the service `sandcrew-api`, the host name `sandcrew.api.delino.io` and the container port `8080`. Releases use changesets. Database migrations stay compatible with the previous release during a deployment and a rollback (add columns and tables first, remove them in a later release).
- Container image: the image embeds the bridge binaries of the release targets (`linux-amd64`, `linux-arm64`, `windows-amd64`, `windows-arm64` and `darwin-arm64`), built from `cmds/sandcrew-bridge/` of the same commit with its `build:binaries` script, with their SHA-256 digests.
- Database: PlanetScale Postgres. Migration tool: goose, like `sandrun-api`.
- Object storage: one Cloudflare R2 bucket for transcript chunks.
- Development ports (recorded when the path is created): `127.0.0.1:18700` for HTTP and `127.0.0.1:19700` for metrics.

### Configuration

The server reads these environment variables without a service prefix, with the same parsing rules as `sandrun-api`. A value that fails validation stops the server at startup.

| Variable                    | Required | Default                          | Rule                                                                                     |
| --------------------------- | -------- | -------------------------------- | ---------------------------------------------------------------------------------------- |
| `ADDR`                      | no       | `127.0.0.1:18700`                | `host:port` of the HTTP/1.1 and h2c listener.                                            |
| `METRICS_ADDR`              | no       | empty (listener off)             | `host:port` of the metrics listener.                                                     |
| `LOG_LEVEL`                 | no       | `info`                           | `debug`, `info`, `warn` or `error`.                                                      |
| `DATABASE_URL`              | yes      |                                  | Postgres connection URL.                                                                 |
| `RUN_MIGRATIONS`            | no       | `true`                           | Apply the embedded migrations at startup.                                                |
| `LOGTO_ISSUER`              | yes      |                                  | Logto issuer, `<tenant endpoint>/oidc`.                                                  |
| `LOGTO_JWKS_URL`            | no       | `LOGTO_ISSUER` + `/jwks`         | Key set URL.                                                                             |
| `LOGTO_AUDIENCE`            | no       | `https://sandcrew.api.delino.io` | Expected `aud`.                                                                          |
| `LOGTO_TOKEN_ENDPOINT`      | yes      |                                  | Logto token endpoint for the machine-to-machine client credentials grant.                |
| `SANDRUN_M2M_CLIENT_ID`     | yes      |                                  | Machine-to-machine application ID for `https://sandrun.api.delino.io`.                   |
| `SANDRUN_M2M_CLIENT_SECRET` | yes      |                                  | Its secret. Service secret.                                                              |
| `SANDRUN_API_ORIGIN`        | no       | `https://sandrun.api.delino.io`  | Origin of the SandRun API.                                                               |
| `CORS_ORIGINS`              | no       | `https://sandcrew.delino.io`     | Comma-separated origins, with the SandRun format rules.                                  |
| `SANDCREW_SECRET_KEYS`      | yes      |                                  | Service secret; see [Credentials and secrets](#credentials-and-secrets).                 |
| `R2_ENDPOINT`               | yes      |                                  | R2 S3 account endpoint.                                                                  |
| `R2_BUCKET`                 | yes      |                                  | Bucket of transcript chunks.                                                             |
| `R2_ACCESS_KEY_ID`          | yes      |                                  | R2 access key ID. Service secret.                                                        |
| `R2_SECRET_ACCESS_KEY`      | yes      |                                  | R2 secret access key. Service secret.                                                    |
| `VAPID_PUBLIC_KEY`          | no       | empty (Web Push off)             | VAPID public key (P-256, base64url). Set the three `VAPID_*` variables together or none. |
| `VAPID_PRIVATE_KEY`         | no       | empty                            | VAPID private key. Service secret.                                                       |
| `VAPID_SUBJECT`             | no       | empty                            | VAPID subject (`mailto:` or `https:` URL of the operators).                              |
| `POSTHOG_API_KEY`           | no       | empty (analytics off)            | PostHog project API key.                                                                 |
| `POSTHOG_HOST`              | no       | `https://us.i.posthog.com`       | PostHog ingestion host.                                                                  |
| `OTEL_*`                    | no       | empty (no OTLP export)           | Standard OpenTelemetry variables, read through the shared telemetry package.             |

## Users and Operators

- Members of SandRun organizations, through the [console](apps-sandcrew-console-foundation.md).
- `sandrun-api`, which `sandcrew-api` calls with its machine-to-machine token for the acting user.
- The bridge in each session sandbox, reached only through SandRun dev session RPCs.
- Web Push services of the browsers, PostHog, Cloudflare R2 and Logto.
- Operators who deploy and monitor the service.

## Interfaces and Contracts

- Business APIs: the public services of the [protos contract](protos-sandcrew-api-contract.md).
- Operational endpoints: `GET /healthz` without authentication, and `GET /metrics` on `METRICS_ADDR`.
- Browser access: CORS allows only `https://sandcrew.delino.io` in production and the console's loopback development origins locally.

### Authentication

- Every public RPC requires a Logto access token for the API resource `https://sandcrew.api.delino.io` with the scope `sandcrew:use`, validated according to the [authentication contract](repository-auth-contract.md#token-validation). The server rejects ID tokens and machine-to-machine tokens (a `sub` equal to `client_id`).
- Logto registration: the console is a single-page application that requests the resources `https://sandcrew.api.delino.io` (scope `sandcrew:use`). `sandcrew-api` has one machine-to-machine application with the scope `sandrun:act-for-user` of the resource `https://sandrun.api.delino.io`.
- Calls to SandRun: `sandcrew-api` gets a machine-to-machine access token with the client credentials grant, caches it until 60 seconds before its expiry, and sends it with the header `Delino-Acting-User: <Logto user ID>` on every SandRun call. The acting user is the caller of the public RPC, or the owner of the session for background work on that session. `sandcrew-api` calls SandRun for a user only after its own check of that user ([Authorization](#authorization)) or for work on a session that the user owns.

### Authorization

| Action                                                                                                      | `owner`       | `admin`       | `member`      |
| ----------------------------------------------------------------------------------------------------------- | ------------- | ------------- | ------------- |
| Change the SandCrew organization settings; set and delete organization vendor credentials                   | yes           | yes           | no            |
| Read the organization settings, list runner profiles, list organization credentials (without values)        | yes           | yes           | yes           |
| Set, list and delete the caller's own vendor credentials and session secrets                                | yes           | yes           | yes           |
| Create a session; list sessions and read the metadata of every session of the organization                  | yes           | yes           | yes           |
| Read the transcript, send input, cancel, change mode or options, resume, restart from transcript and delete | session owner | session owner | session owner |

- "Session owner" is the user who created the session. No role reads another user's transcript or sends input to another user's session. An `owner` or `admin` can end another user's dev session in the SandRun console; the SandCrew session then ends with `EXECUTOR_ENDED` and its transcript stays with its owner.
- A user without a membership in the organization gets `not_found` on every RPC with that `organization_id`. A session of another organization, or another user's session on an owner-only RPC, also gets `not_found`.
- Rate limits follow the [SandRun values](servers-sandrun-api-foundation.md#security): in-memory token buckets, 120 calls per client address per minute with a burst of 60, and in addition 60 input RPCs (`SendMessage`, `AnswerPermission`, `CancelTurn`, `SetSessionMode`, `SetSessionConfigOption`) per user per minute and 10 `CreateSession` and `RestartSessionFromTranscript` calls per user per minute and 60 per organization per minute. A rejected call fails with `resource_exhausted`.

### Membership

- Each RPC with an `organization_id` reads the caller's membership and role from SandRun `OrganizationService.GetOrganization` (delegated, `caller_role`). The server caches the result per user and organization for 30 seconds, also a `not_found`. `OrganizationService.ListOrganizations` of SandCrew reads SandRun `ListOrganizations` for the caller without the cache.
- When SandRun is unavailable and the cache has no fresh entry, the RPC fails with `unavailable`. The server never grants access from an expired entry.
- Every SandRun call checks the membership again in SandRun, so a user who left loses the ability to change dev sessions at once, and SandCrew reads end within the cache lifetime.
- Reconciliation job (lease holder, every 15 minutes, and 1 minute after startup): for each pair of organization and user that has SandCrew data (a session, a session creation intent, a user vendor credential or a session secret), and for each user recorded as `updated_by` of organization settings or organization credentials, the job reads the membership with the delegated `GetOrganization`. For a `not_found`, it deletes all data of that user in that organization, as [session deletion](#session-deletion) does for each session, without a SandRun call for dev sessions that SandRun already ended. When no checked user of an organization is a member any more (the organization was deleted, or every SandCrew user left), the job also deletes the organization settings and the organization vendor credentials. Each deletion writes a `membership_reconciled` log record with the organization ID, the user ID and the counts, never content.
- The job checks at most 20 pairs at the same time and continues after a failed pair; `unavailable` from SandRun keeps the data until the next run.

### Organization settings

- `pause_delay`: 1 minute to 24 hours, whole seconds. Default: 10 minutes.
- `paused_session_retention`: 1 to 365 days in whole days, or `unlimited`. Default: 30 days.
- `allowed_runner_profile_ids`: SandRun `DEV_SESSION` runner profile IDs of the organization. Default: empty, so a new organization has no allowed profile until an `owner` or `admin` selects one. The server checks each ID against SandRun `ListDevSessionProfiles` at update and rejects an unknown or not selectable profile with `invalid_argument`. A profile deleted in SandRun later stays in the list and is shown as missing.
- A profile is selectable when SandRun reports it without `max_ttl` (`ProfileIneligibility` `HAS_MAXIMUM_LIFETIME` otherwise), with network mode `OUTBOUND` (`NETWORK_NOT_OUTBOUND` otherwise) and with a guest OS that SandCrew supports. `WINDOWS` profiles get `GUEST_OS_UNSUPPORTED` until OwnSand supports the `OUTBOUND` network mode for Windows guests; the change that removes this rule updates this contract.
- A settings change applies to the next evaluation of each timer. It does not change a running pause or a scheduled deletion time that was already shown, except that a shorter retention can make a paused session expire earlier, and the console shows the new time.
- The settings, keyed by the SandRun organization ID, record `updated_by` and `update_time`.

### Credentials and secrets

- Vendor credentials: one credential per pair of scope and vendor (`ORGANIZATION` per organization, `USER` per organization and user). Kinds by vendor: `CLAUDE_CODE` accepts `API_KEY` and `CLAUDE_OAUTH_TOKEN`; `OPENAI_CODEX` accepts `API_KEY` and `CODEX_AUTH_JSON`. Another kind fails with `invalid_argument`. `CODEX_AUTH_JSON` must be a JSON object of at most 64 KiB; the server checks only that it parses.
- Selection at session start: the user credential of the vendor when one exists, otherwise the organization credential. Without either, `CreateSession` fails with `failed_precondition` and a message that tells the user to add a credential. The session records the ID of the selected credential and the `value_set_at` that it used.
- Session secrets: per organization and user, at most 100. A name matches `^[A-Za-z_][A-Za-z0-9_]{0,127}$`, is unique per user and organization, and must not start with `SANDCREW_` or equal a variable that the [bridge contract](cmds-sandcrew-bridge-foundation.md#vendors) reserves; a value is at most 32 KiB and must not contain a NUL character (U+0000), because an environment value cannot carry one; `SetSessionSecret` fails with `invalid_argument` for both. `CreateSession` takes secret IDs of the caller only, and their names and values together must encode to at most 192 KiB, so that the bridge exec stays within the SandRun limit of 256 KiB. The session stores the selected IDs, not the values.
- Injection: SandCrew passes the selected secrets and the model credential to the bridge exec as environment values, except `CODEX_AUTH_JSON`, which SandCrew writes as a guest file before the exec ([bridge contract](cmds-sandcrew-bridge-foundation.md#start)). Each exec that SandCrew starts in a session, at start and after a resume when the bridge process must start again, reads the current stored values of the selected secrets again. A deleted secret is omitted, and the session continues.
- Codex `auth.json` updates: on a `credential_update` event, the collector reads the guest file `.sandcrew/codex-home/auth.json` of the [bridge contract](cmds-sandcrew-bridge-foundation.md#state-directory) with `ReadDevSessionFile`, checks that it is a JSON object of at most 64 KiB and replaces the stored value of the credential that the session uses, with `updated_by` `AGENT_REFRESH`. It does not replace the value when a user set the credential after the session started (a newer `value_set_at`), or when the credential was deleted. The event and the file content are never stored in the tail or a transcript and never logged; a failed update increments the metric `sandcrew_credential_update_failures_total` and logs the kind and the session ID.
- Encryption: every credential and secret value is encrypted with AES-256-GCM. Each value records its key ID. The associated data is the organization ID, the owner user ID (empty for organization credentials), the kind (`vendor_credential` or `session_secret`) and the entity ID, so a value copied to another row does not decrypt.
- `SANDCREW_SECRET_KEYS` uses the format and rotation rules of [`SANDRUN_SECRET_KEYS`](servers-sandrun-api-foundation.md#secrets): a comma-separated list of `<key ID>:<key>`, the first entry encrypts, every entry decrypts, and a daily job of the lease holder re-encrypts values of old keys and logs the count. A missing or invalid value stops the server at startup.
- The API is write-only: it returns names, kinds, scopes and the creation and update times, never values. The server decrypts a value only for the exec or file write that uses it.

### Session lifecycle

Creation:

- `CreateSession` and `RestartSessionFromTranscript` take a required `client_request_id` (UUID v7). The client creates it once for a user action and repeats it in every retry of that action. After the checks of the membership, the runner profile (it is in `allowed_runner_profile_ids` and selectable), the vendor credential and the secret IDs, the server creates the session in three steps. The durable creation intent between step 1 and step 3 lets the server link or delete the dev session after a lost response or a restart, because SandRun `CreateDevSession` has no idempotency key.
  1. Intent: in one transaction, the server inserts a row of `session_creation_intents` in the phase `PENDING`. It holds a new session ID (UUID v7), the organization, the owner, the `client_request_id`, a fingerprint of the request, the validated request (vendor, runner profile, label, mode and options, the selected credential ID and its `value_set_at`, the secret IDs, the previous session ID) and the encoded first `BridgeInput`. If a session or an intent of the same organization, owner and `client_request_id` exists, the server inserts nothing. With an equal fingerprint, it returns that session (the first result) or resolves that intent as in the recovery below. With a different fingerprint, it fails with `invalid_argument`.
  2. Remote create: the server calls SandRun `CreateDevSession` for the owner with the label `sandcrew <session ID>` and a deadline of 30 seconds, after it sets `attempted_at` of the intent. The update commits before the call, and the server sends the call only when the update changed the intent row. Otherwise the call fails with `unavailable`.
  3. Commit: with the returned dev session ID, the server stores the session, in the state that the state table below gives for the returned dev session state (`QUEUED` while the dev session is `QUEUED`), with the dev session ID, the `client_request_id` and the fingerprint, and the first message as a pending input, and deletes the intent, in one transaction. A repeated `client_request_id` returns the first result while the session exists.
- Failures of the creation:
  - A definitive SandRun rejection (`invalid_argument`, `not_found`, `permission_denied`, `failed_precondition` or `resource_exhausted`) means that SandRun created no dev session. The server deletes the intent and returns the error (the session limit error below). A retry with the same `client_request_id` starts at step 1 again.
  - A result that does not tell whether SandRun created the dev session (`unavailable`, `deadline_exceeded`, a lost response, a connection error or a restart of the server) keeps the intent in `PENDING`. The call fails with `unavailable`, and the client retries with the same `client_request_id`. SandCrew never calls `CreateDevSession` again for an intent in `PENDING` before the recovery below proved that no dev session exists.
  - If the commit transaction fails because of the database (or its outcome is unknown), the intent stays in `PENDING` and the recovery adopts the dev session. If it fails with an error that a retry cannot fix (for example a constraint violation), the server sets the phase `CLEANUP` with the dev session ID, deletes the dev session with `DeleteDevSession` (a `not_found` counts as done) and then deletes the intent. It retries a failed deletion with backoff (1 second to 1 minute) until it succeeds.
- Recovery of an intent in `PENDING` (resolver): the resolver is the creating call, a client retry with the same `client_request_id`, or the lease holder's recovery job (1 minute after startup and then every minute). One resolver works on an intent at a time, under a Postgres advisory lock on the session ID that ends with its connection. The creating call takes this lock before the intent transaction commits, so another resolver cannot take the intent of a call that still runs. A retry that cannot take the lock fails with `unavailable`; the job skips the intent. A resolver reads the intent again after it takes the lock.
  - No attempt: an unset `attempted_at` means that SandCrew never called `CreateDevSession` for the intent, so no dev session exists. The resolver deletes the intent at once, only while `attempted_at` is still unset, with no settle delay and no SandRun read, and records the result `NOT_CREATED`. When the delete removes no row, the resolver reads the intent again. A client retry then starts at step 1 with a new session ID in the same call. The job only deletes the intent and never calls `CreateDevSession`. The settle delay, the lookup, the match and the no match rules below apply only to an intent with a set `attempted_at`.
  - Settle delay: the resolver reads SandRun only when `attempted_at` is at least 60 seconds old (twice the call deadline), so that a call that was cut off cannot commit any more. A retry before that fails with `unavailable` and the message `The session is still being created. Try again in a moment.`.
  - Lookup: the resolver lists the owner's dev sessions with the delegated `ListDevSessions` (`owned_by_caller`, the runner profile of the intent, `include_ended` true) through all pages. SandRun has no label filter, so SandCrew compares the label itself. A dev session matches when its label is exactly `sandcrew <session ID>` and its runner profile ID equals the intent's. The session ID is a new UUID v7, so at most one dev session matches.
  - Match: the resolver adopts the dev session with step 3 of the creation. The session starts in the state that the dev session reports, and an already ended dev session ends the session by the normal end rules.
  - No match: SandRun created no dev session, so the resolver deletes the intent. The client's retry then starts at step 1 with a new session ID.
  - A delegated read that fails with `unavailable` keeps the intent until the next run. A `not_found` for the owner's membership deletes the intent: SandRun ended the dev sessions of a user who left, and the [membership reconciliation](#membership) deletes the intents of the pair as well.
  - Each resolution writes a `session_creation_resolved` log record with the session ID, the intent phase, the result (`ADOPTED`, `NOT_CREATED`, `CLEANED_UP` or `MEMBER_LEFT`) and the dev session ID when there is one, and increments `sandcrew_session_creation_recoveries_total` by `result`.
- A SandRun `resource_exhausted` for `max_dev_sessions_per_user` fails `CreateSession` with `resource_exhausted` and the message `You have reached the session limit of this organization. Delete a session or ask an administrator.`. Paused sessions count, because SandRun counts paused dev sessions. SandCrew has no session limit of its own.
- When the dev session is `RUNNING`, the lease holder selects the bridge release target from the profile's guest OS and the guest architecture (a short probe exec: `uname -m` on Linux and macOS, `cmd /c echo %PROCESSOR_ARCHITECTURE%` on Windows), writes the bridge binary and checks its size, writes the start configuration (`BridgeStartConfig` as protobuf JSON in `start.json`) and, for `CODEX_AUTH_JSON`, the credential file, and starts the bridge with `ExecDevSession` ([bridge contract](cmds-sandcrew-bridge-foundation.md#start)). Until then, the session state follows the state table below: it stays `QUEUED` while the dev session is `QUEUED`, also while it waits for capacity, and it is `STARTING` only while the dev session is `STARTING`, or `RUNNING` before the bridge `hello` event.
- The first message, and every input that arrives before the bridge accepts input, is kept in the `pending_inputs` table and written to the inbox after `hello`.

States:

| SandCrew state      | Condition                                                                                                                                                     |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `QUEUED`            | The dev session is `QUEUED`.                                                                                                                                  |
| `STARTING`          | The dev session is `STARTING`, or `RUNNING` before the bridge `hello` event.                                                                                  |
| `RUNNING`           | The bridge reported `AgentActivity` `STARTING` or `WORKING`, or an input is pending in the inbox.                                                             |
| `WAITING_FOR_INPUT` | The bridge reported `IDLE` (a turn ended) or `WAITING_FOR_PERMISSION` (in `ASK` mode), and no input is pending.                                               |
| `PAUSING`           | SandCrew asked SandRun to pause, and the dev session is not yet `PAUSED`.                                                                                     |
| `PAUSED`            | The dev session is `PAUSED`.                                                                                                                                  |
| `RESUME_QUEUED`     | The dev session is `RESUME_QUEUED` (the resume waits for capacity on the device).                                                                             |
| `RESUMING`          | The dev session is `RESUMING`, or `RUNNING` again before the collector caught up with the guest event log.                                                    |
| `DISCONNECTED`      | SandRun reports the device of the dev session as `OFFLINE`, in any non-terminal state after `STARTING`. The previous state returns when it is `ONLINE` again. |
| `ENDED`             | See the end reasons below.                                                                                                                                    |

End reasons:

| `SessionEndReason`         | Cause                                                                                                                                                                                                                                                          |
| -------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `START_FAILED`             | The dev session failed with `RUNNER_START_FAILED` or `NO_ELIGIBLE_DEVICE`, the bridge could not be written or started, or the bridge reported `AGENT_INSTALL_FAILED`, `CHECKSUM_MISMATCH`, `AGENT_START_FAILED` or `CREDENTIAL_MISSING` before its first turn. |
| `QUEUE_EXPIRED`            | The dev session expired in the SandRun queue (`MAX_QUEUE_WAIT`).                                                                                                                                                                                               |
| `AGENT_EXITED`             | The bridge reported `agent_exited`, or the bridge exec ended, after the start.                                                                                                                                                                                 |
| `DEVICE_LOST`              | The dev session failed with `RUNNER_LOST` (the device was removed or lost the sandbox).                                                                                                                                                                        |
| `RESTORE_FAILED`           | The dev session failed with `RESTORE_FAILED` (OwnSand could not restore the saved state).                                                                                                                                                                      |
| `PAUSED_RETENTION_EXPIRED` | The session stayed `PAUSED` longer than the paused-session retention.                                                                                                                                                                                          |
| `BRIDGE_UNSUPPORTED`       | The bridge protocol major version of the session is not supported by this server.                                                                                                                                                                              |
| `EXECUTOR_ENDED`           | The dev session ended for another reason: deleted in SandRun by another user, `SESSION_TTL_EXPIRED`, `MEMBER_REMOVED`, `PROFILE_DELETED` or a cancel in SandRun.                                                                                               |

- When SandCrew ends a session itself (`AGENT_EXITED`, `PAUSED_RETENTION_EXPIRED`, `BRIDGE_UNSUPPORTED`, `START_FAILED` after the bridge started), it deletes the dev session. Every end flushes the tail to R2. The transcript stays readable.
- The session state follows the dev session state from the collector stream and from a poll of `GetDevSession` every 30 seconds for each non-terminal session (every 5 minutes for `PAUSED` sessions), on the lease holder.

### Pause and resume

- Pause: when a session stays `WAITING_FOR_INPUT` for the organization's `pause_delay`, the lease holder flushes the tail of the session to R2 and calls SandRun `PauseDevSession`. The session is `PAUSING` until SandRun reports `PAUSED`. Open console streams do not prevent the pause.
- SandRun permits a new resume only from `PAUSED` ([SandRun contract](servers-sandrun-api-foundation.md#dev-session-pause-and-resume)). A `ResumeDevSession` call for a `PAUSING` dev session fails with `failed_precondition`, so SandCrew never calls it while the session is `PAUSING`.
- Input in `PAUSING`: `SendMessage` and `AnswerPermission` store the input as pending at once, in one transaction with its idempotency record (see [Input delivery](#input-delivery)), and make no SandRun call. The RPC returns as soon as that transaction commits, with the session still `PAUSING`. It does not wait for `PAUSED` and does not start the resume. A repeated `client_message_id` returns that first result. The input becomes deliverable only after the resume: the collector writes it to the inbox once the dev session is `RUNNING` again.
- Resume after `PAUSING`: when the lease holder sees the dev session `PAUSED` (from the collector stream or the poll of `GetDevSession`) for a session that holds a pending input that arrived during `PAUSING`, it calls SandRun `ResumeDevSession` for the session owner, without waiting for another user action. A failed call is retried with backoff (1 second to 1 minute) while the dev session stays `PAUSED`, and counts in `sandcrew_resume_failures_total`. This rule applies to the change from `PAUSING` to `PAUSED` only: a session that returns to `PAUSED` after a resume waited too long (see below) starts no resume by itself.
- Resume from `PAUSED`: `SendMessage` and `AnswerPermission` on a `PAUSED` session store the input as pending and call SandRun `ResumeDevSession`; `ResumeSession` calls it without input. The RPC returns after SandRun accepted the resume, with the session in `RESUME_QUEUED` or `RESUMING`. `ResumeSession` on a `PAUSING` session fails with `failed_precondition`: it carries no input to keep, so the client asks again after `PAUSED`. When the dev session is `RUNNING`, the collector attaches again, reads the guest event log from the stored offset and then writes the pending inputs to the inbox.
- A resume that waits longer than the profile's maximum queue wait returns the dev session to `PAUSED` ([SandRun contract](servers-sandrun-api-foundation.md#dev-session-pause-and-resume)). SandCrew shows `PAUSED` with the notice that the resume waited too long, keeps the pending inputs and starts no new resume by itself. A new input or `ResumeSession` starts it again.
- Paused-session retention: the scheduled deletion time is the time of the dev session pause plus the retention. The lease holder checks every minute and, at that time, deletes the dev session and ends the session with `PAUSED_RETENTION_EXPIRED`. Pending inputs are discarded. `unlimited` schedules no deletion.

### Input delivery

- Prompt size limit: `CreateSession`, `RestartSessionFromTranscript` and `SendMessage` build the complete `BridgeInput` of the prompt before they write anything: the new `input_id`, `create_time`, the text and, for a restart, the restart text and the `attachment_path`. The server encodes it as compact protobuf JSON (it removes the whitespace that the encoder may add, so the size does not change between runs) and measures the bytes of that final inbox file. The bridge rejects an inbox file of more than 1 MiB (1,048,576 bytes) with `MALFORMED` ([bridge contract](cmds-sandcrew-bridge-foundation.md#inbox)), so a new request whose file is larger than 1,048,576 bytes fails with `invalid_argument` and a message without prompt text; a file of exactly 1,048,576 bytes is accepted. The measure counts the JSON escapes and the UTF-8 bytes of the text, not its characters, its raw bytes or its binary protobuf size, which are all smaller than the file. The check runs before any SandRun call and before the session row, the creation intent, the `pending_inputs` row or the idempotency record is written, so a rejected request leaves none of them and its `client_request_id` or `client_message_id` stays unused. The server stores the checked bytes in `pending_inputs` (and in the creation intent for the first message) and writes exactly those bytes at the first delivery and at every retry, so a retried write never exceeds the limit. A repeated `client_request_id` or `client_message_id` that has a first result returns that result without a new measure.
- Each input RPC creates a `BridgeInput` with a new `input_id` and stores it in `pending_inputs` in the same transaction as its idempotency record (`client_message_id`, kept 24 hours; a repeated ID returns the first result).
- The lease holder writes pending inputs of a session in creation order with `WriteDevSessionFile` into the inbox, one file per input, while the session is `RUNNING` or `WAITING_FOR_INPUT`. An input stays pending until the bridge reports `input_accepted` or `input_rejected` for its `input_id`. The bridge keeps files it cannot read and unhandled files at shutdown pending without emitting either event. A write that fails is retried with the same file name, so the bridge sees each input at most once.
- `CancelTurn`, `SetSessionMode` and `SetSessionConfigOption` on a paused session fail with `failed_precondition`: they apply only to a running agent. `AnswerPermission` checks that the permission request is still pending in the transcript. A repeated `client_message_id` returns the first result before that check. An answer under a new `client_message_id` for a request that already holds an accepted answer (even while that answer waits for the resume) or is settled fails with `failed_precondition`, whichever option it carries. An option that the request did not offer fails with `invalid_argument`.

### Collector

- The lease holder keeps one `AttachDevSessionExec` stream of the bridge exec for each session whose dev session is `RUNNING`. It continues the stream after each SandRun rotation from the next stdout offset.
- It splits stdout into lines and parses each line as a `BridgeEvent`. It stores an event only when its `sequence` is the stored last sequence plus 1, ignores events with a lower sequence and handles `credential_update` without storing it. stderr is never stored; the collector counts its bytes only.
- Stdout-only events: the collector classifies a parsed line as stdout-only before it compares the sequence. `credential_update` and the `bridge_error` with kind `EVENT_LOG_WRITE_FAILED` are stdout-only events (see the [protocol contract](protos-sandcrew-api-contract.md)). Both reuse the last logged `sequence` and `log_end_offset`, which are 0 and 0 on a new log. The collector never stores a stdout-only event in `transcript_tail`, never changes the stored last sequence, `log_end_offset` or state because of it, never lets it fill or occupy a cursor position, and never counts it as a sequence skip, whatever its reused values are. For `EVENT_LOG_WRITE_FAILED`, the collector increments `sandcrew_bridge_errors_total` with `kind` `EVENT_LOG_WRITE_FAILED` once and writes one structured warning log with the session ID, the exec ID, the kind and the `sequence` and `log_end_offset` of the diagnostic. The log has no message content. The bridge stops the agent and exits with code 3 after it writes this diagnostic ([bridge contract](cmds-sandcrew-bridge-foundation.md)), so the bridge exec ends. The collector then recovers as for any ended bridge exec: when the stored sequence is lower than the diagnostic's `sequence`, or the stored `log_end_offset` is lower than its `log_end_offset`, an event that the bridge logged is still outstanding, and the collector reads it from the guest event log with `ReadDevSessionFile` from the stored `log_end_offset`. This recovery uses the existing recovery causes of `sandcrew_collector_recoveries_total`; the diagnostic adds no cause.
- Recovery: when the stream reports `output_truncated`, when the exec ended more than the SandRun retention ago, when a parsed sequence skips a number, or after a collector restart, the collector runs these steps in this order. The bridge writes each logged event to the guest event log before it writes the event to stdout ([protocol contract](protos-sandcrew-api-contract.md#bridge-schema)), so an event that is not yet in the log is not yet in stdout either.
  1. Capture the reattach cursor: before the replay read, the collector fixes the stdout offset at which it will attach, the current end of stdout of the bridge exec. When it cannot read that end, it uses the stored stdout offset, which only adds overlap. It does not choose the cursor after the replay.
  2. Replay: with `ReadDevSessionFile` it reads the guest event log ([bridge contract](cmds-sandcrew-bridge-foundation.md#event-log)) from the stored `log_end_offset` to the end of the log, which is the end at the time of the read. It parses only complete lines and stores each event whose `sequence` is the stored last sequence plus 1. In the transaction of each stored event, it sets the last sequence and `log_end_offset` to the event's values.
  3. Attach: when the replay is complete, the collector stores the captured cursor as the stdout offset and attaches with `AttachDevSessionExec` from that cursor, not from the end of stdout at that time. Events that the replay stored and that the stream delivers again are the overlap. The collector ignores them because their `sequence` is not the stored last sequence plus 1. An event that the bridge wrote after the cursor was captured is in the stream even when no later event follows. It is stored once, even when it was written after the end of the replay read.
  4. Offsets: the stdout offset advances to the end of every complete stdout line that the collector processed, also for an ignored duplicate and for a stdout-only event. It is a position in the stream, not a position in the transcript. A stored event advances `log_end_offset` in its own transaction, and the stdout offset is saved in the same transaction when the line belongs to the stream. The collector never stores the captured cursor before the replay is complete, so a crash during the replay repeats the whole recovery with a new cursor. A new `output_truncated` on the attached stream, or a skipped sequence, repeats the recovery. Afterwards the collector continues the stream as in the first bullet of this section.
- Version check: on `hello`, the collector checks the protocol major version. An unsupported major ends the session with `BRIDGE_UNSUPPORTED`.
- Tail: every stored event goes to the Postgres table `transcript_tail` in the transaction that updates the session's last sequence, `log_end_offset` and state. The same transaction sends `NOTIFY sandcrew_events` with the session ID and the sequence. Every instance listens to the channel and serves `WatchSession` streams from the tail and from R2.

### Transcripts

- Flush: the lease holder moves the tail of a session to one R2 chunk at each `turn_ended`, when the tail of the session reaches 1 MiB of encoded events or 1,000 events, before a pause and at the end of a session. Each flush attempt takes the three steps of [chunk upload](#chunk-upload). A failed upload or a failed step 3 keeps the tail and is retried as a new attempt with backoff (1 second to 1 minute); `sandcrew_r2_flush_failures_total` counts the failures. After the lease holder takes the lease, it flushes each session that has a `transcript_uploads` row, also an ended session, so that an interrupted flush completes.
- Chunk object key: `transcripts/<organization_id>/<session_id>/<first sequence, 20 digits>-<last sequence, 20 digits>-<upload ID>.jsonl`. The upload ID is the UUID v7 of the attempt, so no two attempts write the same object, and no late upload can write the object of a committed chunk again. Each line is a `TranscriptEvent` in protobuf JSON.
- Reads (`ListSessionEvents`, `WatchSession`): chunks from R2 for sequences that were flushed, then the tail. The server reads R2 itself; no signed URL leaves the server.
- Retention: a transcript is kept while its session exists. It is deleted immediately and permanently only when the owner deletes the session, when the owner's membership in the organization ends, or when the SandRun organization is deleted (both through the [membership reconciliation](#membership)). No RPC returns it from that commit on; [session deletion](#session-deletion) says when its R2 objects are removed.
- Transcript file for a new session: `RestartSessionFromTranscript` renders the previous transcript as Markdown (user messages, agent messages, tool call titles with their status, plans, diffs as unified diffs and permission records; thoughts and raw tool input and output are omitted) and writes it to `.sandcrew/previous-session.md` in the new workspace before the bridge starts. The first prompt says that the file holds the previous session's transcript, gives its path and says that the workspace is otherwise empty, followed by the user's message. The new session records `previous_session_id`.

### Chunk upload

An object exists in R2 only while a row of `transcript_uploads`, `transcript_chunks` or `pending_object_deletions` records its key, so a process exit at any point leaves no object that the server cannot find. A flush attempt takes these steps:

1. Record: in one transaction, the flusher locks the session row, reads the tail rows of the chunk and inserts a row of `transcript_uploads` with the upload ID, the object key, the first and last sequence, the size and `attempted_at` (database time). When the session row does not exist, it inserts nothing and uploads nothing.
2. Upload: it uploads the object only after the transaction of step 1 committed. The upload request has a deadline of 30 seconds, measured from before that transaction began, so a stalled process cannot start or continue an upload later. 60 seconds after `attempted_at` (twice the deadline), the server treats the upload as finished, whether or not it received a response.
3. Commit: after the upload succeeds, in one transaction, the flusher locks the session row and removes its `transcript_uploads` row. Only when that removed the row, it inserts the `transcript_chunks` row with the same key and deletes the tail rows of the chunk's range. In the same transaction, it moves every other `transcript_uploads` row of the session whose range overlaps the chunk's range to `pending_object_deletions`: these are earlier attempts that did not commit. When the session row or its own `transcript_uploads` row does not exist, the transaction changes nothing, because session deletion or another attempt already queued the key.

A key that moves from `transcript_uploads` to `pending_object_deletions` gets `not_before` set to `attempted_at` plus 60 seconds. The server does not delete that object before `not_before`, so an upload that is still in progress cannot create the object after its deletion. Reads never use `transcript_uploads`.

### Session deletion

- `DeleteSession` (owner only) deletes the dev session with SandRun `DeleteDevSession` (a `not_found` counts as done), then in one transaction locks the session row, deletes it, its pending inputs, its tail, its chunk rows and its `transcript_uploads` rows, and records the object keys of the chunk rows and of the `transcript_uploads` rows in `pending_object_deletions`. A chunk object key gets the commit time as `not_before`, and an upload key gets the `not_before` of [chunk upload](#chunk-upload). From the commit on, no RPC returns the transcript.
- New uploads: [chunk upload](#chunk-upload) records a key only while it holds the lock of an existing session row, so every upload is either recorded before the deletion transaction, which then queues its key, or does not start. The session needs no separate deleting state.
- Uploads in progress: `DeleteSession` deletes the R2 objects of the committed chunks before it answers. It does not wait for an upload in progress. The lease holder deletes each queued object after its `not_before` (it checks the queue at least every minute) and retries failed deletions until they succeed. A deletion of an object that does not exist counts as done, for an upload that never finished.
- Deletion is permanent. SandCrew keeps no backup copy of a transcript outside R2 and Postgres; Postgres backups follow the PlanetScale defaults and expire with them.

### Notifications

- Web Push with VAPID. `RegisterPushSubscription` stores the subscription endpoint and keys of one browser for the caller; the console calls it only after the user turns on notifications in the settings and the browser grants permission. A subscription is per user, not per organization.
- Triggers for the session owner: the session changes to `WAITING_FOR_INPUT` after a `turn_ended` event; a `permission_request` arrives in `ASK` mode; the session ends with `DEVICE_LOST`, `RESTORE_FAILED`, `PAUSED_RETENTION_EXPIRED` or `BRIDGE_UNSUPPORTED`.
- Suppression: no notification is sent while the owner has an open `WatchSession` stream for that session. Each instance records its open streams in the table `session_viewers` with a heartbeat every 30 seconds, and the sender ignores rows older than 90 seconds. The console keeps the stream open only while its page is visible.
- Payload: a JSON object with `organization_id`, `session_id`, `label` (the session label; omitted when the session has no label, and never generated text such as `Untitled session`, so that the console can show its localized text) and `reason`: `TURN_ENDED`, `PERMISSION_REQUESTED`, or the `SessionEndReason` value name without its prefix (`DEVICE_LOST`, `RESTORE_FAILED`, `PAUSED_RETENTION_EXPIRED` or `BRIDGE_UNSUPPORTED`). The console's service worker opens the chat view at `/orgs/<organization_id>/sessions/<session_id>` from it. It never contains prompts, agent output, tool output or file names.
- Delivery: the lease holder sends with a TTL of 24 hours. A `404` or `410` answer deletes the subscription. Other failures are retried 3 times with backoff and then dropped with a log record.
- Without the `VAPID_*` variables, `GetWebPushConfig` fails with `failed_precondition` and no notification is sent.

## Storage

Postgres tables (UUID v7 primary keys unless stated):

- `organization_settings` (key: SandRun organization ID): allowed runner profile IDs, pause delay, paused-session retention (null for unlimited), `updated_by`, `update_time`.
- `vendor_credentials`: organization ID, scope, owner user ID (null for organization scope), vendor, kind, ciphertext, key ID, `created_at`, `value_set_at`, `updated_by`, update source. Unique per organization, scope, owner and vendor.
- `session_secrets`: organization ID, owner user ID, name, ciphertext, key ID, `created_at`, `value_set_at`. Unique per organization, owner and name.
- `sessions`: organization ID, owner user ID, label, vendor, runner profile ID, guest OS, dev session ID, state, end reason, permission mode, selected credential ID and its `value_set_at`, previous session ID, `client_request_id` and request fingerprint (unique per organization, owner and `client_request_id`), bridge version, protocol version, agent version, last sequence, `log_end_offset`, bridge exec ID, stdout offset, the times of creation, start, the last pause, the scheduled deletion and the end, and the last agent options (modes and configuration options, without content).
- `session_creation_intents` (key: session ID): organization ID, owner user ID, `client_request_id`, request fingerprint, the validated request, the encoded first `BridgeInput`, phase (`PENDING` or `CLEANUP`), `attempted_at`, dev session ID (set in `CLEANUP`), `created_at`. Unique per organization, owner and `client_request_id`. The row exists only between the intent and the commit or the cleanup of a creation.
- `session_secret_selections`: session ID and session secret ID.
- `pending_inputs`: input ID, session ID, encoded `BridgeInput`, `created_at`, `written_at`. The encoded `BridgeInput` holds the prompt text, so this table stores prompt text temporarily: a row exists from the input RPC (or, for the first message, from the commit of the creation) until the bridge reports `input_accepted` or `input_rejected` for its `input_id`, `DeleteSession` deletes the session, or the paused-session retention expires and ends the session. This retention is separate from the 24-hour retention of `input_idempotency`, which holds only the result of an input RPC and never its prompt.
- `input_idempotency`: session ID, `client_message_id`, result, `created_at` (deleted after 24 hours).
- `transcript_tail`: session ID, sequence, encoded event, size. Primary key: session ID and sequence.
- `transcript_chunks`: session ID, first and last sequence, object key, size.
- `transcript_uploads` (key: upload ID): session ID, first and last sequence, object key, size, `attempted_at`. The row exists from before an upload until its chunk commits or its key moves to `pending_object_deletions`.
- `pending_object_deletions`: object key, `created_at`, `not_before`, attempts.
- `push_subscriptions`: user ID, endpoint, encrypted keys, user agent summary, `created_at`, `last_success_at`.
- `session_viewers`: instance ID, stream ID, session ID, user ID, heartbeat time.
- `lease`: the lease row, like `sandrun-api`.
- R2: one bucket with the chunk objects of [Transcripts](#transcripts). No other content is stored in R2.
- Prompt text and agent output are retained only in the transcript (`transcript_tail` and the R2 chunks that `transcript_chunks` indexes). An object of an unfinished or superseded upload, or of a deleted session, also holds this content until the server deletes it, and `transcript_uploads` or `pending_object_deletions` records its key. The only other tables that hold prompt text are `pending_inputs` and the first input of `session_creation_intents`, and both hold it only until the rules of their rows above remove it. No table stores a credential or secret value in plain text.

## Security

- Trust boundaries: the console and the bridge are untrusted. The bridge runs next to the agent and the user's code in the sandbox, so every event and every guest file that the collector reads is untrusted input: the collector limits a line to 4 MiB, rejects lines that do not parse, validates enums and never follows a guest path that the bridge names (it reads only the paths of the bridge contract).
- The bridge holds no SandCrew, SandRun or OwnSand credential. The only secrets in a sandbox are the session's model credential and its selected secrets.
- Owner-only reads: every transcript read, input RPC and session deletion checks that the caller is the session owner after the membership check.
- Delegated calls: `sandcrew-api` names only users that it authorized for the current request, or the owner of the session for background work on that session and for the cleanup of that user's data.
- The machine-to-machine client secret, `SANDCREW_SECRET_KEYS`, the R2 credentials and the VAPID private key are service secrets according to the [environment contract](repository-environment-contract.md).

## Logging

- Structured `log/slog` records with `organization_id`, `user_id`, `session_id`, `dev_session_id`, the bridge `exec_id`, `bridge_version`, `bridge_protocol_version`, `vendor`, `agent_version`, the event kind and sequence numbers.
- Log every session state change after its transaction commits with the previous and new state and the end reason, every SandRun call result with the RPC and the Connect code, every collector recovery with the offsets, every flush with the sequence range and size, and every reconciliation deletion with counts.
- Never log tokens, credentials, secrets, `auth.json`, prompts, agent messages, thoughts, tool input or output, diffs, file contents or Web Push keys.

### Metrics and alerts

Metrics in the Prometheus format, exported through OpenTelemetry to self-hosted Grafana. Labels use enum identifiers only.

- `sandcrew_sessions` (gauge by `state` and `vendor`).
- `sandcrew_queue_wait_seconds` (histogram by `phase`: `CREATE` or `RESUME`).
- `sandcrew_time_to_first_event_seconds` (histogram by `vendor`): from `CreateSession` to the first agent event after `hello`.
- `sandcrew_collector_lag_events` (histogram, sampled for each collected session every 30 seconds): the highest sequence that the collector saw in the guest (stream or event log) minus the stored sequence. `sandcrew_collector_event_age_seconds` (histogram): from the event `time` to its storage. `sandcrew_collector_recoveries_total` by cause.
- `sandcrew_pause_failures_total`, `sandcrew_resume_failures_total` and `sandcrew_session_ends_total` by `reason`.
- `sandcrew_session_creation_recoveries_total` by `result` (`ADOPTED`, `NOT_CREATED`, `CLEANED_UP` or `MEMBER_LEFT`).
- `sandcrew_bridge_errors_total` by `kind`: it counts every `bridge_error`, both the events that the collector stores (read from the stream or from the guest event log) and the stdout-only `EVENT_LOG_WRITE_FAILED`, once for each diagnostic.
- `sandcrew_r2_flush_failures_total` and `sandcrew_credential_update_failures_total`.
- A SandCrew dashboard is committed as Grafana dashboard JSON with the implementation, like the [SandRun dashboard](servers-sandrun-api-foundation.md#metrics).
- Alerts on collector lag, the resume and restore failure rate, and R2 flush failures go to the operators' contact point. Threshold process: during the first 14 days of internal use, the operators record the daily maximum and the 99th percentile of each alerted metric; a change to this contract then records each threshold (initially twice the observed 99th percentile, rounded up) together with the committed alert rules. Until that change, the alert rules notify on any R2 flush failure that lasts 15 minutes and on any `RESTORE_FAILED` end.

### Product analytics

- `sandcrew-api` sends PostHog events server-side, with the Logto user ID (`sub`) as the distinct ID and the SandRun organization ID as the group `organization`.
- Events and properties: `session_created` (`vendor`, `guest_os`), `message_sent`, `turn_cancelled`, `mode_changed` (`permission_mode` only), `session_resumed`, `session_deleted`, `session_restarted_from_transcript` and `credential_registered` (`kind` and `scope` only).
- No event or property contains prompt, output or secret content. The console has no PostHog autocapture and no session recording.
- Without `POSTHOG_API_KEY`, the server sends no events.

## Build and Test

- Package scripts wrap the Go toolchain like `sandrun-api`. Before finishing a change, run `pnpm exec turbo run test --filter=./servers/sandcrew-api`, `go vet ./...` and the `gofmt` check; `pnpm check:changed` runs them for the changed packages.
- Postgres-backed tests use `SANDCREW_TEST_DATABASE_URL` like the SandRun tests.
- Integration tests with fakes of SandRun (`DevSessionService` with a scripted guest, `OrganizationService` and the delegated authentication), R2, Logto and a Web Push service: owner-only access, delegated calls with the acting user, the membership cache and reconciliation deletion (also of organization data), collector restart from the last sequence and guest log recovery after truncation, the stdout-only `EVENT_LOG_WRITE_FAILED` diagnostic in two cases (the last logged event is already stored, and that event is still missing) with the metric incremented once, the stored sequence, `log_end_offset` and tail unchanged, and the outstanding event stored by the recovery, the tail flush at turn end, at the size threshold, before a pause and at the end (after a normal flush, one chunk row holds the range, the tail no longer holds it, no `transcript_uploads` row is left and a read returns each event once), a process exit between upload and commit (the fake object store acknowledges an upload and the lease holder stops before the commit transaction; after a restart the session is deleted before a retried flush commits that range, and after `not_before` the store holds no object of the session), a retried flush after such an exit (the object of the earlier attempt is deleted), `DeleteSession` while the fake object store holds an upload that completes after the deletion commit (no chunk row, no upload afterwards, and the object is removed after `not_before`), the pause delay and the resume through the queue (also a resume that waits too long, and a message and a permission answer that arrive in `PAUSING`: each is stored at once and the RPC returns with the session still `PAUSING`, the fake SandRun records no `ResumeDevSession` call before its dev session is `PAUSED`, the lease holder then calls it once, and the input reaches the inbox after the dev session is `RUNNING`), the creation of a session with a fake SandRun that commits `CreateDevSession` and then loses the response (the server restarts, the recovery adopts the committed dev session once: one session row, no second `CreateDevSession` call, no `DeleteDevSession` call, no row left in `session_creation_intents`, and a client retry with the same `client_request_id` before and after the restart returns that session), the same loss when the fake did not commit (after the settle delay the recovery deletes the intent and the retry creates exactly one dev session), a permanent failure of the commit transaction (the fake sees `DeleteDevSession`), and the controls of a successful creation and of a confirmed pre-commit rejection such as `resource_exhausted` (no dev session in the fake and no intent left), a server restart after the intent commit and before the write of `attempted_at` in two cases (a client retry with the same `client_request_id` resolves the intent, and the recovery job resolves it before the retry: the intent is deleted with no settle delay and no `ListDevSessions` call, the job makes no `CreateDevSession` call, and the retry creates exactly one dev session), a collector recovery in which one `turn_ended` event is written to the guest log and stdout between the end of the replay read and the attach (the bridge then stays idle: the event is stored once, the last sequence, `log_end_offset` and stdout offset advance to it, the session becomes `WAITING_FOR_INPUT` and every watcher receives the event and the session change once) with the controls of a replay without such an event, an event that both the replay and the stream deliver (stored once) and a truncated stream, retention expiry, the `DEVICE_LOST`, `RESTORE_FAILED`, `AGENT_EXITED` and `EXECUTOR_ENDED` endings, start from transcript, credential encryption and key rotation, the `auth.json` update and its skip rules, bridge protocol compatibility and `BRIDGE_UNSUPPORTED`, the SandRun limit error, the notification triggers and suppression, and the absence of content in logs, metrics and analytics events.
- Prompt size tests: a prompt whose inbox file is 1,048,575, 1,048,576 and 1,048,577 bytes (text with ASCII, JSON-escaped and multi-byte characters, and a restart prompt with its envelope) for `CreateSession`, `RestartSessionFromTranscript` and `SendMessage`; a rejected request leaves no session, creation intent, `pending_inputs` row or idempotency record; a repeated accepted ID returns the first result; every delivery writes the stored bytes.
- Acceptance with real devices and real vendor accounts is recorded in pull requests and Linear issues and is not performed in the MVP.

## Dependencies and Integrations

- Upstream: [`sandrun-api`](servers-sandrun-api-foundation.md) through its public Connect API with the Go types of `protos/delino/sandrun/v1/`; Logto; PlanetScale Postgres; Cloudflare R2; the browsers' Web Push services; PostHog; self-hosted Grafana.
- Embedded: the [bridge](cmds-sandcrew-bridge-foundation.md) binaries of the same commit.
- Downstream: the [console](apps-sandcrew-console-foundation.md).
- Runtime order: `sandcrew-api` needs the SandRun delegated authentication and dev session pause and resume in production before its first deployment.
- New dependencies (an R2 client, a Web Push library, a PostHog client) need owner approval and a [dependency security](repository-dependency-security-contract.md) review in the change that adds them.

## Change Triggers

- Update the [project index](project-sandcrew.md) when components, origins, the layering, states, end reasons or the executor mapping change.
- Update the [protos contract](protos-sandcrew-api-contract.md) with every RPC, message, event or enum change.
- Update the [bridge contract](cmds-sandcrew-bridge-foundation.md) when the start, the inbox, the event log or the credential files change.
- Update the [console contract](apps-sandcrew-console-foundation.md) when a surface of the console changes.
- Update the SandRun contracts first when SandCrew needs a new SandRun capability, and the [authentication contract](repository-auth-contract.md) when the delegated scope or its operations change.

## References

- [project-sandcrew.md](project-sandcrew.md)
- [servers-sandrun-api-foundation.md](servers-sandrun-api-foundation.md)
- [protos-sandrun-api-contract.md](protos-sandrun-api-contract.md)
- [repository-defaults.md](repository-defaults.md)
- [repository-auth-contract.md](repository-auth-contract.md)
- [repository-environment-contract.md](repository-environment-contract.md)
- [repository-workflow-contract.md](repository-workflow-contract.md)
- [Web Push protocol (RFC 8030)](https://www.rfc-editor.org/rfc/rfc8030)
- [VAPID (RFC 8292)](https://www.rfc-editor.org/rfc/rfc8292)
