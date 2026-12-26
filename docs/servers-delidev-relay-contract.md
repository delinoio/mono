# servers-delidev relay contract

## Scope

This contract owns two components of [`delidev`](project-delidev.md): `delidev-relay`, the relay source in `oss/delidev/` with its schema in `protos/delino/delidev/`, and `delidev-api`, the server in `servers/delidev-api/` that Delino hosts. `delidev-api` runs the relay and has no other feature now. It is not deployed yet. The relay is implemented, and people can [host it](../oss/delidev/packaging/README.md) from source. No release of it exists yet. The relay changes an event from a service into a notification on the user's devices. It starts every notification of the [service connections](apps-delidev-services-contract.md) and supports every service ID of the [project index](project-delidev.md#service-connections).

## Runtime and Language

Go. The hosted relay runs on a Fly Machine in Ashburn. The same source builds a command that other people can host. The function that forwards Firebase alerts uses TypeScript, because Cloud Functions for Firebase does not support Go.

## Users and Operators

- DeliDev installations that register for notifications.
- Third-party services that send events.
- Operators of the hosted relay or a self-hosted relay.

## Interfaces and Contracts

Host of `delidev-api`: `https://delidev.api.delino.io`.

### Relay service

The app calls the relay with Connect RPC. `protos/delino/delidev/v1/relay.proto` defines `delino.delidev.v1.RelayService`:

| RPC                   | Credential                                | Purpose                                                                                   |
| --------------------- | ----------------------------------------- | ----------------------------------------------------------------------------------------- |
| `RegisterDevice`      | none                                      | Register an installation and return its device credential                                 |
| `UpdatePushToken`     | device credential                         | Replace the push token of an iOS or Android device after the platform changes it          |
| `DeleteDevice`        | device credential                         | Delete the installation and its subscriptions                                             |
| `CreateEndpoint`      | device credential                         | Create an endpoint, subscribe the device and return the endpoint and subscription secrets |
| `SubscribeEndpoint`   | device credential and subscription secret | Subscribe another device to an endpoint                                                   |
| `UnsubscribeEndpoint` | device credential                         | Stop the events of an endpoint for this device                                            |
| `DeleteEndpoint`      | device credential                         | Delete an endpoint for all its devices                                                    |
| `WatchEvents`         | device credential                         | Stream the events of a desktop device                                                     |

- A device can delete only an endpoint that it subscribes to. The relay deletes an endpoint that has no subscription.
- `WatchEvents` is server-streaming. The relay sends a keepalive at least every 30 seconds and ends the stream before 14 minutes. The app then connects again. A device has one stream in each relay process: a new stream ends the older one with `aborted`. The stream of a deleted device ends with `unauthenticated`, and a stopping relay ends its streams with `unavailable`.
- Send the device credential as a bearer token in the `Authorization` header.
- `CreateEndpoint` names the event source: a webhook or a check request. The relay accepts only the sources of the [event sources](#event-sources) table. An endpoint for check requests accepts no webhook.
- The error for an endpoint that the device does not subscribe to is the same as for an endpoint that does not exist.
- An iOS or Android device can register without a push token and set it later. One device owns a push token: a registration or an update with a token removes it from the device that had it before, so that a reinstalled app receives each event one time.
- Commit the Go and TypeScript bindings next to the schema, as the [Gateway API](protos-delino-gateway-contract.md) does. `scripts/protos.sh` generates and checks both. The private workspace package exports the TypeScript bindings at `@delino/delidev-protos/v1/relay_pb`. The Rust shell of the app calls the service, because the frontend never receives the device credential. The [service connections contract](apps-delidev-services-contract.md#dependencies-and-integrations) describes the Rust client.
- Preserve existing field numbers and RPC names after the first release. Installed app versions keep calling the hosted relay.

### Plain HTTP routes

Only callers that cannot use Connect RPC use plain HTTP:

| Route                              | Credential      | Purpose                                                               |
| ---------------------------------- | --------------- | --------------------------------------------------------------------- |
| `POST /v1/hooks/{endpoint_secret}` | endpoint secret | Accept a webhook in the format of the service that the endpoint names |
| `GET /healthz`                     | none            | Report readiness                                                      |

### Event sources

| Service ID       | Source                                                                                   | Registration with the service                                                                                                                |
| ---------------- | ---------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| `sentry`         | Webhook                                                                                  | The app creates a service hook for `event.alert` when the project has the `servicehooks` feature. Otherwise, the user adds the endpoint URL. |
| `glitchtip`      | Webhook                                                                                  | The app creates a project alert with the endpoint URL.                                                                                       |
| `grafana`        | Webhook                                                                                  | The app creates a contact point. The user selects it in alert rules or notification policies.                                                |
| `cloudflare`     | Webhook                                                                                  | The app creates a webhook destination and a notification policy for the alert types that the user selects.                                   |
| `posthog`        | Webhook of insight alerts and error tracking alerts                                      | The app adds a webhook destination to the insight alerts that the user selects. The user adds the endpoint URL to error tracking alerts.     |
| `supabase`       | Platform webhook of project events; check request when the organization has no access    | The app creates the platform webhook with the Management API.                                                                                |
| `firebase`       | Webhook from a function that receives Firebase alerts in the user's own Firebase project | The user deploys the function, which needs the Blaze plan, with the endpoint URL.                                                            |
| `search_console` | Check request                                                                            | None                                                                                                                                         |

- The relay never registers itself with a service, because it has no credential of the service. The [service connections contract](apps-delidev-services-contract.md#notifications) owns the registration rules.
- For Grafana, use the Alert notifications API, because the older contact point endpoints are deprecated. The app does not write the notification policies, because a write replaces the policies of the user.
- Supabase gives platform webhooks only to organizations on its early access list and answers other organizations with the error code `access_disabled`. Remove the check requests for `supabase` when Supabase gives the webhooks to every organization.
- Firebase sends alerts only to its console, email and functions. `oss/delidev/firebase/` contains the source of the function and defines the body that it sends. The function forwards Crashlytics, Performance Monitoring and App Distribution alerts.
- The body for `firebase` is a JSON object with `version` (1), `id` (the ID of the Firebase event), `alertType` (the Firebase alert type), `title` and the optional `appId` and `resourceId`. The function sends no name, email address, device identifier or feedback text of a tester. It keeps the endpoint URL in Secret Manager and accepts only an HTTPS URL. Cloud Functions repeats an alert after a network failure, HTTP 429 or a 5XX response, and the function drops an alert that is older than one hour.
- The relay reads three Sentry formats: service hooks, the webhooks integration of a project and an internal integration. A Sentry service hook for `event.created` sends a webhook for each event of an issue, so the app does not select it.
- The relay reads only the fields that an event needs and ignores unknown fields. It rejects a body in another format with HTTP 400. A type that it does not know becomes an event with a general event type.
- The Search Console API has no push and does not contain the issue messages that Search Console sends by email. The app reports new sitemap errors and warnings.

### Check requests

- A check request asks the app to read a service with the credential on the device, because the relay never has that credential. It shows no notification itself.
- Send it as a background push on iOS, as a data message with normal priority on Android and as an event of `WatchEvents` on desktop.
- Request a check once each day for `search_console` and once each hour for `supabase`. The first one follows one interval after the subscription. Combine the requests for one device, so that it receives at most one each hour. A request names the connections to check. After a time without a running relay, a device receives one request and not one for each missed time. Apple advises against more than two or three background pushes each hour.

### Events and delivery

- The relay sends an event to every device that subscribes to the endpoint. An event contains an event ID, the service ID, connection ID, event type, a title of at most 120 characters and an optional resource ID. `EventType` in the schema lists the event types. The app reads the details from the service. The relay removes line breaks, control characters and characters that change the text direction from a title.
- Send Android pushes through the HTTP v1 API of Firebase Cloud Messaging and iOS pushes through Apple Push Notification service with a token signing key. The platforms keep an event for an offline device for 24 hours and a check request for one hour. Send events to desktop devices through `WatchEvents`, also when another relay process holds the stream.
- The relay processes that share a database tell each other about events with PostgreSQL notifications, which no table stores. `LISTEN` needs a session of its own, so the database URL must not name a pooler in transaction mode. For PlanetScale Postgres, use the direct port 5432 and not the PgBouncer port 6432.
- A device can receive an event more than one time, for example when a stream breaks. The app ignores an event ID that it already handled.
- Delivery is best effort. The relay removes duplicate deliveries, retries temporary push failures for at most five minutes, holds an event for a desktop device without a stream in memory for at most five minutes and deletes a device when the platform reports that its push token is no longer valid.
- The relay waits at least 10 seconds before it repeats an FCM push, follows a `Retry-After` header and waits longer after each attempt. It does not repeat an APNs push after a 5XX response, because Apple allows that only after 15 minutes. It repeats an APNs push after a connection failure, a rate limit or an expired provider token.
- The relay deletes a device after the FCM error `UNREGISTERED` or the APNs status 410. Other errors about a token, such as the APNs reason `BadDeviceToken`, can also come from a wrong setting of the operator, so the relay only logs them.

### Push messages

iOS shows the title of an event as the notification. The app reads the other values from the `delidev` object of the push. An Android message contains only data, and the app shows the notification from `title`. Firebase Cloud Messaging can replace a waiting message that contains a notification with a newer one, so an offline device would lose events. All values are text.

| Key              | Messages | Value                                                                     |
| ---------------- | -------- | ------------------------------------------------------------------------- |
| `kind`           | both     | `event` or `check`                                                        |
| `event_id`       | event    | UUID v7                                                                   |
| `service_id`     | event    | Service ID of the [project index](project-delidev.md#service-connections) |
| `connection_id`  | event    | UUID v7 of the connection                                                 |
| `event_type`     | event    | Name of the `EventType` value, such as `EVENT_TYPE_ISSUE_ALERT`           |
| `title`          | event    | Title of the event                                                        |
| `resource_id`    | event    | Only when the event has one                                               |
| `received_at`    | event    | Time in the RFC 3339 format                                               |
| `check_id`       | check    | UUID v7                                                                   |
| `connection_ids` | check    | UUIDs of the connections to check, separated by commas                    |

## Storage

- The hosted relay uses PlanetScale Postgres. A self-hosted relay uses PostgreSQL.
- Store the device ID, push token, platform, credential hash, endpoint ID, endpoint secret hash, subscription secret hash, subscriptions, service ID, connection ID, check schedule and timestamps. IDs are UUID v7.
- Do not store event bodies or titles. Keep the identifiers that detect duplicates for one hour, as SHA-256 hashes. GlitchTip webhooks, some Sentry webhooks and Cloudflare test messages contain no identifier. For these, keep the hash of the body for one minute, because an equal body can be a new event later.
- Delete a device that has not contacted the relay for 180 days. The app contacts the relay at least once every 30 days when it runs.

## Security

- The [authentication contract](repository-auth-contract.md#documented-exceptions) lists the credentials. Generate the device credential, the endpoint secret and the subscription secret from 32 random bytes each, return them once and store only their SHA-256 hashes.
- The relay reads webhook bodies in memory to make the title. The app tells the user this before it creates an endpoint.
- Never accept or store a credential of a third-party service.
- Limit a webhook body to 1 MiB. Limit registrations for each source address, and endpoints and events for each device. An IPv6 source address counts as its /64 network. The relay reads `X-Forwarded-For` only from the reverse proxies that the operator lists. By default, a source address can register 20 devices each hour, and a device can create 60 endpoints each hour and have 50 subscriptions. The rates count in the memory of each relay process. Reject RPCs over a limit with `resource_exhausted`, webhooks over a rate limit with HTTP 429 and larger webhook bodies with HTTP 413. By default, a device receives at most 120 events each hour. The relay rejects a webhook when every subscribed device is over this limit, and otherwise sends the event to the other devices.
- An unknown or deleted endpoint returns the same HTTP 404 response.
- Push platform keys are secrets and follow the [environment contract](repository-environment-contract.md). The command reads them from the variables in the [relay guide](../oss/delidev/README.md#send-pushes). A relay without the keys of a platform drops the pushes for that platform. A self-hosted relay needs its own platform keys and an app build signed for them, because the push platforms bind keys to an app.

## Hosted server

`delidev-api` runs one always-on Machine behind Fly Proxy under the [Fly Machines](repository-workflow-contract.md#fly-machines) deployment contract.

- Its production settings are in the Infisical folder `/servers/delidev-api`. `DATABASE_URL` is required. `APNS_KEY`, `APNS_KEY_ID`, `APNS_TEAM_ID`, `APNS_TOPIC` and `APNS_ENVIRONMENT` configure iOS pushes, and `FCM_SERVICE_ACCOUNT` configures Android pushes. `LOG_LEVEL` is optional. The deployment sets `ADDR`. The [standard server settings](repository-defaults.md) turn on OTLP export, error reports and profiles.
- `TRUSTED_PROXIES` is not a setting of this server. It trusts only peers in private networks, with an IPv4-only listener behind Fly Proxy. On Fly the shared adapter discards incoming forwarding chains and sets the header from a single valid `Fly-Client-IP` received from the private IPv4 proxy.
- The registration limit counts the caller. The normalized `X-Forwarded-For` entry is the peer of Fly Proxy. When this peer is in the [Cloudflare networks](https://www.cloudflare.com/ips/), the server uses `CF-Connecting-IP`, which Cloudflare sets. It ignores this header from every other peer, because a caller could forge it. The DNS record can therefore be proxied or DNS-only.
- `servers/delidev-api/cmd/delidev-api/address.go` contains the Cloudflare networks. Update it when Cloudflare changes the list. Callers behind a missing network share one limit.
- Before the first deployment, create the PlanetScale database, the Infisical folder, the push keys and the DNS record of `delidev.api.delino.io`. Do not select `@servers/delidev-api` in a changeset before this setup is complete, because the failed deployment would stop the whole `deploy.yml` run.

## Logging

Use `log/slog`. Log the device ID, endpoint ID, event ID, service ID, result and duration, and the error code of a push platform. Never log credentials, endpoint URLs, push tokens, event bodies or titles. The hosted server sends the log records to the OpenTelemetry SDK through the shared telemetry package. The HTTP access log replaces the endpoint secret in the path with a fixed value.

## Build and Test

- Tests cover each event source, authorization between devices, shared endpoints, duplicates, limits, expired push tokens, stream reconnection, check schedules and log redaction, with local fixtures for both push platforms.
- Run the tests with `go test -race -count=1 ./oss/delidev/...`. `DELIDEV_RELAY_TEST_DATABASE_URL` is the URL of a disposable PostgreSQL server where the tests can create databases. Without it, the database tests are skipped.
- Run the tests of the hosted server with `go test -race -count=1 ./servers/delidev-api/...` and the same variable.
- `pnpm --filter @servers/delidev-api dev` runs the hosted server at `http://127.0.0.1:18900`. It skips the start when `DATABASE_URL` is missing.
- `oss/delidev/packaging/Dockerfile` builds the container image of a self-hosted relay from the repository root. The image runs the static command as a user without privileges and carries the license, the notice, `GO-LICENSE` and `THIRD-PARTY-LICENSES.txt` in `/usr/share/licenses/delidev-relay/`. Run `oss/delidev/packaging/check-image.sh` after a change to the packaging. It needs Docker with Compose, and CI does not run it. No workflow publishes the image.
- The tests of `@delino/delidev-firebase` compare its body with the fixture that the relay tests read. Run them with `pnpm --filter @delino/delidev-firebase test`.
- Run `pnpm check:changed` before each commit.

## Dependencies and Integrations

- The hosted server imports the relay from `oss/delidev/`. The relay never imports `servers/`.
- The hosted deployment follows the [deployment workflow](repository-workflow-contract.md#deployment-workflow).
- The relay does not call or import another Delino service.

## Change Triggers

- Update the [service connections contract](apps-delidev-services-contract.md) when an RPC, route, event or limit that the app uses changes.
- Update the [authentication contract](repository-auth-contract.md) when a credential changes.

## References

- [project-delidev.md](project-delidev.md)
- [repository-defaults.md](repository-defaults.md)
- [PostHog alerts](https://posthog.com/docs/alerts)
- [Supabase platform webhooks](https://supabase.com/docs/guides/platform/webhooks)
- [Firebase alert events](https://firebase.google.com/docs/functions/alert-events)
- [Sentry service hooks](https://docs.sentry.io/api/projects/register-a-new-service-hook/)
- [GlitchTip API](https://app.glitchtip.com/api/openapi.json)
- [Grafana Alert notifications API](https://grafana.com/docs/grafana-cloud/learn-and-build/developer-resources/api-reference/http-api/alert-notifications/)
- [Cloudflare notification webhooks](https://developers.cloudflare.com/api/resources/alerting/subresources/destinations/subresources/webhooks/methods/create/)
- [Search Console API](https://developers.google.com/webmaster-tools/v1/api_reference_index)
- [Apple background pushes](https://developer.apple.com/documentation/usernotifications/pushing-background-updates-to-your-app)
