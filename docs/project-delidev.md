# Project: delidev

## Goal

Provide DeliDev as one native app and an all-in-one platform for developers, on desktop (Linux, macOS and Windows) and mobile (Android and iOS) devices. Desktop builds render the app with the same Chromium version on every operating system, so that web content behaves the same everywhere and the app can use Chromium features such as the DevTools Protocol, the process sandbox and command-line switches. Mobile builds share the same frontend and Rust core.

DeliDev is a collection of tools for developers. Each tool is one feature of the app, and no tool is the app itself. The [app foundation contract](apps-delidev-foundation.md#app-shell-and-tools) owns the parts that all tools share.

| Tool ID   | Name    | Purpose                                                                                                                                                | Status         |
| --------- | ------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ | -------------- |
| `anydash` | AnyDash | The [service connections](#service-connections) let people check and manage the cloud services that have no official mobile app or only a limited one. | In development |

## Project ID

`delidev`

## Domain Ownership Map

- `apps/delidev/`: workspace package `@apps/delidev`, the Rsbuild React frontend and the Tauri CLI scripts.
- `apps/delidev/src-tauri/`: Rust crate `delidev` (library `delidev_lib`), the Tauri app shell. It is a member of the root Cargo workspace.
- `oss/delidev/`: the push relay in Go, with its command, and the functions that forward Firebase alerts. Anyone can host the relay. `relay/` is the package that a server imports, `cmd/delidev-relay/` is the command, `firebase/` is the workspace package `@delino/delidev-firebase` and `packaging/` owns the distribution files and release instructions.
- `protos/delino/delidev/`: the `delino.delidev.v1` schema of the push relay, its committed Go bindings and the TypeScript workspace package `@delino/delidev-protos`.
- `servers/delidev-api/`: workspace package `@servers/delidev-api`, the server that Delino hosts. It runs the relay from `oss/delidev/` and owns every feature that only the hosted service has.

Create each planned path in the change that starts its implementation.

The project has two deployables: the native app, with one bundle per target platform, and the hosted server. Neither is released yet. The Rust crate lives inside the app path because the Tauri CLI requires the `src-tauri` layout next to the frontend; it is not a shared crate under `crates/`. The project has no `cmds`, `crates` or `packages` paths.

## Domain Contract Documents

- [App foundation](apps-delidev-foundation.md)
- [AnyDash and its service connections](apps-delidev-services-contract.md)
- [Push relay and hosted server](servers-delidev-relay-contract.md)

## Cross-Domain Invariants

The hosted `delidev-api` runs on [Fly Machines](repository-workflow-contract.md#fly-machines) in Ashburn. This exception to the shared VPS default isolates its deployment from the OwnSand relay.

- Component IDs:

| Component ID       | Path                      | Purpose                                          |
| ------------------ | ------------------------- | ------------------------------------------------ |
| `delidev-frontend` | `apps/delidev/`           | Web frontend that the webview loads.             |
| `delidev-shell`    | `apps/delidev/src-tauri/` | Tauri app shell, commands and runtime selection. |
| `delidev-relay`    | `oss/delidev/`            | Push relay that anyone can host.                 |
| `delidev-api`      | `servers/delidev-api/`    | Server that Delino hosts. It runs the relay.     |

- Webview runtime per target, as the stable `WebviewRuntime` values that the `app_info` command returns:

| Target family | Operating systems     | `WebviewRuntime` | Runtime crate       |
| ------------- | --------------------- | ---------------- | ------------------- |
| `desktop`     | Linux, macOS, Windows | `cef`            | `tauri-runtime-cef` |
| `mobile`      | Android, iOS          | `wry`            | `tauri-runtime-wry` |

The Chromium Embedded Framework (CEF) has no Android or iOS port, so mobile targets use the system webview. Target-specific Cargo dependencies select the runtime crate; `tauri-build` and the Tauri CLI detect CEF from the same manifest per target.

- The app uses Tauri 3, which is in alpha. CEF support exists only in Tauri 3. Tauri crates and npm packages are pinned to exact alpha versions because alpha releases can break APIs.
- Bundle identifier: `io.delino.delidev`. Product name: `DeliDev`.
- Desktop bundles contain the [`byoa`](project-byoa.md) command as a [sidecar](apps-delidev-foundation.md#byoa-sidecar), so that the app can run the coding agents of the user.
- Business flows with Delino services use Connect RPC, not Tauri-specific bindings. Tauri commands are limited to native capabilities of the device and the app shell, and to the [service connections](#service-connections), because the frontend never receives their credentials.
- Authentication and account management follow the [authentication contract](repository-auth-contract.md). Billing follows the [billing contract](repository-billing-contract.md). The scaffold has no sign-in or billing flow yet.
- Sign-in is optional. A person can use the app without a Delino account. Some features need sign-in and others do not, and the contract of each feature states which rule applies. The app asks for sign-in only when the user opens a feature that needs it. Features that need sign-in use Logto. The service connections do not need sign-in; see the [identity exception](#identity-exception).
- DeliDev has no advertisements. It has no paid plan now, but Delino plans to add paid features later. The paid features are not selected yet. Before that change, record the paid features here, use Logto for the accounts that buy them and use Delino Accounts for billing under the [billing contract](repository-billing-contract.md).
- Product analytics and error reports cover the whole app. The app asks for each one separately at its first start and sends only what the user selects. The [app foundation contract](apps-delidev-foundation.md#product-analytics-and-error-reports) owns the rules.
- Deviation from repository defaults: the frontend uses Rsbuild instead of Rspress because it is an application. It is not a static site and does not deploy to Cloudflare Pages; it ships inside the native bundles.
- Changesets ignores `@apps/delidev` until its [release setup](repository-workflow-contract.md#delidev-releases) is complete. `package.json`, `src-tauri/Cargo.toml`, `src-tauri/tauri.conf.json`, the iOS host project and the root `Cargo.lock` always have the same version; see [native app versions](repository-workflow-contract.md#native-app-versions).
- The first release covers iOS and every desktop platform. Android follows when the Google Play developer account is ready. The [app foundation contract](apps-delidev-foundation.md#release-and-distribution) records the decisions for the channels, signing, notarization, automatic updates, the committed mobile projects and the DevTools policy, and lists the decisions that are still open and the setup before the first release. The [security rules](apps-delidev-foundation.md#security) own the content security policy. Record each open decision there before the implementation that depends on it.

### Service connections

- The service connections are the feature of the tool AnyDash. AnyDash is a client with its own screens for each service. It does not show the website of a service in a webview.
- Service IDs, used in stored connections and relay events: `sentry`, `glitchtip`, `grafana`, `cloudflare`, `posthog`, `search_console`, `supabase` and `firebase`.
- The app reads and manages each service directly, not through the relay. Service credentials never reach the relay or another Delino server. The feature needs no Delino account and keeps the same setup on every device of a user.
- The relay is a required part of the feature: it starts every notification, on every platform and for every service ID.
- The app and the relay use Apache-2.0 and must build without `servers/`. The hosted server uses FSL-1.1-ALv2 under the [license contract](repository-license-contract.md) and imports the relay from `oss/delidev/`.
- The self-hosted relay is free. Do not put billing code in `oss/delidev/`.
- Deviations from repository defaults: the function that forwards Firebase alerts uses TypeScript, because Cloud Functions for Firebase does not support Go. Requests to a third-party service use the API of that service, and the relay accepts webhooks over plain HTTP because the sending service defines their format.

### Identity exception

The service connections work without a Delino account and do not use Logto. A user signs in to a third-party service only to use that service. The relay accepts these credentials, which the [authentication contract](repository-auth-contract.md#documented-exceptions) lists:

- A device credential manages the registration, the event stream and the endpoint subscriptions of one installation.
- An endpoint secret can only submit an event to the installations that subscribe to that endpoint.
- A subscription secret can only subscribe an installation to one endpoint.

No credential in this list identifies a person or gives access to a Delino account or another hosted service. The relay stores only hashes of these credentials, limits request rates and supports revocation.

## Change Policy

- Update [apps-delidev-foundation.md](apps-delidev-foundation.md) and this index together when paths, component IDs, the runtime per target or the bundle identifier change.
- Update this index, the [app foundation contract](apps-delidev-foundation.md) and the owning contract together when a tool is added, renamed or removed.
- Update this index and the owning contract together when service IDs change.
- Update the [service connections contract](apps-delidev-services-contract.md) and the [relay contract](servers-delidev-relay-contract.md) together when the relay API or the event format changes.
- Update the [authentication contract](repository-auth-contract.md) when the relay credentials change.
- Update the [workflow contract](repository-workflow-contract.md) when the Rust validation, Linux build packages or the Tauri toolchain change.
- Update the [documentation catalog](README.md) when contracts are added, renamed or removed.
- Update the root `AGENTS.md` only when development procedures, directory ownership or development rules change; follow the [instruction-update policy](README.md#instruction-update-policy).
- Record implementation status, validation results and unresolved limits in pull requests, Linear issues and CI logs/artifacts.

## References

- [project-byoa.md](project-byoa.md)
- [repository-defaults.md](repository-defaults.md)
- [repository-workflow-contract.md](repository-workflow-contract.md)
- [repository-environment-contract.md](repository-environment-contract.md)
- [repository-auth-contract.md](repository-auth-contract.md)
- [repository-billing-contract.md](repository-billing-contract.md)
- [repository-license-contract.md](repository-license-contract.md)
- [repository-localization-contract.md](repository-localization-contract.md)
- [project-template.md](project-template.md)
- [Tauri CEF runtime](https://v3.tauri.app/develop/cef/)
