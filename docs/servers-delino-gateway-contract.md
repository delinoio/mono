# Delino Gateway server

## Scope

The gateway lives in `oss/gateway/`.

## Runtime and Language

Go, with PostgreSQL for shared durable state.

## Users and Operators

Operators, authorized workspaces and SDK clients.

## Interfaces and Contracts

Enforce workspace and logical key membership before admission. A request reserves all applicable windows before dispatch. Hold concurrency through stream completion. Recheck grants at dispatch and on every fallback. Treat ambiguous attempts as unresolved and never replay after commitment. Keep original paths and native envelopes for OpenAI, Anthropic, Gemini, media and specialist APIs. Use an outbound Connect connection for Hybrid. Reject expired policy and report only status and aggregate usage.

A native `POST` to `/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/messages` or `/v1/audio/speech` can omit `model`. It then routes through the workspace `DefaultAlias` with the same permission, grant, limit, pricing, fallback and shadow rules as a call that names that alias, and the upstream body carries the routed model. When the workspace has no default alias, reject the call as `invalid_request` before any provider call. An empty or null `model` is invalid.

The URL alias is the only model selector of a native Gemini request. A body may repeat it as `models/{alias}` only in an `embedContent` request, in a `batchEmbedContents` item and in the `generateContentRequest` of `countTokens`, where it is required. Reject any other value before a provider call, and rewrite the value to the resolved provider model with the path. `countTokens` accepts `contents` or `generateContentRequest`, never both. Apply the same field rules, guard policies, capability requirements and input estimate to the wrapped request as to top-level fields.

On SIGTERM or SIGINT, `serve` stops accepting connections and gives requests in flight 15 seconds to finish. A request that finishes in this window settles normally, and an open stream is delivered in full. A request that has not passed admission, including a queued request, answers 503 and releases its hold and idempotency claim. A client disconnect still cancels its request. When the window ends, the gateway cancels the remaining requests and Realtime sessions, records them as uncertain with their holds and claims retained, then closes the database. A clean shutdown exits with status 0. A shutdown that cancels unfinished work exits with a failure status.

Price a request at one set of token rates. Select the highest price tier whose threshold the total input exceeds, including cache reads and writes, and apply it to all tokens of the request. Price a cache read or write without its own rate at the input rate. An estimate uses the same tier rule and the dearer of the input and cache-write rates. A route rate wins over a catalog rate, and cache rates and tiers never combine with an input rate from a different, higher source.

Resolve each catalog field by source in the order `manual`, `provider`, `models.dev`. A manual value wins until `model.set` clears it, and a sync never replaces it. Retain the replaced provider values so that a cleared field returns to them at once. Record the source and refresh time of each field.

Map a provider to models.dev only by the `ModelsDevID` of the preset that owns its base URL, never by its name. models.dev does not add a model to a provider that has its own successful index. Do not let a models.dev price of zero set `Free`. Treat it as a known rate of zero for a `subscription` preset. Leave a first price of zero unknown for a `metered` preset.

A sync must not apply a price change that sets a nonzero rate to zero or changes a rate by more than a factor of 4 in either direction. Keep the current rates and one pending review for the model. `model.review` lists the reviews. `model.resolve` accepts or keeps one and must name the proposal that the person read. A kept proposal stays silent until it changes. A first price, the end of a zero price and a manual edit need no review.

Download the documented models.dev catalog at most once a day for each installation. Claim the attempt in the state row before the request, and retry with an increasing delay after a failure. Send a conditional request with a generic user agent and no installation data. Validate the size, media type, field types and decimals, convert prices without floating-point arithmetic and keep the last good data. Embed a reviewed snapshot in the executable for offline use. `MODELS_DEV_URL` selects an HTTPS mirror or `off`.

Refresh a provider's own index daily and after a new credential, only if the provider allows `/v1/models`. Do not hold the state lock during the request. Never use a credential that is restricted to users or keys. Unlike a manual sync, a scheduled failure does not make the index stale.

For `catalog.search`, match original listings and aliases against the canonical provider ID. A query equal to an alias name, such as `together-ai`, returns that canonical provider. Return providers with curated setup defaults first, then manual entries, ordered by ID within each group. Only suggest documented API roots, key requirements, connection requirements and explicit native operation paths. Every preset with setup defaults names its `Kind`, and every remote one the vendor's `KeyURL`. Add a `subscription` preset only when the vendor's documentation permits use outside its own list of tools, and link its rules in `References.Policy`. Presets that share a key have the same `Service`. Never infer an endpoint from a listing URL or grant locality, model capabilities, prices or access from a preset.

The standalone installation accepts a plain HTTP base URL for a real provider only when the host is `localhost` or a loopback IP address. Registration, `model.sync` and health probes apply the same host rule.

Retirement reports join workspace-local catalog entries with primary and fallback routes, current key grants and the last 30 days of retained attempts and usage. Keep historical activity separate from potential impact. Only the planner can authorize a specific request.

A provider can require a bearer token for every operation (`Auth`), a conversation ID (`SessionHeader`) or the client's `User-Agent` (`ForwardUserAgent`). Accept only known values for the first two, so that a configuration cannot replace an authentication or protocol header. Derive the conversation ID with the installation key, separately for each virtual key and provider key. It must not disclose a session name or content. Without these settings, send only the headers of the native protocol.

### Embedding

A server can open a separate managed installation with an explicit database URL and encryption key. The embedding server authenticates the subject before each management call. The first `identity.list` creates a private organization, team and workspace atomically. A subject has a stable local actor ID and no installation role, password or session. Subsequent workspace calls use the same grant checks and audit trail as the operator command.

The managed interface exposes native inference, maintenance and an explicit subset of management actions. It excludes local authentication, installation management, secret references, webhooks, backup restore and bulk configuration replacement. A real provider requires a credential and an HTTPS base URL approved by the embedding server. The approval receives the complete base URL, including its path. The standalone command does not select this mode or accept external subjects.

For a Hybrid publisher, validate the structure of the complete settings map before publication. Credential names can refer only to one provider per workspace. The installation remains authoritative for the actual bindings, workspace membership and exact provider registry.

## Storage

Use `delino_gateway_state` for installation state. Refuse initialization if the previous `openproxy_state` table is visible. The new installation ID, encryption contexts and authenticated backup header require a separate installation. Follow the [transition guide](../oss/gateway/OPERATIONS.md#moving-from-openproxy) before changing traffic.

Store bulk data that replicas share, such as the models.dev catalog, in `delino_gateway_documents`, never in the state row. Each document has a kind, a schema version and a content version, and is encrypted and authenticated with the installation key. In workspace state, store models.dev facts only for models that a route uses or an operator edited. `model.list` adds the other models when it reads them. Both modes create the table at startup.

Use UUID v7 internally. Commit budget, queue, revocation, request identity and settlement transitions under PostgreSQL transactions across replicas. Avoid remote I/O in transactions. Keep media at its originating provider. R2 migration does not apply because the proxy has no copy. Recheck workspace grants, account and expiry on each reference.

A file or batch list page with no visible items can still have more results. Return an opaque `last_id` for the next `after` query. Store it separately from resource grants, scoped to the workspace, key, account and resource kind. Expire it after 15 minutes or at grant expiry, whichever comes first.

The store locks one encrypted row per installation with `SELECT FOR UPDATE`. Schema version 1 stores a JSON snapshot encrypted with AES-GCM. All workers share the same installation key. This serializes writes and makes transaction cost proportional to retained state. Rehearse load with realistic retention before choosing capacity. Schema changes require compatibility and rollback tests. Preserve pending reservations and idempotency claims across restarts.

Workspace archives contain the ledger accounts for that workspace. Reject inline secrets in archived configuration and grants. Do not apply that check to usage records. Their tags, customer and run values are caller labels, and every recorded value must survive backup and restore. Preserve live counters in place. For an empty destination, remap the workspace prefix and lifetime and calendar balances only after validation and confirmation. Reject portable imports with unsettled work or missing balances. Historical grants confer no authority. Explicitly mapped roles require fresh authorization on an isolated destination team and an audit entry per binding. Bind the confirmation to the actor, destination, grants and mappings. Older archives without ledger data support in-place recovery only.

## Security

Both `bootstrap` and `serve` require `DATABASE_URL` and `MASTER_KEY`. Use the [installation settings](../oss/gateway/OPERATIONS.md#installation-and-environment) without a project prefix. Bind locally by default, terminate TLS before accepting remote clients and use a separate management identity. Resolve provider secrets locally. Deny unverified grants, missing capabilities and unpriced work by default. Mock routes stay isolated and free.

Preview, apply, rollback and workspace archives reject inline credentials: fields named like secrets and a provider `BaseURL` with userinfo, a query or a fragment. Operator-chosen names that key a collection are not field names. Read names, guard patterns and other text as data, so every value that a settings action accepts stays usable in the configuration and grants that these actions check.

The embedded console can request a local login cookie on a same-origin request. Scope each host-only cookie to the management procedure and the personal session's expiry. Set HttpOnly, SameSite Strict and Secure, with a Secure exception for loopback HTTP. Require same-origin fetch metadata and the matching session ID on each cookie-authenticated request. Recheck the account, expiry and grants. Reject mixed bearer and console credentials. Clear the cookie when the user revokes the current session.

The uncached Gateway tasks `dev` and `dev:gateway` receive `STORE_*` for local store credentials referenced by name. Keep these variables out of other workspace tasks and global environment settings.

The optional `OPENAI_BILLING` setting maps one OpenAI project to a workspace and provider account. Use the [daily billing settings](../oss/gateway/OPERATIONS.md#daily-billing) and a separate local admin token. Replicas select and claim one complete UTC day in a single PostgreSQL transaction before calling the fixed Costs endpoint. Prefer periods with no attempts, then the oldest attempt among periods whose refresh interval has elapsed. Retain the last verified USD statement across failed refreshes. Recompute differences from retained local usage on read. Never include statements or admin credentials in Hybrid exchanges.

## Logging

Use slog, metrics and traces with request IDs and outcome codes. Exclude bodies, tokens, secret references and upstream diagnostics.

## Build and Test

Run `go test -race ./oss/gateway/...` from the root. Set `DELINO_GATEWAY_TEST_DATABASE_URL` to a disposable PostgreSQL database for the integration tests. Exercise replica races against an isolated PostgreSQL database. Keep live accounts separate from mock and Hybrid peer checks.

Use `pnpm dev` to start the Gateway with the workspace or `pnpm exec turbo run dev:gateway` to start it alone. Both tasks use the [shared development launcher](repository-environment-contract.md#local-development-injection). If the repository root contains `.infisical.yaml`, the launcher loads the [installation settings](../oss/gateway/OPERATIONS.md#installation-and-environment) from `/gateway` in the Infisical `dev` environment. An export failure stops either task. Without the file, both tasks use the shell environment.

If `DATABASE_URL` or `MASTER_KEY` is missing or blank after this step, the workspace task skips the Gateway and the standalone task fails. Both tasks report build and server failures to Turbo.

Both tasks use [Portless](repository-environment-contract.md#frontend-development-urls) for the API and console at `https://gateway.oss.localhost`. With `PORTLESS=0` or direct `dev:app`, the listener defaults to `127.0.0.1:13800`. The standalone executable keeps its installation default. Turbo builds the [console bundle](apps-delino-gateway-contract.md#build-and-test) before launching the Gateway. If you call `dev:app` directly, run `pnpm --filter @apps/delino-gateway build` first.

Run `pnpm build`, `pnpm lint`, `pnpm typecheck` and `pnpm test` for the workspace. Run `go generate ./oss/gateway/catalog` to refresh the inventory and the models.dev snapshot at candidate time and review changes against the source catalogs. Tests must use a local server instead of models.dev. Use pinned OpenAI, Anthropic and Gemini clients against two local replicas for native request and response checks. Follow the [SDK rehearsal](../oss/gateway/acceptance/README.md) and [packaging checks](../oss/gateway/packaging/README.md) on a clean revision.

## Operator diagnostics

Project credential quota and cooldown from the routing state under the same workspace, provider, account and quota group as dispatch. Show provider and model observations separately from key failures. Keep these diagnostics on authenticated management calls. Public status uses only the configured publication fields.

## Dependencies and Integrations

PostgreSQL, versioned Connect bindings, provider APIs and local secret stores.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
