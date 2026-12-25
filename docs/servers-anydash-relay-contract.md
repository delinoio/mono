# servers-anydash relay contract

## Scope

This contract owns two components of [`anydash`](project-anydash.md): `anydash-relay`, the relay source in `oss/anydash/`, and `anydash-api`, the server in `servers/anydash-api/` that Delino hosts. `anydash-api` runs the relay and has no other feature now. The relay changes a webhook from a service into a push notification on the user's iOS and Android devices. It is the only source of notifications on these platforms.

## Runtime and Language

Go. The hosted relay runs as a container on the shared VPS. The same source builds a command that other people can host.

## Users and Operators

- AnyDash installations that register for push notifications.
- Third-party services that send webhooks.
- Operators of the hosted relay or a self-hosted relay.

## Interfaces and Contracts

Host of `anydash-api`: `https://anydash.api.delino.io`.

### Relay service

The app calls the relay with Connect RPC. `oss/anydash/proto/v1/relay.proto` defines `delino.anydash.v1.RelayService`:

| RPC               | Credential        | Purpose                                                   |
| ----------------- | ----------------- | --------------------------------------------------------- |
| `RegisterDevice`  | none              | Register an installation and return its device credential |
| `UpdatePushToken` | device credential | Replace the push token after the platform changes it      |
| `DeleteDevice`    | device credential | Delete the installation and all its endpoints             |
| `CreateEndpoint`  | device credential | Create an endpoint for one connection and return its URL  |
| `DeleteEndpoint`  | device credential | Delete an endpoint                                        |

- Send the device credential as a bearer token in the `Authorization` header.
- Commit the Go bindings next to the schema, as the [Gateway API](protos-delino-gateway-contract.md) does. The Rust shell of the app calls the service, because the frontend never receives the device credential. Confirm the Rust client library before implementation.
- Preserve existing field numbers and RPC names after the first release. Installed app versions keep calling the hosted relay.

### Plain HTTP routes

Only callers that cannot use Connect RPC use plain HTTP:

| Route                              | Credential      | Purpose                                                               |
| ---------------------------------- | --------------- | --------------------------------------------------------------------- |
| `POST /v1/hooks/{endpoint_secret}` | endpoint secret | Accept a webhook in the format of the service that the endpoint names |
| `GET /healthz`                     | none            | Report readiness                                                      |

### Events and delivery

- Supported webhook sources: `sentry`, `glitchtip`, `grafana` and `cloudflare`. Other services have no notifications on iOS and Android until this contract adds them.
- `google_forms` needs Google Cloud Pub/Sub and a watch that the app renews each week. Define that flow here before its implementation.
- A push contains the service ID, connection ID, event type, a title of at most 120 characters and an optional resource ID. The app reads the details from the service.
- Send Android pushes through Firebase Cloud Messaging and iOS pushes through Apple Push Notification service. Desktop apps do not receive pushes. They [check connections while they run](apps-anydash-foundation.md#notifications).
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
- Limit a webhook body to 1 MiB. Limit registrations for each source address, and endpoints and events for each device. Reject RPCs over a limit with `resource_exhausted` and webhooks over a limit with HTTP 429.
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

- Update the [app contract](apps-anydash-foundation.md) when an RPC, route, event or limit that the app uses changes.
- Update the [authentication contract](repository-auth-contract.md) when a credential changes.

## References

- [project-anydash.md](project-anydash.md)
- [repository-defaults.md](repository-defaults.md)
- [Google Forms push notifications](https://developers.google.com/workspace/forms/api/guides/push-notifications)
