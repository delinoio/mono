# Project: delidev

## Goal

DeliDev is the native desktop and mobile client for the Delino platform: [SandCrew](project-sandcrew.md), [SandRun](project-sandrun.md), [OwnSand](project-ownsand.md), [SandFlow](project-sandflow.md), [Delino Gateway Cloud](project-delino-gateway-cloud.md) and [Delino Accounts](project-accounts.md), together with local [BYOA](project-byoa.md) coding agents on desktop. People can manage organizations, run cloud and local coding agent sessions, answer permission and workflow approval requests, operate compute runners and sandboxes, manage AI Gateway routing and keys, and inspect account and shared billing state without leaving DeliDev for Delino Console. Sessions is the first screen. The [app foundation](apps-delidev-foundation.md#sand-workspace) specifies the screens, sign-in and data transport.

Desktop builds use the same Chromium version on Linux, macOS and Windows. Android and iOS share the frontend and Rust core with desktop.

## Project ID

`delidev`

## Domain Ownership Map

- `apps/delidev/`: workspace package `@apps/delidev`, the Rsbuild React frontend and the Tauri CLI scripts.
- `apps/delidev/src-tauri/`: Rust crate `delidev` (library `delidev_lib`), the Tauri app shell. It is a member of the root Cargo workspace.

DeliDev ships one native bundle per target platform. The Rust crate lives inside the app path because the Tauri CLI requires the `src-tauri` layout next to the frontend; it is not a shared crate under `crates/`. The project has no `cmds`, `crates` or `packages` paths.

## Domain Contract Documents

- [App foundation](apps-delidev-foundation.md)

## Cross-Domain Invariants

- Component IDs:

| Component ID       | Path                      | Purpose                                          |
| ------------------ | ------------------------- | ------------------------------------------------ |
| `delidev-frontend` | `apps/delidev/`           | Web frontend that the webview loads.             |
| `delidev-shell`    | `apps/delidev/src-tauri/` | Tauri app shell, commands and runtime selection. |

- Webview runtime per target, as the stable `WebviewRuntime` values that the `app_info` command returns:

| Target family | Operating systems     | `WebviewRuntime` | Runtime crate       |
| ------------- | --------------------- | ---------------- | ------------------- |
| `desktop`     | Linux, macOS, Windows | `cef`            | `tauri-runtime-cef` |
| `mobile`      | Android, iOS          | `wry`            | `tauri-runtime-wry` |

The Chromium Embedded Framework (CEF) has no Android or iOS port, so mobile targets use the system webview. Target-specific Cargo dependencies select the runtime crate; `tauri-build` and the Tauri CLI detect CEF from the same manifest per target.

- The app uses Tauri 3, which is in alpha. CEF support exists only in Tauri 3. Tauri crates and npm packages are pinned to exact alpha versions because alpha releases can break APIs.
- Bundle identifier: `io.delino.delidev`. Product name: `DeliDev`.
- Desktop bundles contain the [`byoa`](project-byoa.md) command as a [sidecar](apps-delidev-foundation.md#byoa-sidecar), so that the app can run the coding agents of the user.
- Business flows use the generated Connect clients of Delino Accounts, SandCrew, SandRun, OwnSand, SandFlow and Gateway. The Rust shell supplies authenticated transport.
- Cloud access needs a Delino account through Logto. External third-party web flows (Logto sign-in, Polar/Stripe billing checkout and invoice PDFs, GitHub App installation, and vendor OAuth logins) open in the system browser. Users can open settings and (on desktop) local BYOA agent setup without signing in to DeliDev. The [authentication contract](repository-auth-contract.md) and [billing contract](repository-billing-contract.md) apply.
- DeliDev has no advertisements. It has no paid plan now, but Delino plans to add paid features later. The paid features are not selected yet. Before that change, record the paid features here, use Logto for the accounts that buy them and use Delino Accounts for billing under the [billing contract](repository-billing-contract.md).
- Product analytics and error reports cover the whole app. The app asks for each one separately at its first start and sends only what the user selects. The [app foundation contract](apps-delidev-foundation.md#product-analytics-and-error-reports) owns the rules.
- Deviation from repository defaults: the frontend uses Rsbuild instead of Rspress because it is an application. It is not a static site and does not deploy to Cloudflare Pages; it ships inside the native bundles.
- The app uses Changesets. `package.json`, `src-tauri/Cargo.toml`, `src-tauri/tauri.conf.json`, the iOS host project and the root `Cargo.lock` always have the same version; see [native app versions](repository-workflow-contract.md#native-app-versions).
- The first release covers iOS and every desktop platform. Android follows when the Google Play developer account is ready. The [app foundation contract](apps-delidev-foundation.md#release-and-distribution) records the decisions for the channels, signing, notarization, automatic updates, the committed mobile projects and the DevTools policy, and lists the decisions that are still open and the setup before the first release. The [security rules](apps-delidev-foundation.md#security) own the content security policy. Record each open decision there before the implementation that depends on it.

## Change Policy

- Update [apps-delidev-foundation.md](apps-delidev-foundation.md) and this index together when paths, component IDs, the runtime per target or the bundle identifier change.
- Keep the app contract and this index consistent when the supported Sand services change.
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
