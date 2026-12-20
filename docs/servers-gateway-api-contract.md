# Gateway Cloud API

## Scope

`servers/gateway-api/` serves hosted inference and management. The service deploys to the shared VPS behind Caddy.

## Runtime and Language

Go with the [embedded Gateway](servers-delino-gateway-contract.md#embedding) and PlanetScale Postgres.

## Users and Operators

Logto users manage their own workspaces through Connect. Programs use a virtual key with the native SDK for their provider.

## Interfaces and Contracts

Use the [Gateway v1 management service](protos-delino-gateway-contract.md). Call `identity.list` first to provision or discover the caller's workspace. Users can create teams and workspaces, register providers and encrypted credentials, manage aliases, keys and policies, inspect models, requests, budgets, usage and audits, and run estimates, simulations and Playground. Local login, installation administration, bulk imports, scheduled secret delivery and webhooks are unavailable.

Send inference to `/v1/`, `/v1beta/` or `/api/v1/` with a virtual key. The [native protocol and limits](../gateway/OPERATIONS.md) apply. The server maintains reservations and recovers interrupted requests in background workers. Use `GET /healthz` to check database connectivity.

## Storage

Use a dedicated database and the same 32-byte encryption key on all replicas. The shared store initializes the versioned `delino-gateway-managed` row under an advisory lock. It encrypts the snapshot and serializes writes across all workspaces. This limits throughput. Size the preview for the retained state. Keep daily database backups and retain the key separately. Restore both together before accepting traffic. The default request, usage, audit and idempotency retention periods are 30 days, 365 days, 365 days and 24 hours respectively.

## Security

Register the Logto API resource `https://gateway.api.delino.io` with the user scope `gateway:manage`. Validate each access token with the shared validator. Reject machine tokens, delegated identity headers and local console sessions. Use the Logto subject as the foreign identity. Never trust an actor ID from the body.

Configure `DATABASE_URL`, base64 `MASTER_KEY` and HTTPS `LOGTO_ISSUER` (tenant origin plus `/oidc`) through Infisical at `/servers/gateway-api`. The deployment supplies `ADDR`. Set `PROVIDER_ORIGINS` to a comma-separated list of trusted public HTTPS origins for real providers. It defaults to `https://api.openai.com`. Use the same list on every replica. Removing an origin prevents new registrations. Remove existing routes and credentials before retiring an origin. Only Mock can run without a provider key. Supply `Secret` in `credential.set`. Keep keys out of command arguments, logs and configuration documents.

## Logging

Use shared telemetry for structured logs, runtime metrics and error reports. Enable OTLP, GlitchTip and Pyroscope with the [standard server settings](repository-defaults.md). Log request IDs and fixed outcomes. Never record headers, bodies, provider responses or secret values.

## Build and Test

Run `pnpm --filter @servers/gateway-api dev` for the development listener on `127.0.0.1:18800`. The development task skips startup without the three required settings. The production command fails closed. Run `go test -race ./servers/gateway-api/...` with `GATEWAY_API_TEST_DATABASE_URL` pointing to a disposable PostgreSQL cluster with permission to create databases.

## Dependencies and Integrations

Logto, PostgreSQL, the Gateway engine and customer-selected providers. [Delino Accounts](https://accounts.delino.io) owns account management. This preview does not report billable usage.

## Change Triggers

Update this document and the [project index](project-delino-gateway-cloud.md) when the deployment, identity boundary, storage or billing changes.

## References

[Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md) · [Authentication](repository-auth-contract.md)
