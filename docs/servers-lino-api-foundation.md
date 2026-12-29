# Lino personal assistant API

## Scope

This contract owns `servers/lino-api/` and the public schemas and bindings in `protos/delino/lino/`. The service keeps one private assistant per Logto subject, even when several people share a SandRun organization. It handles desktop requests and schedules follow-up work while the app is closed.

## Runtime and Language

The Go server runs behind Caddy on the shared VPS at `https://lino.api.delino.io`. Its Connect RPC service is `delino.lino.v1.LinoService`. The workspace package `@delino/lino-protos` exposes the TypeScript bindings. The Go and TypeScript bindings use the repository Buf toolchain.

## Users and Operators

The desktop signs in with Logto. The operator supplies `DATABASE_URL`, `LOGTO_ISSUER`, `LOGTO_JWKS_URL`, `LOGTO_TOKEN_ENDPOINT`, `SANDCREW_M2M_CLIENT_ID` and `SANDCREW_M2M_CLIENT_SECRET` from the Infisical folder `/servers/lino-api`. The API listens on `ADDR`. The service uses `RUN_MIGRATIONS` to initialize the database. The API resource is `https://lino.api.delino.io`, with scope `lino:use`. The delegated resource is `https://sandcrew.api.delino.io`, with scope `sandcrew:act-for-user-read-only`. Development overrides of the SandCrew endpoint use `SANDCREW_API_ORIGIN`.

## Interfaces and Contracts

### Mobile sharing

The server also embeds the [mobile share page](apps-lino-foundation.md) in `internal/share/assets/`. Serving it at `https://lino.api.delino.io/share/` keeps public files and authenticated Connect calls on one origin and needs no cross-origin API grant or separate site deployment.

Configure a separate Logto single-page application with the redirect URI `https://lino.api.delino.io/share/`, allowed web origin `https://lino.api.delino.io`, API resource `https://lino.api.delino.io` and scope `lino:share`. Set its public client ID in `SHARE_LOGTO_APP_ID` in the server's Infisical folder. The registration uses authorization code with PKCE. Use a separate loopback redirect and origin for development. If the variable is absent, the share files return 404. When enabled, `LOGTO_ISSUER` must be the tenant origin followed by `/oidc`.

The share client ID and `lino:share` must appear together on a verified user token. The share client can see only the signed-in subject through `GetHome` and the ID of a saved item through `SaveMemory`. It cannot read private data, edit memories or start tasks. A token with both scopes retains these restrictions. The desktop requests only `lino:use`.

The public GET endpoint `/share/config.json` returns only the tenant origin and public client ID. Static GET and HEAD routes return only the bundled files. The service worker handles incoming shares within `/share/`. A POST that reaches the server gets a 405 response without parsing or storing the draft. An explicit save uses the existing authenticated `SaveMemory` RPC. Never log callback parameters, shared material or request bodies. The page blocks framing and inline scripts and limits network requests to this origin and the configured Logto tenant.

If `GetHome` during sign-in or `SaveMemory` returns `resource_exhausted` with `RateLimitDetail`, keep the pending draft and tell the user to wait, sign in and retry. A save retry keeps the same owner and request IDs, including when some items already saved. Other errors keep their existing messages.

### Personal API

- `GetHome` reads the conversation, tasks and their histories, briefings, preferences and execution settings. `SendMessage` records a request and wakes the worker. A caller supplies the same UUID v7 request ID for each retry.
- `UpdateTask` changes the condition, pauses, resumes or stops a task. `MarkRead` acknowledges a briefing. `UpdateSettings` controls initiative, interests, daily turn budgets, concurrent work, time zone and quiet hours.
- `ConfigureExecution` records a SandRun organization, runner profile and SandCrew vendor. SandCrew authorizes the request for the acting owner when it starts a session. The caller sets up vendor credentials directly with SandCrew.
- `SaveMemory`, `GetMemory`, `ListMemories`, `UpdateMemory` and `DeleteMemory` manage the owner's private evidence. A save alone requests no action. Update replaces the user note and related IDs while preserving the original. The client removes an unwanted link by omitting its ID.
- New entities and idempotency keys use UUID v7. Invalid requests, absent records and reused IDs with a different payload return Connect errors. A missed check remains distinct from a successful check that found no change.

### Request limits

After authentication, all RPCs count against 120 requests per minute per Logto subject, with a burst of 60. The app and the share page share the same allowance for the same subject. Unauthenticated and unauthorized calls do not consume it.

The service allows two large uploads and two large downloads per subject, and eight of each across the service. Uploads take a slot before the service reads a body larger than 1 MiB or a body with an unknown length or non-identity HTTP or gRPC encoding. A `GetMemory` download takes a slot if the owner's original exceeds 1 MiB. The service checks ownership and size before fetching the bytes. An absent or unowned item returns `not_found`.

Transfers hold their slots until the handler finishes writing the response or returns on cancellation. These limits apply within the single API process. Requests that exceed a limit receive `resource_exhausted` with `delino.lino.v1.RateLimitDetail` immediately, with no queue or change to stored data.

## Storage

PlanetScale Postgres stores the serialized assistant state in an owner row. A transaction locks the row before every change and records the next wake time with the new state. Receipts keep the request ID, payload digest and timestamp after messages leave the conversation window. Editing or deleting a memory and changing its dependent tasks happen in the same transaction.

Each second, a worker claims due owners with a one-minute lease and runs up to eight owners concurrently. It releases the transaction before contacting SandCrew. Each tick runs for at most 45 seconds. An expired or replaced lease cannot start a new transition. A crash leaves the owner's work eligible again when the lease expires.

Inline evidence up to 16 MiB uses the same private database so one owner check covers both metadata and bytes. Larger uploads require a migration to signed R2 transfers. Search stays in the owner's database partition to keep private originals and notes out of a separate search index.

The service applies embedded forward-only Goose migrations at startup unless `RUN_MIGRATIONS=false`. Migration failure or missing tables prevent startup. Use PlanetScale daily backups and test a restore on an isolated branch before a destructive schema change.

## Security

Only a verified Logto user access token grants access. The subject comes from the token. No RPC accepts another subject or a delegated acting user. A machine token for SandCrew carries the owner in the `Delino-Acting-User` header. Neither a task nor its source data can select another owner. The API never executes user scripts on the host.

## Logging

Structured logs record startup, shutdown, migration and worker failures. Rate-limit logs identify only the limit kind. Logs omit secrets, user content, file names, prompts, model output, and database and RPC error text that could carry these values.

Each authentication rejection records `auth_rejected` with the RPC procedure, API resource and a fixed rejection reason. Unknown paths use `unknown` for the procedure. The event includes the Logto user ID only when verification succeeds for a user token with a valid subject. Successful requests produce no authentication event.

Internal RPC failures and RPC deadlines record `lino_rpc_failed` with the procedure and one of `database`, `deadline`, `state_decode` or `other`. Invalid input and client cancellation return their Connect errors without this event. The `database` class includes failures reading a PostgreSQL connection. A PostgreSQL failure can also include its SQLSTATE code. Clients receive the existing Connect error codes and messages.

The background worker records `stage` as `claim`, `tick` or `release`, with an `error_class` of `database`, `connect`, `deadline`, `canceled`, `state_decode` or `other`. The `database` class includes PostgreSQL connection failures without a SQLSTATE. The worker includes a valid PostgreSQL `sqlstate` or a `connect_code` when available. Tick and release failure records include the lease ID. A failed turn transition includes its turn ID when known.

## Build and Test

Run `scripts/protos.sh check`, `go test ./servers/lino-api/...` and `pnpm --filter @servers/lino-api build`. Set `LINO_TEST_DATABASE_URL` to an isolated Postgres administrator URL for database tests. Run locally with `pnpm --filter @servers/lino-api dev`. The launcher skips startup without a database. The development listener defaults to `127.0.0.1:18900`. Only development permits loopback HTTP for Logto and SandCrew. Deployment builds a static Linux executable and includes its license notices in the container. The production listener defaults to `:8080`, with HTTP/1.1 and h2c. The native desktop supplies the token directly, so the service needs no browser CORS grant.

## Dependencies and Integrations

Logto provides identity. SandCrew runs model sessions in SandRun sandboxes on OwnSand. Delino Accounts retains billing ownership. Postgres and the shared Go telemetry package follow the repository defaults.

## Change Triggers

Change this contract and the desktop contract with public RPCs. Update authentication and SandCrew contracts before extending delegation.

## References

- [Project index](project-lino.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [Environment](repository-environment-contract.md)
- [SandCrew](servers-sandcrew-api-foundation.md)
