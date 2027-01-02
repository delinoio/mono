# Gateway Cloud API

## Scope

`servers/gateway-api/` serves hosted inference and management. The service deploys to [Fly Machines](repository-workflow-contract.md#fly-machines) in Ashburn behind Fly Proxy. The deployment keeps one Machine running for background recovery and exposes only the API port at `gateway.api.delino.io`.

## Runtime and Language

Go with the [embedded Gateway](servers-delino-gateway-contract.md#embedding) and PlanetScale Postgres.

## Users and Operators

Logto users manage their own workspaces through the [web console](apps-delino-gateway-cloud-foundation.md), the command or Connect. An AI agent or another program can manage them with a [service token](#service-tokens) that the user issues. Programs use a virtual key with the native SDK for their provider.

## Interfaces and Contracts

Use the [Gateway v1 management service](protos-delino-gateway-contract.md). Call `identity.list` first to discover the caller's organization and workspaces. Users can create teams and workspaces, register providers and encrypted credentials, manage aliases, keys and policies, inspect models, requests, budgets, usage, status and audits, and run estimates, simulations and Playground. They can preview, apply, roll back and list workspace configurations, convert a LiteLLM file with `config.import`, and record alerts with `monitor.configure`. Call `action.describe` after the first `identity.list` to read the input schema of each action and whether the hosted service supports it. `Available` describes the deployment, so a user and a service token get the same values. Local login, installation administration, workspace archives, scheduled secret delivery, webhooks and a public status page are unavailable.

`config.preview`, `config.apply` and `config.rollback` check the complete resulting document. Each provider must pass the same approval as `provider.set`: a Mock provider, or an approved HTTPS origin with a required key that is not marked local. A document with another provider fails with `permission_denied` and changes nothing. This also applies to a rollback to a revision from before an origin was removed. `Health.ProbeInterval` must be zero or at least one minute, because all workspaces share the probe worker. `config.import` only returns a proposal. It removes each proposed endpoint that is not approved and adds a warning.

`monitor.configure` accepts only rules without a `Destination`. Their alerts appear in `Alerts` of `monitor.get`. A destination or a `Publish` entry fails with `permission_denied`. The service never calls a URL that a user supplies for an alert. A denial for one of these hosted limits locates the refused setting.

Users can connect their [own accounts and pools](servers-delino-gateway-contract.md#owned-accounts-and-pools). `account.connect` creates only providers that pass the same approval as `provider.set` and rejects `Ref`.

### Shared directory

For the [shared Console](project-console.md), set `ACCOUNTS_API_URL` to the HTTPS origin of Accounts and configure `LOGTO_M2M_CLIENT_ID` and `LOGTO_M2M_CLIENT_SECRET` for the Gateway machine client with `accounts:product-access`. Set these together on every replica. The default browser origin is `https://console.delino.io`. All three settings are mandatory. Complete the [operational cutover](project-console.md#change-policy) before upgrading.

Every Logto request to `ManagementService` or `CloudService` must specify one `Delino-Organization-Id` UUIDv7. The API accepts either letter case and uses the canonical lowercase organization ID for comparisons and storage. Check the Gateway grant with Accounts on each call. The membership ID identifies the actor and owns private Hybrid registrations. Gateway admins manage teams and workspaces. Members can view and use them. `identity.list` shows the organization but does not create a team or workspace. `team.create` creates the first workspace. Team and workspace creation take the name and parent ID; the Gateway generates the new scope ID. Commit a pending activation with each successful team or workspace creation. Retry unacknowledged notifications every 15 seconds. Accounts keeps the first activation only.

Service tokens and virtual keys select their own owner, not a request header. Verify the owner's current membership before management or inference. Reject a different membership after the owner leaves and rejoins. Keep the existing team, workspace, key and service restrictions. Installation token and signature checks for Hybrid fetch and delivery stay independent of the browser session.

### Service tokens

A Logto user creates a [service account](servers-delino-gateway-contract.md#service-accounts) with `service.create` for one of their teams or workspaces and removes it with `service.revoke`. `Scope` cannot be an organization. The issued `dgsa_` token is a bearer credential only for `ManagementService/Execute`. It has the permissions that the user selected, within the workspaces of its scope, and gets the same restrictions as the user: approved provider origins, no secret references, no local providers and required keys. It cannot create teams or workspaces, manage services, roles or sessions, reach `CloudService` or the Hybrid service, or run inference.

The service checks the token, its expiry and the current grants of its owner in the transaction of each call. A token stops when the user revokes it, when it expires, or when its owner has no more access to the scope. The service does not learn when a Logto account is suspended, so an administrator who suspends a user must also account for the tokens and virtual keys of that user. An unknown token is rejected before the audited transaction, so an anonymous caller cannot add audit entries. If the state store fails while the service verifies a token, the call answers `unavailable` with `state_unavailable` instead of `unauthenticated`.

Send inference to `/v1/`, `/v1beta/` or `/api/v1/` with a virtual key. The [native protocol and limits](../oss-servers/gateway/OPERATIONS.md) apply. The server maintains reservations and recovers interrupted requests in background workers. Use `GET /healthz` to check database connectivity. `GET /llms.txt` returns the [public text for AI agents](servers-delino-gateway-contract.md#text-for-ai-agents).

On SIGTERM or SIGINT, the service stops accepting connections and gives requests in flight 15 seconds to finish. This applies to inference, management and Hybrid requests. A request that finishes in this window returns its normal response and follows the [usual settlement rules](servers-delino-gateway-contract.md#interfaces-and-contracts), and an open stream is delivered in full. Inference that has not reached a provider, including a queued request, answers 503 and releases its hold and idempotency claim. A client disconnect still cancels its request. When the window ends, the service cancels the remaining requests and Realtime sessions and records unfinished inference as uncertain with its holds and claims retained. The process exits with status 0 after a clean shutdown and with a failure status when it cancels unfinished work. The deployment must allow at least 30 seconds before it kills the process, so that cancelled requests can record their outcome.

### Hybrid management

`CloudService` requires the same Logto user scope as hosted management. Each installation belongs to the registering membership. Only that user with the same current membership can list, inspect, publish, rotate or revoke it. Registration and rotation disclose a new random token and a separate 32-byte signing key once. Rotation invalidates both old credentials. Revocation is permanent. It stops renewals and delivery. A disconnected installation can still serve until its last lease expires.

`MAX_INSTALLATIONS_PER_USER` limits the installations of one subject. It is a positive integer and defaults to 100. The server stops at startup on any other value. Use the same value on every replica. Every installation counts, including revoked ones, because their records remain. Registration checks the limit and the name in one transaction, serialized for each subject across replicas. A name that one of the subject's installations uses and that is not revoked fails with `already_exists`. The call creates nothing and discloses no credential, so a repeated registration is safe. An owner who lost the credentials rotates them. At the limit, registration fails with `resource_exhausted`. Existing installations keep working, also when the operator lowers the limit below their count.

Publish a complete JSON map from local workspace IDs to Gateway settings, at most 2 MiB. Use version zero on first publication. Each matching update increments the version. A stale update fails. Never include credential values or customer inputs. The installation validates the complete policy, including the local provider registry and credential names. Each successful Fetch renews a five-minute lease on the current bytes. A local shorter cap still applies.

Only an installation token for the requested ID authorizes Fetch and Deliver. Deliver also verifies the v1 HMAC. The server stores the event digest and updates status or adds a closed UTC hour's delta in one transaction. Identical retries succeed without changing totals. Reuse of an ID with different data fails. The most recent status includes the receipt time. GetInstallation returns up to 168 usage hours newest first. Use the oldest returned hour as the exclusive upper bound for the next page. Provider totals do not create a Delino charge.

Use forward-only Goose migrations at startup with a direct PostgreSQL session. The installation table stores the token digest, encrypted signing key and policy. Keep event digests for the installation lifetime so delayed retries remain idempotent.

`MAX_RECEIPTS_PER_INSTALLATION` bounds the event IDs that one installation can store, for status and usage events together. It is a positive integer and defaults to 2000000, which holds about 3.8 years of one status report each minute. The server stops at startup on any other value. Use the same value on every replica. A full installation rejects a new event ID with `resource_exhausted` and stores nothing: no receipt, usage or status. A stored ID stays idempotent: the same data succeeds and different data fails with `already_exists`. Receipts are never removed, so a full installation accepts new events only after the operator raises the value. Its owner then [replays the held deliveries](../oss-servers/gateway/OPERATIONS.md#hybrid-installations). Fetch continues to renew the lease. The database counts the receipts of each installation. The database contains aggregate counts and costs only for Hybrid installations.

## Storage

Use a dedicated database and the same 32-byte encryption key on all replicas. Apply the [Gateway snapshot checks](servers-delino-gateway-contract.md#storage) before starting workers. The shared store initializes the versioned `delino-gateway-managed` row under an advisory lock. It encrypts the snapshot and serializes writes across all workspaces. This limits throughput. Size the preview for the retained state. Keep daily database backups and retain the key separately. Restore both together before accepting traffic. The default request, usage, audit and idempotency retention periods are 30 days, 365 days, 365 days and 24 hours respectively. The [audit log limits](servers-delino-gateway-contract.md#storage) also apply, and all users share them.

## Security

Register the Logto API resource `https://gateway.api.delino.io` with the user scope `gateway:manage`. Validate each access token with the shared validator. Accept a [service token](#service-tokens) only on `ManagementService/Execute`. Reject Logto machine tokens on every call. Also reject delegated identity headers and local console sessions. Use the Logto subject to verify the Accounts membership. Pass the verified member to the engine on each management call. Never trust an actor ID from the body.

On Fly, the API listens on an IPv4-only TCP socket at `ADDR`. This keeps the listener off Fly's private IPv6 network. Outside Fly, `ADDR` supports both IPv4 and IPv6 bindings.

On Fly, the API uses `Fly-Client-IP` as the caller address when a private IPv4 TCP peer supplies exactly one valid IP address without a zone. This address applies to CIDR policy checks for inference, Realtime and Playground through the management API. If the header is absent or fails validation, or the request runs outside Fly, the API uses the TCP peer address. `X-Forwarded-For` does not set this address.

Configure `DATABASE_URL`, base64 `MASTER_KEY` and HTTPS `LOGTO_ISSUER` (tenant origin plus `/oidc`) through Infisical at `/servers/gateway-api`. The deployment supplies `ADDR`. Set `PROVIDER_ORIGINS` to a comma-separated list of trusted public HTTPS origins for real providers. The value replaces the default, which is the HTTPS origin of every [curated preset](servers-delino-gateway-contract.md#interfaces-and-contracts). A provider's base URL can have a path. Its origin must equal a listed origin exactly as written. Reject user information, a query, a fragment, dot segments, encoded paths, another spelling of the host and a port that the list does not name. Loopback presets are never approved. Use the same list on every replica. Removing an origin prevents new registrations. Remove existing routes and credentials before retiring an origin. Set `PUBLIC_ORIGIN` to the HTTPS origin that clients use to reach the API. It defaults to `https://gateway.api.delino.io` and the development listener has no default. Managed video links use this origin, never the `Host` header of a request. Set `MODELS_DEV_URL` to an HTTPS mirror of the models.dev catalog or to `off` to stop the [daily download](servers-delino-gateway-contract.md#interfaces-and-contracts). The default is `https://models.dev/api.json`. Only Mock can run without a provider key. Supply `Secret` in `credential.set`. Keep keys out of command arguments, logs and configuration documents.

Browsers can call the Connect services only from the origins in `CORS_ORIGINS`. The default is the console origin `https://console.delino.io`. The development listener also allows `https://console.delino.localhost` and `http://127.0.0.1:14100`. A comma-separated list replaces the default. Write each HTTP or HTTPS origin exactly as a browser sends it. The server stops at startup on any other form. A preflight from another origin gets 403. Responses expose `X-Request-ID`, allow no cookies and carry `Vary: Origin`. Inference paths return no CORS headers. An allowed origin grants no access without a valid token.

All hosted API responses carry `Content-Security-Policy: sandbox`, including inference, resource downloads, management, CORS preflights and errors. The policy restricts documents that a browser loads from the API origin. API clients receive the native response media types and bodies.

## Logging

Use shared telemetry for structured logs, runtime metrics and error reports. Enable OTLP, GlitchTip and Pyroscope with the [standard server settings](repository-defaults.md). Log request IDs and fixed outcomes. Never record headers, bodies, provider responses or secret values.

On failure, the server logs one error-level `gateway_server_failed` record with `stage` set to the failing stage and exits with status 1. After telemetry setup, the server writes the record to standard output and, before the OTLP flush and error-report shutdown, to the OTLP log export and GlitchTip, so both receive it. A failure during telemetry setup writes the record to standard output only.

`net/http` internal errors, such as the report of a recovered handler panic with its stack trace and the report of a superfluous `WriteHeader` call, are emitted as error-level records through the shared telemetry logger by `http.Server.ErrorLog`, so each one produces a GlitchTip error report when error reports are enabled. They carry no request ID or fixed outcome. `http.ErrAbortHandler` panics stay unlogged, as `net/http` defines.

When the service rejects a Logto user on `ManagementService/Execute` or `CloudService`, it generates a request ID. The error carries the ID in `X-Request-ID` and in a `Failure` detail with a common code and `retryable` set to false. An invalid token or a machine token gets `authentication_required`. A missing `gateway:manage` scope gets `permission_denied`. The `auth_rejected` record logs the same request ID, outcome and retryability, and `auth_accepted` logs a request ID.

## Build and Test

Run `pnpm dev` or `pnpm --filter @servers/gateway-api dev` to serve the Cloud API at `http://127.0.0.1:18800`. The [web console](apps-delino-gateway-cloud-foundation.md) uses `https://console.delino.localhost`. The [self-hosted Gateway](servers-delino-gateway-contract.md#build-and-test) uses `https://gateway.oss.localhost`.

The development task skips startup if any of `DATABASE_URL`, `MASTER_KEY` or `LOGTO_ISSUER` is missing. The production command fails closed.

Run `go test -race ./servers/gateway-api/...` with `GATEWAY_API_TEST_DATABASE_URL` pointing to a disposable PostgreSQL cluster with permission to create databases.

## Dependencies and Integrations

Logto, PostgreSQL, the Gateway engine and customer-selected providers. [Delino Accounts](https://accounts.delino.io) owns account management. The hosted service reports successful model requests to Accounts.

## Change Triggers

Update this document and the [project index](project-delino-gateway-cloud.md) when the deployment, identity boundary, storage or billing changes.

## References

[Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md) · [Authentication](repository-auth-contract.md)

## Hosted usage

Grant the Gateway machine client `accounts:report-usage` and map it to `gateway`. Require an allowed account for the verified key owner's organization before dispatching new model work through the native API or Playground. Mock requests and cache or idempotency replays require no billing lookup. Deny unlinked, blocked and suspended organizations and fail closed when Accounts is unavailable. Keep authenticated reads and cleanup available even when billing denies new work or the status lookup fails. Management and Hybrid reporting remain available. Record 100 micro-USD once in the transaction that settles a successful model request. If a report closes the selected window before the usage write, retry just that write once in the same transaction using the current window. Exclude mock, shadow, failed, uncertain and replayed responses. File uploads, token counts, listings, polling, retrievals, downloads, cancellations and deletions run no model and incur no hosted fee. A batch submission counts as one request. A normally closed Realtime session incurs one hosted fee even if its provider charge still needs reconciliation. A provider fallback stays part of its original request. The hosted server sends [usage reports](repository-billing-contract.md#usage-delivery).
