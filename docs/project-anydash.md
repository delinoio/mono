# Project: anydash

## Goal

Give people one free, open source app to check and manage the cloud services that have no official mobile app or only a limited one. The app talks to each service directly, needs no Delino account and keeps the same setup on every device of a user.

## Project ID

`anydash`

## Domain Ownership Map

All paths are planned. Create each path in the change that starts its implementation.

- `apps/anydash/`: workspace package `@apps/anydash`, the Tauri app for iOS, Android, macOS, Windows and Linux: the React frontend and the Rust shell in `src-tauri/`.
- `oss/anydash/`: the push relay in Go, with its command, and the function that forwards Firebase alerts. Anyone can host the relay. `proto/` owns the `delino.anydash.v1` schema and `packaging/` owns the distribution files and release instructions.
- `servers/anydash-api/`: workspace package `@servers/anydash-api`, the server that Delino hosts. It runs the relay from `oss/anydash/` and owns every feature that only the hosted service has.

## Domain Contract Documents

- [App foundation](apps-anydash-foundation.md)
- [Push relay](servers-anydash-relay-contract.md)

## Cross-Domain Invariants

- Component IDs: `anydash-app` (`apps/anydash/`), `anydash-relay` (`oss/anydash/`) and `anydash-api` (`servers/anydash-api/`).
- Application identifier: `io.delino.anydash`. Product name: `AnyDash`.
- The app and the relay use Apache-2.0 and must build without `servers/`. The hosted server uses FSL-1.1-ALv2 under the [license contract](repository-license-contract.md) and imports the relay from `oss/anydash/`.
- The app and the self-hosted relay are free and have no advertisements. The hosted server has no paid plan now, but Delino can add paid features to it later. Before that change, record the paid features here, use Logto for the accounts that buy them and use `delino-accounts` for billing under the [billing contract](repository-billing-contract.md). Do not put billing code in `oss/anydash/`.
- The relay is a required part of the product: it starts every notification, on every platform and for every service ID. The app reads and manages each service directly, not through the relay. Service credentials never reach the relay or another Delino server.
- The app is a client with its own screens for each service. It does not show the website of a service in a webview.
- Service IDs, used in stored connections and relay events: `google_forms`, `sentry`, `glitchtip`, `grafana`, `cloudflare`, `posthog`, `search_console`, `supabase` and `firebase`.

### Identity exception

AnyDash has no user accounts now and does not use Logto. A user signs in to a third-party service only to use that service. The relay accepts these credentials, which the [authentication contract](repository-auth-contract.md#documented-exceptions) lists:

- A device credential manages the registration, the event stream and the endpoint subscriptions of one installation.
- An endpoint secret can only submit an event to the installations that subscribe to that endpoint.
- A subscription secret can only subscribe an installation to one endpoint.
- A Google-signed token authenticates only the delivery of Google Forms events from the Pub/Sub subscription of the relay.

No credential in this list identifies a person or gives access to a Delino account or another hosted service. The relay stores only hashes of the first three, limits request rates and supports revocation.

### Deviations from repository defaults

- The app uses Rust and TypeScript because Tauri requires them. The relay uses Go, and the function that forwards Firebase alerts uses TypeScript.
- The app uses Tauri 3, which is in alpha, like [DeliDev](project-delidev.md). Pin the Tauri crates and npm packages to the same exact versions as DeliDev, because alpha releases can break APIs, and update both apps together. Desktop builds use the Chromium Embedded Framework (CEF) through `tauri-runtime-cef`, so that the app renders with the same Chromium version on every desktop operating system. CEF support exists only in Tauri 3. CEF has no Android or iOS port, so mobile builds use the system webview through `tauri-runtime-wry`.
- The frontend uses Rsbuild, not Rspress, because it is an application that ships in the native bundles.
- The app and the relay use Connect RPC. Requests to a third-party service use the API of that service, and the relay accepts webhooks over plain HTTP because the sending service defines their format.
- The app does not collect product analytics or send error reports to Delino.

## Change Policy

- Update this index and the owning contract together when paths, component IDs, service IDs or the application identifier change.
- Update both domain contracts together when the relay API or the event format changes.
- Update the [authentication contract](repository-auth-contract.md) when the relay credentials change.
- Update the root `AGENTS.md` only under the [instruction-update policy](README.md#instruction-update-policy).
- Record implementation status, validation results and unresolved limits in pull requests, Linear issues and CI logs.

## References

- [repository-defaults.md](repository-defaults.md)
- [repository-license-contract.md](repository-license-contract.md)
- [repository-auth-contract.md](repository-auth-contract.md)
- [repository-environment-contract.md](repository-environment-contract.md)
- [repository-localization-contract.md](repository-localization-contract.md)
