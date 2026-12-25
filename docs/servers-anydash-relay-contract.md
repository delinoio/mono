# servers-anydash relay contract

## Scope

This contract owns two components of [`anydash`](project-anydash.md): `anydash-relay`, the relay source in `oss/anydash/`, and `anydash-api`, the server in `servers/anydash-api/` that Delino hosts. `anydash-api` runs the relay and has no other feature now. The relay changes an event from a service into a notification on the user's devices. It starts every notification of the app and supports every service ID of the [project index](project-anydash.md#cross-domain-invariants).

## Runtime and Language

Go. The hosted relay runs as a container on the shared VPS. The same source builds a command that other people can host. The function that forwards Firebase alerts uses TypeScript, because Cloud Functions for Firebase does not support Go.

## Users and Operators

- AnyDash installations that register for notifications.
- Third-party services that send events.
- Operators of the hosted relay or a self-hosted relay.

## Interfaces and Contracts

Host of `anydash-api`: `https://anydash.api.delino.io`.

### Relay service

The app calls the relay with Connect RPC. `oss/anydash/proto/v1/relay.proto` defines `delino.anydash.v1.RelayService`:

| RPC                   | Credential                                | Purpose                                                                                   |
| --------------------- | ----------------------------------------- | ----------------------------------------------------------------------------------------- |
| `RegisterDevice`      | none                                      | Register an installation and return its device credential                                 |
| `UpdatePushToken`     | device credential                         | Replace the push token of an iOS or Android device after the platform changes it          |
| `DeleteDevice`        | device credential                         | Delete the installation and its subscriptions                                             |
| `CreateEndpoint`      | device credential                         | Create an endpoint, subscribe the device and return the endpoint and subscription secrets |
| `SubscribeEndpoint`   | device credential and subscription secret | Subscribe another device to an endpoint                                                   |
| `UnsubscribeEndpoint` | device credential                         | Stop the events of an endpoint for this device                                            |
| `RenewEndpoint`       | device credential                         | Record the new expiry time of a Google Forms watch                                        |
| `DeleteEndpoint`      | device credential                         | Delete an endpoint for all its devices                                                    |
| `WatchEvents`         | device credential                         | Stream the events of a desktop device                                                     |

- A device can renew or delete only an endpoint that it subscribes to. The relay deletes an endpoint that has no subscription.
- `WatchEvents` is server-streaming. The relay sends a keepalive at least every 30 seconds and ends the stream before 14 minutes. The app then connects again.
- Send the device credential as a bearer token in the `Authorization` header.
- Commit the Go bindings next to the schema, as the [Gateway API](protos-delino-gateway-contract.md) does. The Rust shell of the app calls the service, because the frontend never receives the device credential. Confirm the Rust client library before implementation.
- Preserve existing field numbers and RPC names after the first release. Installed app versions keep calling the hosted relay.

### Plain HTTP routes

Only callers that cannot use Connect RPC use plain HTTP:

| Route                              | Credential          | Purpose                                                                     |
| ---------------------------------- | ------------------- | --------------------------------------------------------------------------- |
| `POST /v1/hooks/{endpoint_secret}` | endpoint secret     | Accept a webhook in the format of the service that the endpoint names       |
| `POST /v1/pubsub/google-forms`     | Google-signed token | Accept a Google Forms event from the Pub/Sub push subscription of the relay |
| `GET /healthz`                     | none                | Report readiness                                                            |

### Event sources

| Service ID       | Source                                                                                   | Registration with the service                                                                                                            |
| ---------------- | ---------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| `sentry`         | Webhook                                                                                  | The app creates a service hook when the project has the `servicehooks` feature. Otherwise, the user adds the endpoint URL.               |
| `glitchtip`      | Webhook                                                                                  | The app creates a project alert with the endpoint URL.                                                                                   |
| `grafana`        | Webhook                                                                                  | The app creates a contact point. The user selects it in alert rules or notification policies.                                            |
| `cloudflare`     | Webhook                                                                                  | The app creates a webhook destination and a notification policy for the alert types that the user selects.                               |
| `posthog`        | Webhook of insight alerts and error tracking alerts                                      | The app adds a webhook destination to the insight alerts that the user selects. The user adds the endpoint URL to error tracking alerts. |
| `supabase`       | Platform webhook of project events; check request when the organization has no access    | The app creates the platform webhook with the Management API.                                                                            |
| `firebase`       | Webhook from a function that receives Firebase alerts in the user's own Firebase project | The user deploys the function, which needs the Blaze plan, with the endpoint URL.                                                        |
| `google_forms`   | Forms API watch through Pub/Sub                                                          | The app creates one watch for each form.                                                                                                 |
| `search_console` | Check request                                                                            | None                                                                                                                                     |

- The relay never registers itself with a service, because it has no credential of the service. The [app contract](apps-anydash-foundation.md#notifications) owns the registration rules.
- For Grafana, use the Alert notifications API, because the older contact point endpoints are deprecated. The app does not write the notification policies, because a write replaces the policies of the user.
- Supabase gives platform webhooks only to organizations on its early access list and answers other organizations with the error code `access_disabled`. Remove the check requests for `supabase` when Supabase gives the webhooks to every organization.
- Firebase sends alerts only to its console, email and functions. `oss/anydash/` contains the source of the function and defines the body that it sends. The function forwards Crashlytics, Performance Monitoring and App Distribution alerts.
- The Search Console API has no push and does not contain the issue messages that Search Console sends by email. The app reports new sitemap errors and warnings.

### Google Forms watches

- The Pub/Sub topic must belong to the Google Cloud project of the app's OAuth client. Its push subscription calls the relay with a token that Google signs. The relay verifies the signature, the audience and the service account of the token.
- The endpoint secret of a `google_forms` endpoint is the watch ID. The app creates the watch with this ID and its own Google credential, and the relay finds the endpoint from the watch ID in the event. A watch ID has at most 63 lowercase letters, digits and hyphens.
- Google permits one watch for each user, form and event type in a project. Devices of one user share the endpoint of a form.
- A watch expires after seven days. The app renews it when it runs and after a check request, and reports the new expiry time with `RenewEndpoint`. The relay sends a check request each day from two days before the expiry. One day before the expiry, it sends a notification that asks the user to open the app.
- Google does not renew an expired watch. The app creates it again with the same watch ID and reports the new expiry time. The relay keeps the endpoint after the watch expires, so that the user does not set up notifications again.
- An event contains only IDs, and Google sends at most one event every 30 seconds for each watch. The notification says that the form has new responses, without the form name or the number of responses.

### Check requests

- A check request asks the app to read a service with the credential on the device, because the relay never has that credential. It shows no notification itself.
- Send it as a background push on iOS, as a data message with normal priority on Android and as an event of `WatchEvents` on desktop.
- Request a check once each day for `search_console` and once each hour for `supabase`. Combine the requests for one device, so that it receives at most one each hour. Apple advises against more than two or three background pushes each hour.

### Events and delivery

- The relay sends an event to every device that subscribes to the endpoint. An event contains the service ID, connection ID, event type, a title of at most 120 characters and an optional resource ID. The app reads the details from the service.
- Send Android pushes through Firebase Cloud Messaging and iOS pushes through Apple Push Notification service. Send events to desktop devices through `WatchEvents`, also when another relay process holds the stream.
- Delivery is best effort. The relay removes duplicate deliveries, retries temporary push failures for at most five minutes, holds an event for a desktop device without a stream in memory for at most five minutes and deletes a device when the platform reports that its push token is no longer valid.

## Storage

- The hosted relay uses PlanetScale Postgres. A self-hosted relay uses PostgreSQL.
- Store the device ID, push token, platform, credential hash, endpoint ID, endpoint secret hash, subscription secret hash, subscriptions, service ID, connection ID, watch expiry time, check schedule and timestamps. IDs are UUID v7.
- Do not store event bodies or titles. Keep the identifiers that detect duplicates for one hour.
- Delete a device that has not contacted the relay for 180 days. The app contacts the relay at least once every 30 days when it runs.

## Security

- The [authentication contract](repository-auth-contract.md#documented-exceptions) lists the credentials. Generate the device credential, the endpoint secret and the subscription secret from 32 random bytes each, return them once and store only their SHA-256 hashes.
- The relay reads webhook bodies in memory to make the title. The app tells the user this before it creates an endpoint.
- Never accept or store a credential of a third-party service.
- Limit a webhook body to 1 MiB. Limit registrations for each source address, and endpoints and events for each device. Reject RPCs over a limit with `resource_exhausted` and webhooks over a limit with HTTP 429.
- An unknown or deleted endpoint returns the same HTTP 404 response.
- Push platform keys are secrets and follow the [environment contract](repository-environment-contract.md). A self-hosted relay needs its own platform keys and an app build signed for them, because the push platforms bind keys to an app. For Google Forms, that build also needs an OAuth client and a Pub/Sub topic of the same Google Cloud project.

## Logging

Use `log/slog`. Log the device ID, endpoint ID, service ID, result and duration. Never log credentials, endpoint URLs, watch IDs, push tokens, event bodies or titles. The HTTP access log replaces the endpoint secret in the path with a fixed value.

## Build and Test

- Tests cover each event source, authorization between devices, shared endpoints, duplicates, limits, expired push tokens, stream reconnection, watch expiry, check schedules and log redaction, with local fixtures for both push platforms and Pub/Sub.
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
- [Google Forms watches](https://developers.google.com/workspace/forms/api/reference/rest/v1/forms.watches)
- [Pub/Sub push authentication](https://docs.cloud.google.com/pubsub/docs/authenticate-push-subscriptions)
- [PostHog alerts](https://posthog.com/docs/alerts)
- [Supabase platform webhooks](https://supabase.com/docs/guides/platform/webhooks)
- [Firebase alert events](https://firebase.google.com/docs/functions/alert-events)
- [Sentry service hooks](https://docs.sentry.io/api/projects/register-a-new-service-hook/)
- [GlitchTip API](https://app.glitchtip.com/api/openapi.json)
- [Grafana Alert notifications API](https://grafana.com/docs/grafana-cloud/learn-and-build/developer-resources/api-reference/http-api/alert-notifications/)
- [Cloudflare notification webhooks](https://developers.cloudflare.com/api/resources/alerting/subresources/destinations/subresources/webhooks/methods/create/)
- [Search Console API](https://developers.google.com/webmaster-tools/v1/api_reference_index)
- [Apple background pushes](https://developer.apple.com/documentation/usernotifications/pushing-background-updates-to-your-app)
