# servers-anydash relay contract

## Scope

This contract owns the `anydash-relay` component of [`anydash`](project-anydash.md): the relay source in `oss/anydash/relay/` and the Delino deployment package in `servers/anydash-relay/`. The relay changes a webhook from a service into a push notification on the user's devices.

## Runtime and Language

Go. The hosted relay runs as a container on the shared VPS. The same source builds a command that other people can host.

## Users and Operators

- AnyDash installations that register for push notifications.
- Third-party services that send webhooks.
- Operators of the hosted relay or a self-hosted relay.

## Interfaces and Contracts

Host of the Delino relay: `https://anydash-relay.api.delino.io`.

| Route                                | Credential        | Purpose                                                   |
| ------------------------------------ | ----------------- | --------------------------------------------------------- |
| `POST /v1/devices`                   | none              | Register an installation and return its device credential |
| `PUT /v1/devices/self/push-token`    | device credential | Replace the push token after the platform changes it      |
| `DELETE /v1/devices/self`            | device credential | Delete the installation and all its endpoints             |
| `POST /v1/endpoints`                 | device credential | Create an endpoint for one connection and return its URL  |
| `DELETE /v1/endpoints/{endpoint_id}` | device credential | Delete an endpoint                                        |
| `POST /v1/hooks/{endpoint_secret}`   | endpoint secret   | Accept a webhook from the service that the endpoint names |
| `GET /healthz`                       | none              | Report readiness                                          |

- These routes use plain HTTP and JSON, not Connect RPC, because third-party services call the webhook route and self-hosted relays need a small public interface.
- Supported webhook sources: `sentry`, `glitchtip`, `grafana` and `cloudflare`. Other services use background checks until this contract adds them.
- `google_forms` needs Google Cloud Pub/Sub and a watch that the app renews each week. Define that flow here before its implementation.
- A push contains the service ID, connection ID, event type, a title of at most 120 characters and an optional resource ID. The app reads the details from the service.
- Send Android pushes through Firebase Cloud Messaging and iOS pushes through Apple Push Notification service. Desktop apps use background checks.
- Delivery is best effort. The relay removes duplicate deliveries, retries temporary push failures for at most five minutes and deletes a device when the platform reports that its push token is no longer valid.

## Storage

- The hosted relay uses PlanetScale Postgres. A self-hosted relay uses PostgreSQL.
- Store the device ID, push token, platform, credential hash, endpoint ID, endpoint secret hash, service ID, connection ID and timestamps. IDs are UUID v7.
- Do not store webhook bodies or push titles. Keep the identifiers that detect duplicates for one hour.
- Delete a device that has not contacted the relay for 180 days. The app contacts the relay at least once every 30 days when it runs.

## Security

- The [authentication contract](repository-auth-contract.md#documented-exceptions) lists both credentials. Generate each from 32 random bytes, return it once and store only its SHA-256 hash.
- The relay reads webhook bodies in memory to make the title. The app tells the user this before it creates an endpoint.
- Never accept or store a credential of a third-party service.
- Limit a webhook body to 1 MiB. Limit registrations for each source address, and endpoints and events for each device. Reject requests over a limit with HTTP 429.
- An unknown or deleted endpoint returns the same HTTP 404 response.
- Push platform keys are secrets and follow the [environment contract](repository-environment-contract.md). A self-hosted relay needs its own platform keys and an app build signed for them, because the push platforms bind keys to an app.

## Logging

Use `log/slog`. Log the device ID, endpoint ID, service ID, result and duration. Never log credentials, endpoint URLs, push tokens, webhook bodies or titles. The HTTP access log replaces the endpoint secret in the path with a fixed value.

## Build and Test

- Tests cover each supported webhook format, authorization between devices, duplicates, limits, expired push tokens and log redaction, with local fixtures for both push platforms.
- Run `pnpm check:changed` before each commit.

## Dependencies and Integrations

- The hosted deployment follows the [deployment workflow](repository-workflow-contract.md#deployment-workflow).
- The relay does not call or import another Delino service.

## Change Triggers

- Update the [app contract](apps-anydash-foundation.md) when a route, event or limit that the app uses changes.
- Update the [authentication contract](repository-auth-contract.md) when a credential changes.

## References

- [project-anydash.md](project-anydash.md)
- [repository-defaults.md](repository-defaults.md)
- [Google Forms push notifications](https://developers.google.com/workspace/forms/api/guides/push-notifications)
