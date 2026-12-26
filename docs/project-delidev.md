# Project: delidev

## Goal

DeliDev is the native desktop and mobile client for [SandCrew](project-sandcrew.md), [SandRun](project-sandrun.md) and [OwnSand](project-ownsand.md). People can start and continue coding agent sessions, answer permission requests, check queued work and control sandboxes. Sessions is the first screen. The [app foundation](apps-delidev-foundation.md#sand-workspace) specifies the screens, sign-in and data transport.

Desktop builds use the same Chromium version on Linux, macOS and Windows. Android and iOS share the frontend and Rust core with desktop.

## Project ID

`delidev`

## Domain Ownership Map

- `apps/delidev/`: workspace package `@apps/delidev`, the Rsbuild React frontend and the Tauri CLI scripts.
- `apps/delidev/src-tauri/`: Rust crate `delidev` (library `delidev_lib`), the Tauri app shell. It is a member of the root Cargo workspace.
- `oss-servers/delidev/`: the push relay in Go, with its command, and the functions that forward Firebase alerts. Anyone can host the relay. `relay/` is the package that a server imports, `cmd/delidev-relay/` is the command, `firebase/` is the workspace package `@delino/delidev-firebase` and `packaging/` owns the distribution files and release instructions.
- `protos/delino/delidev/`: the `delino.delidev.v1` schema of the push relay, its committed Go bindings and the TypeScript workspace package `@delino/delidev-protos`.
- `servers/delidev-api/`: workspace package `@servers/delidev-api`, the server that Delino hosts. It runs the relay from `oss-servers/delidev/` and owns every feature that only the hosted service has.

Create each planned path in the change that starts its implementation.

The project has two deployables: the native app, with one bundle per target platform, and the hosted server. Neither is released yet. The Rust crate lives inside the app path because the Tauri CLI requires the `src-tauri` layout next to the frontend; it is not a shared crate under `crates/`. The project has no `cmds`, `crates` or `packages` paths.

## Domain Contract Documents

- [App foundation](apps-delidev-foundation.md)
- [Push relay and hosted server](servers-delidev-relay-contract.md)

## Cross-Domain Invariants

The hosted `delidev-api` runs on [Fly Machines](repository-workflow-contract.md#fly-machines) in Ashburn. This exception to the shared VPS default isolates its deployment from the OwnSand relay.

- Component IDs:

| Component ID       | Path                      | Purpose                                          |
| ------------------ | ------------------------- | ------------------------------------------------ |
| `delidev-frontend` | `apps/delidev/`           | Web frontend that the webview loads.             |
| `delidev-shell`    | `apps/delidev/src-tauri/` | Tauri app shell, commands and runtime selection. |
| `delidev-relay`    | `oss-servers/delidev/`    | Push relay that anyone can host.                 |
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
- Business flows use the generated Connect clients of the three Sand APIs. The Rust shell supplies authenticated transport.
- Sand access needs a Delino account through Logto. Users can open settings and the links to the hosted consoles without signing in to DeliDev. The [authentication contract](repository-auth-contract.md) and [billing contract](repository-billing-contract.md) apply.
- DeliDev has no advertisements. It has no paid plan now, but Delino plans to add paid features later. The paid features are not selected yet. Before that change, record the paid features here, use Logto for the accounts that buy them and use Delino Accounts for billing under the [billing contract](repository-billing-contract.md).
- Product analytics and error reports cover the whole app. The app asks for each one separately at its first start and sends only what the user selects. The [app foundation contract](apps-delidev-foundation.md#product-analytics-and-error-reports) owns the rules.
- Deviation from repository defaults: the frontend uses Rsbuild instead of Rspress because it is an application. It is not a static site and does not deploy to Cloudflare Pages; it ships inside the native bundles.
- The app uses Changesets. `package.json`, `src-tauri/Cargo.toml`, `src-tauri/tauri.conf.json`, the iOS host project and the root `Cargo.lock` always have the same version; see [native app versions](repository-workflow-contract.md#native-app-versions).
- The first release covers iOS and every desktop platform. Android follows when the Google Play developer account is ready. The [app foundation contract](apps-delidev-foundation.md#release-and-distribution) records the decisions for the channels, signing, notarization, automatic updates, the committed mobile projects and the DevTools policy, and lists the decisions that are still open and the setup before the first release. The [security rules](apps-delidev-foundation.md#security) own the content security policy. Record each open decision there before the implementation that depends on it.

### Legacy relay

The app has no relay client. The [relay contract](servers-delidev-relay-contract.md) covers the standalone relay until retirement.

### Identity exception

The legacy relay accepts these credentials, which the [authentication contract](repository-auth-contract.md#documented-exceptions) lists:

- A device credential manages the registration, the event stream and the endpoint subscriptions of one installation.
- An endpoint secret can only submit an event to the installations that subscribe to that endpoint.
- A subscription secret can only subscribe an installation to one endpoint.

No credential in this list identifies a person or gives access to a Delino account or another hosted service. The relay stores only hashes of these credentials, limits request rates and supports revocation.

## Change Policy

- Update [apps-delidev-foundation.md](apps-delidev-foundation.md) and this index together when paths, component IDs, the runtime per target or the bundle identifier change.
- Keep the app contract and this index consistent when the supported Sand services change.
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
