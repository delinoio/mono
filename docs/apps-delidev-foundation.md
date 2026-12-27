# apps-delidev foundation contract

## Scope

This contract owns the `delidev-frontend` and `delidev-shell` components of [`delidev`](project-delidev.md). It covers these paths.

- `apps/delidev/package.json`: workspace package `@apps/delidev` with the frontend scripts and the `tauri` CLI script.
- `apps/delidev/tauri.mjs`: the Tauri CLI entry point.
- `apps/delidev/mobile-icons.mjs`: the helper that applies the tracked DeliDev icons to the generated Android and iOS projects and makes the iOS marketing icon opaque.
- `apps/delidev/byoa-sidecar.mjs`: the build of the [`byoa` sidecar](#byoa-sidecar) and its license file.
- `apps/delidev/third-party-licenses.mjs` and `apps/delidev/license-texts/`: the generator of the [third-party license files](#third-party-licenses) and the license texts that it adds for packages without a license file.
- `apps/delidev/appimage-licenses.mjs`: the program that adds the [license file of the system libraries](#licenses-in-the-appimage) to an AppImage.
- `apps/delidev/cef-notices.mjs`: the Debian, macOS and Windows CEF notice staging hook.
- `apps/delidev/notice-destinations.mjs`: the Windows notice destinations and the check that no caller resource mapping conflicts with them.
- `apps/delidev/rsbuild.config.ts`, `apps/delidev/index.html`, `apps/delidev/src/` and `apps/delidev/public/`: the `delidev-frontend` web frontend.
- `apps/delidev/i18n/`: the frontend language registry (`locales.json`), text catalogs (`messages/<lang>.json`) and translation state (`state.json`). See [Localization](#localization).
- `apps/delidev/turbo.json`: package-local Turbo task configuration.
- `apps/delidev/src-tauri/`: the `delidev-shell` Rust crate:
  - `Cargo.toml` and `build.rs`: crate manifest and the `tauri-build` build script.
  - `tauri.conf.json`: Tauri app configuration.
  - `capabilities/`: Tauri permission capabilities.
  - `icons/`: app icons for every bundle format, generated with `pnpm --filter @apps/delidev tauri icon public/icon.svg -o src-tauri/icons`. `icons/android/` and `icons/ios/` hold the launcher and App Store artwork that the wrapper applies to the generated mobile projects. `icons/ios/AppIcon-512@2x.png` is the 1024x1024 iOS marketing icon and has no alpha channel.
  - `src/`: app shell source and unit tests.
- `apps/delidev/src-tauri/gen/schemas/`: ignored output that `tauri-build` writes on every build.
- `apps/delidev/src-tauri/entitlements/helper.plist`: the macOS entitlements of the CEF helper processes. The release workflow uses it, not the Tauri CLI.
- `apps/delidev/src-tauri/gen/android/` and `apps/delidev/src-tauri/gen/apple/`: the committed Android and iOS host projects. See [Mobile projects](#mobile-projects).

## Runtime and Language

- Frontend: Rsbuild `@rsbuild/core` 2.x with `@rsbuild/plugin-react`, React 19, TypeScript. Node.js from root `.nvmrc`.
- App shell: Rust, edition 2024, with the toolchain from root `rust-toolchain`. Minimum Rust version 1.95, from Tauri 3.
- Tauri 3 alpha, pinned to exact versions: `tauri`, `tauri-build`, `tauri-runtime-cef`, `tauri-runtime-wry`, `tauri-plugin-updater`, `@tauri-apps/cli` and `@tauri-apps/api`.
- Webview runtime per target:
  - Desktop (Linux, macOS, Windows): Chromium Embedded Framework through `tauri-runtime-cef` with its `devtools` feature.
  - Mobile (Android, iOS): system webview through `tauri-runtime-wry`.
- The `desktop` and `mobile` cfg aliases come from `tauri-build`. `src/lib.rs` selects the runtime with them and is the only place that names a runtime crate.
- Deviation from repository defaults: the frontend uses Rsbuild, not Rspress, and is bundled into the native app instead of deploying to Cloudflare Pages. See the [project index](project-delidev.md).

## Users and Operators

- DeliDev users on desktop and mobile devices.
- Maintainers who develop, build and bundle the app.

## Interfaces and Contracts

- Entry point: `delidev_lib::run()` in `src/lib.rs`. `src/main.rs` calls it on desktop. On mobile, `tauri::mobile_entry_point` exports it to the Android and iOS host projects.
- CEF helper processes: CEF starts the same executable again as its renderer, GPU, network and utility processes with a `--type=` switch. `#[tauri_runtime_cef::cef_entry_point]` on `run()` makes those processes run the CEF helper and return before logging starts or the Tauri app is built. Every desktop entry point must keep this attribute.
- Window: one window with the label `main` and the title `DeliDev`.
- Frontend origin: the CEF runtime serves the bundled frontend from `http://tauri.localhost` on every desktop platform.
- Tauri commands:

| Command    | Arguments | Result    | Purpose                                               |
| ---------- | --------- | --------- | ----------------------------------------------------- |
| `app_info` | none      | `AppInfo` | Report the app version, webview runtime and platform. |

- `AppInfo` fields, serialized in camelCase: `version` (crate version), `runtime` (`WebviewRuntime`: `cef` or `wry`), `platform` (`PlatformFamily`: `desktop` or `mobile`) and `os` (`std::env::consts::OS`). `src/app-info.ts` mirrors these enums and the command name; change both sides together.
- In a plain browser (the Rsbuild development server opened without the Tauri shell) the frontend does not call commands and shows a browser notice instead. `src/ipc.ts` is the only module that calls commands, so a test can replace the Rust shell.
- The frontend keeps its route in the URL fragment, because the webviews serve the app from different origins and without a fallback for unknown paths. The back button of Android follows the history of the webview.
- Capabilities: `capabilities/default.json` grants `core:default` to the `main` window only. `capabilities/desktop.json` grants `byoa:default` to the same window on desktop.

### Sand workspace

- DeliDev provides a unified native shell without per-screen browser console detour chrome:
  - `#/` and `#/sessions` open the Sessions cockpit (SandCrew cloud sessions and, on desktop via `#/sessions/local`, local BYOA agents without requiring cloud sign-in).
  - `#/inbox` opens the unified Action Center Inbox aggregating SandCrew sessions awaiting input or paused, SandFlow approval gates (fetching run details via `GetRun`), SandRun failed or expired requests (`FAILED`/`EXPIRED`), and organization invitation acceptance. Inbox queries are gated on the active organization's product grants and isolate SandCrew failures from the other categories.
  - `#/compute` (with legacy alias `#/runs`) opens SandRun work requests, including ended requests and attempt-checked cancellation of queued requests.
  - `#/environments` opens OwnSand devices and sandboxes, with pause and resume actions for sandboxes.
  - `#/settings` contains language, appearance theme (`System`/`Light`/`Dark`), desktop BYOA allowed folders, privacy, and app details, and works offline and signed out.
- A global organization switcher in the sidebar and in the mobile `More` drawer persists the selected organization from Delino Accounts (`OrganizationService`, falling back to SandCrew organization listing when Accounts is unavailable) in `delino.selectedOrgId` and applies it across every product workspace. Switching organizations updates or clears organization-qualified routes (leaving any session from the previous organization). `⌘K` / `Ctrl+K` opens a global command palette. Narrow viewports (`<= 760px`) hide the desktop sidebar and cockpit side panes and show a 5-tab mobile bottom bar with a `More` drawer.
- Sessions shows only the caller's sessions. Append `/new` (or `/{orgId}/new`) to start Claude Code or OpenAI Codex on a selectable runner profile that the organization allows, with `AUTO_APPROVE` or `ASK` permission mode. When no selectable runner profile is available, the recovery action opens SandRun via `sand_console` until native Compute profile management is available. Append a session ID to open the 3-pane cockpit with messages, tool titles, file changes, permission choices, and a collapsible context inspector showing session details, changed files, and the caller's available organization session secrets. Users can send messages, stop a running turn, resume a paused session, delete a session, and answer open requests. Stop remains available while a turn waits for permission. The latest recognized agent activity distinguishes a suspended turn from an idle session. The client reads transcript pages in sequence and polls for updates while the chat is open. Retries in the same form reuse a UUID v7 for the same pending action.
- The frontend uses the generated TypeScript bindings of Accounts, SandCrew, SandRun, OwnSand, SandFlow and Gateway, Connect Query and React Query. `sand_rpc` transports unary Connect JSON messages with an optional `organizationId` UUID that Rust forwards as the `Delino-Organization-Id` header for shared-directory services. Rust maps each permitted procedure to a fixed HTTPS API origin, adds the bearer token, rejects redirects and limits a response to 8 MiB. An IPC caller cannot supply a server URL. `sand_open_external` opens verified HTTPS URLs on allowlisted third-party hosts (Polar/Stripe checkout and invoices, GitHub App installation, and Delino Accounts) in the system browser. On Android the HTTP client uses bundled Mozilla roots until the host supports the system verifier.

### Sign-in

DeliDev uses the `DeliDev Native` [Logto native application with device flow](https://docs.logto.io/quick-starts/device-flow) in the self-hosted [Logto console](https://logto.delino.io). Set the public build variables `DELIDEV_LOGTO_ENDPOINT` (tenant HTTPS origin, `https://auth.delino.io` for Delino) and `DELIDEV_LOGTO_APP_ID` (native application ID). The native build workflow reads the shared `LOGTO_ENDPOINT` repository variable and the native `DELIDEV_LOGTO_APP_ID`. A build without a registration explains that sign-in is unavailable and, on desktop, still allows using local BYOA agents without signing in.

For iOS and Android, the Tauri wrapper passes these two settings to Xcode and Gradle as `TAURI_DELIDEV_LOGTO_ENDPOINT` and `TAURI_DELIDEV_LOGTO_APP_ID`. The pinned CLI filters out the original names. The Rust shell reads the pair at compile time, so changing either setting requires a new build.

- `sand_status` returns the configuration state and an opaque local session ID. `sand_sign_in` sends the user code to the UI and opens the tenant verification URL in the system browser. It polls for authorization with the device code. Only one attempt can finish.
- If the app loses its connection while the user is in the browser, the next poll uses the same device code. A timeout doubles the interval. Cancellation, denial and expiration end the attempt.
- Request `openid`, `offline_access` and the scopes `accounts:organizations`, `accounts:billing`, `sandcrew:use`, `sandrun:use`, `ownsand:use`, `sandflow:use` and `gateway:manage` for `https://accounts.api.delino.io`, `https://sandcrew.api.delino.io`, `https://sandrun.api.delino.io`, `https://ownsand.api.delino.io`, `https://sandflow.api.delino.io` and `https://gateway.api.delino.io` respectively. Serialize refreshes across resources and use the latest refresh token. Keep credentials in Rust process memory only.
- `sand_sign_out` cancels a pending attempt and ends the local session. A rejected grant or API authentication failure also ends the session. Discard the workspace cache when the session changes. Browser sessions remain separate. After the app exits the user must sign in again.

### BYOA sidecar

Desktop bundles contain the [`byoa` command](cmds-byoa-foundation.md) as a Tauri sidecar with the name `delidev-byoa`, and the shell registers [`tauri-plugin-byoa`](crates-tauri-plugin-byoa-foundation.md). Users do not install `byoa`. Mobile builds have neither, because they cannot start `byoa`.

- The name is not `byoa`, because Debian and RPM packages install a sidecar in `/usr/bin`. A separate installation of `byoa` keeps its name.
- `tauri dev`, `tauri build` and `tauri bundle` build the sidecar from the checkout for the selected target, without cgo, into the ignored directory `src-tauri/binaries/`. The wrapper then passes `bundle.externalBin` and `bundle.resources` to the CLI as the first `--config` override. `tauri.conf.json` does not contain them, because `tauri-build` fails when a sidecar is missing, and plain `cargo` commands must work without Go. An app that plain `cargo` built has no sidecar.
- Supported targets are Linux, macOS and Windows on `x86_64`, `aarch64` and `i686`. Another desktop target, for example `universal-apple-darwin`, stops the wrapper.
- `src/byoa.rs` gives the plugin the path of the sidecar. The sidecar is in the directory of the app executable. The exception is a Debian or RPM package with embedded CEF: the app executable is in `/usr/share/DeliDev` and the sidecar is in `/usr/bin`. When the sidecar is missing, the plugin reports `CommandNotFound`. It never starts another `byoa` from `PATH`.
- The bundles contain the licenses of `byoa`, the Go toolchain and the linked Go modules as the resource `licenses/byoa/LICENSES.txt`. A caller `--config` that clears `bundle.resources` or replaces it with a list removes this file, so do not distribute such a bundle.
- On desktop, `byoa_dirs_read`, `byoa_dirs_add` and `byoa_dirs_remove` manage user-approved absolute local project directories persisted atomically in `byoa-dirs.json` inside the Tauri application data directory. `byoa_dirs_add` takes no path from the webview; Rust opens the native OS folder picker and persists only the directory that the user selects, returning the unchanged list if canceled. Each new BYOA connection reads the saved existing directories in `src/byoa.rs` and attaches them to the `Policy` via `allow_directory`. `byoa_open_login_url` validates HTTPS login URLs without embedded credentials and opens them in the system browser for local-agent sign-in.

### Third-party licenses

The license generator also accepts an explicit app directory, crate and product name for [Lino Desktop](apps-lino-desktop.md). It selects the linked crates and writes notices separately for each app.

Every bundle contains the license texts of the code that the app consists of. The build generates these files as resources, next to the licenses of the [`byoa` sidecar](#byoa-sidecar):

| Resource                              | Content                                                                                                                                    |
| ------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| `licenses/rust/LICENSES.txt`          | The crates that the app links for the target. `tauri android build` lists the crates of all four Android targets.                          |
| `licenses/rust/STANDARD-LIBRARY.html` | The license file of the Rust standard library from the toolchain, without changes.                                                         |
| `licenses/npm/LICENSES.txt`           | The npm packages whose files the production build of the frontend read. The list also contains packages of which no code is in the output. |

- `tauri build`, `tauri bundle`, `tauri android build` and `tauri ios build` generate the Rust files in the ignored directory `src-tauri/licenses/` and pass `bundle.resources` to the CLI as the first `--config` override. `tauri dev` does not. The frontend build writes `dist/third-party-licenses.txt`. The iOS build runs the frontend build twice, because the pinned CLI copies the resources before `beforeBuildCommand`.
- The crate list comes from `cargo tree` with the lockfile. It leaves out the packages of this repository. It also leaves out build dependencies and procedural macros, because they run only on the build machine.
- Each entry has the name, version, declared license, authors, repository and license texts of a package. A file contains each different text once.
- An entry of an MPL-2.0 crate has the address of its source code on crates.io, as section 3.2 of the license requires. The build fails when an MPL-2.0 package does not come from crates.io, because then the generator does not know the address of its source code. The repository patches no crate.
- An npm package that `patches/` changes is marked as modified.
- When a package has no license file, the build uses the license file of its repository from `license-texts/`, if a maintainer reviewed the package, or else the standard text of Apache-2.0 or MPL-2.0, if the package offers that license. The entry names the source of the text. In all other cases, the build fails. To fix it, copy the license file of the repository to `license-texts/` without changes and add it to `upstreamTexts`. Never write a copyright notice yourself.
- For `@bufbuild/protobuf`, include both the Apache license of the repository and the BSD notice from the header of `packages/protobuf/src/wire/varint.ts`.
- A caller `--config` that clears `bundle.resources` or replaces it with a list removes these files, so do not distribute such a bundle.
- Each `delidev-*` CI job checks that its bundle contains the files. The Linux job checks the AppImage and the Debian package.
- The files do not contain the Java and Kotlin libraries of the Android host project. Add these libraries before the first Google Play release.

#### Licenses in the AppImage

The [AppImage script](#build-and-test) copies system libraries, for example GTK, GLib and Pango, and data files of the build host into the AppImage. It adds no license files for them. The resource `licenses/appimage/LICENSES.txt` lists every Debian or Ubuntu package that owns a copied file, with its version, its copyright file, the common license texts that this file names and the address of the exact source package.

- The wrapper sets `APPIMAGETOOL` to `appimage-licenses.mjs`. The script starts this program after it copied all files and before it makes the image. The program writes the license file and then calls the script again with `--make-appimage`, which downloads and runs the real `appimagetool`.
- `dpkg-query` gives the owner of each file. Build the AppImage on Debian or Ubuntu. The build fails when a library or program has no owner, or when a package has no copyright file.
- The source addresses point to Launchpad for Ubuntu and to `snapshot.debian.org` for Debian, because the archives remove old versions. They are correct only for packages of the distribution. Do not install libraries from another package archive on the build host.
- The list also contains the tools that the script adds: its hooks, `sharun`, `dash`, `cross-libc-dlopen` and the runtime of the image with DwarFS and `libfuse`. A maintainer reviewed them for one version of the script. The build fails when the bundler downloads a different script, and `bundle.useLocalToolsDir` is not supported. When a Tauri update changes the script, review its downloads and update `tools`, `toolFiles`, `scriptCommit` and `scriptHash`.
- The script copies the complete `hicolor` icon theme of the build host, with the icons of unrelated programs. The program keeps only the `index.theme` file, which GTK needs.
- The list does not contain the smaller libraries that are compiled into `sharun` and the runtime of the image, except `libfuse`.

### Product analytics and error reports

Product analytics and error reports use the [repository defaults](repository-defaults.md#default-technology-choices): PostHog Cloud for analytics and GlitchTip for error reports. `src-tauri/src/telemetry.rs` sends both.

- When the app starts for the first time after installation, it asks the user about both. The screen has one checkbox for product analytics and one for error reports. The two choices are independent, and both checkboxes start cleared.
- The app sends no analytics events and no error reports before the user answers. After the answer, it sends only what the user selected. The user can use the app without selecting either.
- The user can change each choice later in the app settings, with or without a Delino account. After the user turns one off, the app stops sending it. The app keeps the choices on the device.
- Analytics events and error reports never contain credentials, tokens, endpoint URLs, server URLs or workspace data.
- The build receives the destinations in the environment variables `DELIDEV_POSTHOG_PROJECT_TOKEN`, `DELIDEV_POSTHOG_HOST` (optional, the default is `https://us.i.posthog.com`) and `DELIDEV_SENTRY_DSN`. These values are public. A build without one sends nothing to that destination, but still asks the user. The repository records no value.

| Command            | Arguments                                  | Result            | Purpose                                               |
| ------------------ | ------------------------------------------ | ----------------- | ----------------------------------------------------- |
| `telemetry_read`   | none                                       | `TelemetryStatus` | Read the choices                                      |
| `telemetry_update` | `changes`: `{ analytics?, errorReports? }` | `TelemetryStatus` | Change the choices                                    |
| `telemetry_record` | `event`: `{ name }`                        | none              | Send an analytics event when the user allows it       |
| `telemetry_report` | `error`: `{ name, frames }`                | none              | Send a defect of the frontend when the user allows it |

- `TelemetryStatus`: `answered`, `analytics` and `errorReports`. The app asks again when it cannot read the stored answer. When it cannot store the answer, it shows the failure, continues without sending anything and asks again at the next start. A choice applies to every app process of the device, which reads the stored choices before it sends something. A choice to stop applies to the current process also when the app cannot store it.
- The only analytics event is `app-started`. It contains the app version, operating system, platform and a random installation ID. It asks PostHog to create no person profile and to derive no place from the IP address. The installation ID exists only while the user allows analytics.
- An error report contains the class of the error, the stack frames (file name, function, line and column), the app version, the operating system and the platform. It never contains the message, because a message can contain data of a service. A panic of the Rust code sends the place in the source instead of frames. The Rust shell rejects a report with other text.
- One process sends each defect one time and at most 10 reports. A failed delivery is not repeated, and nothing is stored for later.
- The app sends the reports with its own HTTP client, not with the Sentry SDK. This is a deviation from the repository defaults: the SDK collects more data by default, and it has an HTTP client of its own without the certificate, proxy and redirect rules of the app.

### Localization

The frontend follows the React app rules of the [localization contract](repository-localization-contract.md#react-apps). `src/i18n.ts` binds the `delino-i18n` runtime to `i18n/messages/en.json`; `src/index.tsx` loads the selected language before the first render. The webview's browser languages, which follow the system language, select the initial language. The language menu is in the settings, which the app opens without a connection and also when the vault is not usable. When the catalog of the latest selection fails to load, the active language and the stored preference stay, and the menu shows a localized error. The menu stays usable for another attempt, a new selection clears the error, and the failure of a superseded selection shows nothing. The Rust shell has no user-visible text.

## Storage

The app stores the selected language tag (`delino.language`), appearance theme preference (`delino.theme`, applied on startup), and selected organization ID (`delino.selectedOrgId`) in the webview's `localStorage`, and the choices for analytics and error reports in `telemetry.json` in the Tauri application data directory. The app leaves files of previous versions untouched. CEF keeps its Chromium profile (cookies, cache and persisted permission decisions) in the runtime's default cache directory under the user cache directory. The desktop app keeps a downloaded update in `updates/` in its cache directory until it is installed. The CEF binary distribution is cached per machine outside the repository: `~/.cache/tauri-cef` on Linux, `~/Library/Caches/tauri-cef` on macOS and `%LOCALAPPDATA%\tauri-cef` on Windows, or `CEF_PATH` when it is set. App icons are below the Git LFS threshold of 512 KiB.

## Security

- The content security policy (`app.security.csp` in `tauri.conf.json`) allows scripts, styles and other content only from the app itself. Requests can go only to the app and to the Tauri IPC transport (`ipc:` and `http://ipc.localhost`). Images can also use `data:` URLs. The policy blocks inline scripts, inline styles, `eval`, frames, plugins and forms. `index.html` declares an empty style nonce, so that the UI SDK of `delino-ui` uses constructed style sheets, which the policy allows, instead of `<style>` elements. Tauri adds the hashes and nonces of the bundled content.
- When a feature needs another origin, for example a Delino service, add only that origin to the directive that needs it. Check a policy change in the CEF runtime and in the system webviews of Android and iOS, because they use different origins for the app and for the IPC transport.
- CEF sandboxing uses the runtime default `SandboxPolicy::Auto`. macOS always sandboxes. Linux sandboxes with unprivileged user namespaces or the setuid `chrome-sandbox` helper that Debian and RPM packages install; AppImages depend on user namespaces. Windows currently runs unsandboxed with every policy.
- On a Linux host that allows neither (for example a container without user namespaces, or Ubuntu 23.10 and later where AppArmor restricts unprivileged user namespaces for unbundled binaries), Chromium stops at startup with `No usable sandbox!`. `SandboxPolicy::Auto` turns the sandbox off only for an AppImage on such a system. For local diagnosis only, a debug build accepts `--no-sandbox` on its command line; do not ship a build that turns the sandbox off.
- The `main` window has the permission `byoa:default`, so it must not load remote content. See the [plugin contract](crates-tauri-plugin-byoa-foundation.md#security).
- DevTools open with F12 or Ctrl+Shift+I. Release builds include DevTools because the crate enables the `devtools` feature of `tauri-runtime-cef`. Recorded decision: release builds keep DevTools available to users.
- Do not commit signing certificates, provisioning profiles, keystores or store credentials.

## Logging

- `src/logging.rs` installs a `tracing` subscriber that writes structured events to stderr.
- Windows file log: a release build starts from File Explorer without a standard error handle, and Rust discards stderr writes then. On Windows, the subscriber therefore also writes the same events to `delidev.log` in the Tauri application log directory, `%LOCALAPPDATA%\io.delino.delidev\logs` (the identifier is the `identifier` of `tauri.conf.json`). The file uses the `DELIDEV_LOG` filter, never contains ANSI escapes, and is opened in append mode. Each event is written under one lock for all of its bytes, so events that threads of one process emit at the same time stay intact records, also when a file write accepts only part of an event. The lock does not cover appends from another DeliDev process. To retrieve it, open that directory from File Explorer or the Run dialog (`%LOCALAPPDATA%\io.delino.delidev\logs`) and attach `delidev.log` to a support request. Other platforms have no file sink.
- Retention: when `delidev.log` is at least 1 MiB at start, it becomes `delidev.log.1`, the previous `.1` becomes `.2`, and the previous `.2` is deleted, so at most three log files remain. Only the start checks the size: an active file written past 1 MiB during one run keeps growing until the next start, so a retained file can exceed 1 MiB and the three files have no total size bound. Concurrent starts coordinate through an exclusive lock on `delidev.log.lock` in the log directory: the size check, the rotation and the creation of the active file run under that lock, so a second start waits and then finds the fresh `delidev.log` instead of rotating again. The lock file is not a rotation generation and rotation never moves it. The operating system releases the lock when the starting process exits. A start rotates only when no other DeliDev process has an active file sink: every running sink holds a shared lock on `delidev.log.sink` in the log directory, and a start rotates only when it takes the exclusive lock on that file without waiting. A relaunch while another process still logs therefore appends to `delidev.log` and leaves `delidev.log.1` and `delidev.log.2` unchanged, because renaming the file would redirect the running process into `delidev.log.1` (Rust opens files with `FILE_SHARE_DELETE` on Windows). The first start after every sink closed rotates a file of at least 1 MiB once. As a consequence, a file can keep growing past 1 MiB while any process keeps its sink open. The sink lock file is not a rotation generation and rotation never moves it, and the operating system releases the shared lock when the process exits. When a lock cannot be taken, the file sink falls back to stderr only, as for any other log file failure.
- When the log directory or file cannot be created or opened, the app still starts with stderr only and prints the failure to stderr when stderr exists. This print is best effort: when stderr cannot be written, the app ignores the error and continues to start.
- The subscriber drops the events of the network crates, because they can contain request URLs. `DELIDEV_LOG` cannot turn them on.
- `DELIDEV_LOG` holds `tracing` filter directives. The default is `info`, which is also used when the value is empty or not valid.
- ANSI color is on by default. A non-empty `NO_COLOR` turns it off.
- `run()` logs one `starting delidev` event with the version, runtime, platform and operating system.
- iOS debug builds: the `tauri::mobile_entry_point` expansion calls `tauri::log_stdout()` before the app entry point, which redirects stdout and stderr into pipes. Tauri's Swift logger forwards each captured chunk to Apple unified logging with an `[stderr]` prefix, so the `tracing` output of `logging::init` reaches unified logging. The Swift logger is enabled only in debug builds.
- iOS release builds: Tauri still installs the redirector, but its Swift logger is off by default, so the process stderr is not visible. Release builds emit nothing to unified logging by default.
- Android does not show the process stderr. A platform log sink for Android is not part of the scaffold.
- The native log visibility on iOS and Android has not been verified on a device or simulator. These statements come from the pinned Tauri sources.
- Logs must not contain access tokens, ID tokens or payment details.

## Build and Test

Prerequisites:

- The [Tauri prerequisites](https://v3.tauri.app/start/prerequisites/) of the host operating system.
- Linux: `pkg-config` and `libgtk-4-dev`. Tauri and `tauri-runtime-cef` use GTK 4 with CEF; the app does not need `libgtk-3-dev` or `libwebkit2gtk-4.1-dev`. To run the app, the host must allow the Chromium sandbox (see [Security](#security)).
- macOS and Windows: CMake and Ninja, for the CEF C++ wrapper.
- Go, for the [`byoa` sidecar](#byoa-sidecar) of `tauri dev`, `tauri build` and `tauri bundle` on desktop. See the [Go version](repository-workflow-contract.md#installation).
- macOS 13.0 or newer to run the app. The pinned CEF runtime (`tauri-runtime-cef`, CEF 156) embeds a framework whose Mach-O minimum is macOS 13.0 on Apple Silicon and Intel, so `bundle.macOS.minimumSystemVersion` in `apps/delidev/src-tauri/tauri.conf.json` is `13.0`. Tauri otherwise defaults to `10.13`. The bundler writes the value as `LSMinimumSystemVersion` in the app's `Info.plist`, also for the app inside the disk image. When the CEF pin changes, check the `minos` of `Contents/Frameworks/Chromium Embedded Framework.framework/Chromium Embedded Framework` with `xcrun vtool -show-build` and raise the declared minimum if the framework requires a newer version.
- Optional: the [sign-in settings](#sign-in) and the [destinations](#product-analytics-and-error-reports) of analytics and error reports in the environment of the build. A build without them has no native sign-in and sends no events.
- About 1 GB of disk space for the CEF distribution, which the first build downloads.
- Android: Android SDK, NDK and the Rust Android targets. iOS: macOS with Xcode and the Rust iOS targets.

Run from the repository root:

- `pnpm install --frozen-lockfile`
- `pnpm --filter @apps/delidev dev`: frontend development server at `http://127.0.0.1:13200` without the native shell. The server fails when the port is in use.
- `pnpm --filter @apps/delidev tauri dev`: desktop app on CEF. The Tauri CLI starts `pnpm dev` and loads `http://127.0.0.1:13200`. On macOS the CLI runs the app from an `.app` bundle.
- `pnpm --filter @apps/delidev tauri build`: desktop bundles. The CLI ships `libcef`, its resources and the `en-US` locale with the app.
- `tauri build` and `tauri bundle` delegate `--help`, `-h`, `--version`, `-V` and short-flag groups of `-d`, `-v`, `-h` and `-V` that contain `-h` or `-V` (for example `-dV`) before `--`, and the same root flags before the command word, to the stock CLI without resolving bundle configuration or staging notices.
- On Linux, `pnpm --filter @apps/delidev tauri build` and `pnpm --filter @apps/delidev tauri bundle` stage the original CEF `LICENSE.txt` and `CREDITS.html` once when the effective configuration embeds CEF and selects Debian, RPM or AppImage. Debian and RPM install the files under `/usr/share/doc/delidev/cef/`. AppImage contains them at `usr/share/doc/delidev/cef/` inside the image. If the selected distribution has no unpacked `LICENSE.txt`, the hook verifies the cached archive checksum and uses `tar` to read the license. The wrapper stages the notices before running the effective Tauri `beforeBundleCommand` in its configured working directory. If staging or the custom hook fails, Tauri stops before packaging.
  - The wrapper keeps the staging directory until the CLI closes and removes it if the CLI fails to start. It returns the CLI's normal exit code. To cancel, send `SIGTERM` to the Node wrapper PID or press Ctrl-C in the foreground terminal. The wrapper forwards the signal to the CLI's process group, including active hook processes in that group. It gives the group one second to stop before sending `SIGKILL` to any processes still running. It waits for the group to stop before removing staging. When the forwarded signal cannot be delivered for a reason other than a group that no longer exists (`ESRCH`), for example `EPERM`, the wrapper does not treat the group as stopped: it still sends `SIGKILL` after one second and verifies the group. It exits with status `143` for `SIGTERM` and `130` for Ctrl-C. The wrapper checks the group through `/proc`. A `/proc` listing that shows no running member counts as a verified exit only when it is complete: the wrapper also runs the presence-only `kill(-group, 0)` probe, and when that probe still finds the group, the wrapper treats the exit as unverified if a process entry of the group cannot be read (`EACCES`, `hidepid=1`), `/proc` is mounted with a restrictive `hidepid` option (`1`, `2`, `4`, `noaccess`, `invisible` or `ptraced`), or the listing shows no member of the group at all (`hidepid=2` omits entries). An unverified result keeps the one-second `SIGKILL` and the five-second verification phase, and it does not fall back to `ps`, which reads the same entries. A listing that shows only zombie members, without such a signal, still verifies the exit, so an orphan zombie that nobody reaps does not keep the staging directory. When `/proc` is missing or unreadable, the wrapper falls back to `ps` and then to the presence-only `kill(-group, 0)` probe. Each `ps` call has a deadline of at most two seconds, and the wrapper also ends it when the `SIGKILL` or verification time limit is due. A failed or stalled probe never skips or delays the `SIGKILL` after one second. When the wrapper cannot verify that the group ended within five seconds after `SIGKILL`, it keeps the staging directory, prints its path in an error and still exits with the signal status. It does not wait for the CLI to close in that case, so a surviving CLI is left running.
- On macOS, use `pnpm --filter @apps/delidev tauri build --bundles app` to build an app or `pnpm --filter @apps/delidev tauri bundle --bundles dmg` to package an existing build. When the effective configuration embeds CEF, the app and the app inside the disk image contain the original `LICENSE.txt` and `CREDITS.html` under `Contents/Resources/cef/`. The hook uses the selected CEF distribution from `CEF_PATH` or the target's versioned cache. If the distribution has no unpacked license, the hook verifies the cached archive checksum and extracts the license. Missing or unverifiable notices stop packaging. The wrapper stages the notices before the configured bundle hook runs in its configured working directory, then keeps the staging directory until the stock CLI closes and removes it afterwards, also when the CLI fails to start. The wrapper returns the CLI's normal exit code. To cancel, send `SIGTERM` to the Node wrapper PID or press Ctrl-C in the foreground terminal. The wrapper forwards the signal to the CLI's process group, including active hook processes, gives the group one second to stop before sending `SIGKILL`, and waits for the group to stop before removing staging. A forwarded signal that fails for a reason other than `ESRCH` (for example `EPERM`) does not skip the `SIGKILL` or the verification. It exits with status `143` for `SIGTERM` and `130` for Ctrl-C. Without `/proc`, the wrapper checks the group with `ps` and then with a presence-only `kill(-group, 0)` probe. Each `ps` call has a deadline of at most two seconds, and the wrapper also ends it when the `SIGKILL` or verification time limit is due, so a stalled `ps` does not delay the `SIGKILL`. When the wrapper cannot verify that the group ended within five seconds after `SIGKILL`, it keeps the staging directory, prints its path in an error and still exits with the signal status without waiting for the CLI to close, so a surviving CLI is left running.
- On Windows, `pnpm --filter @apps/delidev tauri build` and `pnpm --filter @apps/delidev tauri bundle` (the default selection, `--bundles msi`, `--bundles nsis` or both) stage the original CEF `LICENSE.txt` and `CREDITS.html` once when the effective configuration embeds CEF and selects MSI or NSIS, also for a `--target` of a `-pc-windows-` triple. Both installers install the files as `licenses/cef/LICENSE.txt` and `licenses/cef/CREDITS.html` in the installation directory, next to `libcef.dll`, through `bundle.resources` entries that the wrapper adds as a map. The wrapper accepts three input forms of the effective `bundle.resources`. For a map, it keeps the caller's mappings and adds the two notice mappings. A caller mapping must not install content on a notice path, so each installer has exactly one mapping for each notice. The wrapper compares paths as the bundler and Windows install them: `/` and `\\` are equal, case and the trailing dots and spaces of a name are ignored, and `..` and a leading root become `_up_` and `_root_`. A mapping conflicts when it installs a notice path, a file below a notice path, or a file in place of `licenses` or `licenses/cef`; the files of a directory or glob source count. A glob source matches the files that the bundler matches: wildcards also match names that start with a dot, and `**` descends into linked directories. The wrapper stops with a diagnostic that names the notice destination before the CLI starts, and the notice hook checks again after the caller's `beforeBundleCommand`, for files that the build or that command creates. For an empty list, it adds the two notice mappings, and the empty list still clears inherited entries: the installers hold only the two notice files. For a nonempty list, it stops with a diagnostic. The hook uses the selected CEF distribution from `CEF_PATH` or `%LOCALAPPDATA%\tauri-cef\<CEF version>\cef_windows_<arch>` (`x86_64`, `aarch64` or `x86`), which must contain `libcef.dll`. If the distribution has no unpacked license, the hook verifies the cached archive checksum and reads the license with the `tar.exe` (bsdtar) of Windows. A missing `CREDITS.html`, a missing or invalid archive or an absent distribution stops packaging before an installer is emitted, and the diagnostic names the input. `build --no-bundle` skips staging, and Debian keeps `/usr/share/doc/delidev/cef/`. The Tauri CLI runs hooks as `cmd /S /C <script>` and escapes double quotes in the script, so the wrapper registers a quote-free hook, `delidev-cef-notices.cmd`, which is a batch launcher in the staging directory that the wrapper puts first in `PATH` for the CLI. The launcher runs the Node helper, and the helper then runs the caller's `beforeBundleCommand` (kept in `DELIDEV_CEF_CALLER_HOOK`) in its configured working directory. The wrapper stages below `apps/delidev/src-tauri/target/` because the pinned bundler resolves absolute resource paths against the drive of its working directory, `src-tauri`, and removes the staging directory when the CLI closes, also when the CLI fails to start. Windows has no process groups. To cancel, press Ctrl-C or Ctrl-Break in the foreground console: the wrapper then ends the CLI's process tree with `taskkill /T /F` and exits with `128` plus the signal number. It removes staging only when `taskkill` succeeds, which verifies that the tree ended. When `taskkill` fails, the wrapper keeps the staging directory, prints its path in an error and still exits with the signal status. `taskkill` fails when it cannot end a process of the tree, and also when the CLI process already exited, because it can then no longer find the descendants. A console Ctrl-C or Ctrl-Break also reaches the CLI, so a CLI that exits before `taskkill` runs leaves the staging directory in place; remove it after the processes have ended. A descendant whose parent already exited is not part of the tree that `taskkill` ends. Closing the console window is best effort, because Windows gives the wrapper only a limited time to finish this cleanup, so a CLI descendant or the staging directory can remain. A programmatic `SIGTERM` (for example `process.kill(pid, "SIGTERM")`) gives no such cleanup: Node on Windows terminates the wrapper at once without running its handlers, so the wrapper ends no process tree and removes no staging, so a CLI descendant and the `delidev-cef-*` staging directory below `apps/delidev/src-tauri/target/` can remain and must be removed by hand. Use Ctrl-C or Ctrl-Break to cancel. To check an installer, install it into an empty directory and compare the two installed notice files byte for byte with the files in the CEF distribution (`Get-FileHash`); the license comes from the verified archive when the distribution has none.
- `pnpm exec turbo run typecheck build --filter=@apps/delidev`: frontend type check and production build into `apps/delidev/dist/`.
- `pnpm --filter @apps/delidev test`: offline translation check (`delino-i18n check`), the Tauri wrapper tests, the sidecar build tests with a fake `go` and the frontend tests (Rstest) with a fake Rust shell.
- `cargo fmt --all --check`, `cargo clippy --workspace --all-targets --locked -- -D warnings` and `cargo test --workspace --locked`: Rust checks of the root workspace on the host desktop target.
- `pnpm --filter @apps/delidev tauri android init` and `pnpm --filter @apps/delidev tauri ios init`: generate the Android and iOS host projects under `src-tauri/gen/`. The pinned CLI fills a new project with the Tauri template artwork. After a successful init that created the platform's host project (`src-tauri/gen/android` or `src-tauri/gen/apple`), the wrapper copies `src-tauri/icons/android/` into `src-tauri/gen/android/app/src/main/res/` and `src-tauri/icons/ios/` into `src-tauri/gen/apple/Assets.xcassets/AppIcon.appiconset/`, and rewrites the copied iOS marketing icon without an alpha channel, which App Store validation requires. The wrapper makes no change, and writes no pending marker, for a help or version flag (`--help`, `-h`, `--version`, `-V` or a short-flag group that contains `-h` or `-V`, for example `-dV`) before the platform word (for example `--help android init`) or after `init` (for example `android init --version`; flags after `--` are forwarded to the app and do not count), and does not touch desktop icons. Each platform's init changes only its own host project. Before the stock CLI creates a missing host project, and before an explicit refresh (`DELIDEV_REFRESH_LAUNCHER_ICONS=1`) of an existing one, the wrapper writes a per-platform pending marker (`src-tauri/gen/.delidev-pending-icons-android` or `src-tauri/gen/.delidev-pending-icons-ios`, ignored by Git and outside the host directory) and removes it only after the icons are installed and verified. When init fails before that point, the marker stays. A failure before the copy leaves the earlier host artwork, which is only template artwork in a newly created host. A failed copy or a failed verification after the copy can leave a mix of DeliDev and template icons, because the wrapper copies the available tracked files before it checks that all required icons exist. The marker stays in both cases, so the next init of that platform installs the icons even though the host exists, and a retry that fails again stays retryable. A refresh that fails therefore also stays pending: after the missing input is restored, a plain init of that platform finishes the install and removes the marker. When a host project that has no marker (a completed or legacy host) already exists before init runs, the wrapper leaves its launcher icons untouched so customizations survive and prints a notice; set `DELIDEV_REFRESH_LAUNCHER_ICONS=1` for that run to install the tracked icons into the existing host, for example one generated before the wrapper installed them. After copying, the wrapper checks that the files the generated project names exist: the `ic_launcher.png` of every `mipmap-*` density and `mipmap-anydpi-v26/ic_launcher.xml` for Android's manifest-selected `@mipmap/ic_launcher`, and every `filename` listed in the iOS `AppIcon.appiconset/Contents.json`. The Tauri template already ships files with the same names, so the wrapper also requires a tracked source for each of those files: `src-tauri/icons/ios/AppIcon-512@2x.png` (the marketing icon, required even when the generated slot already holds a PNG), every other `filename` in the generated catalog under `src-tauri/icons/ios/`, and, under `src-tauri/icons/android/`, every required `ic_launcher.png` together with its `ic_launcher_foreground.png` and `ic_launcher_round.png` for each `mipmap-*` density, `mipmap-anydpi-v26/ic_launcher.xml` and the `values/ic_launcher_background.xml` color resource that the adaptive icon references. It stops with an error and a non-zero exit code when the tracked icons, the generated icon directory, any of those files in the generated project or any of their tracked sources are missing, and the error names the missing path. In a Git checkout of this repository (with `.git` in the repository root), a tracked source must also have an entry in the Git index. A required source that is only on disk does not satisfy the check: init stops in the same way and the error names the path. Init also stops when it cannot read the Git index. A source tree without Git metadata has no index, so there the file on disk satisfies the check. The pending marker stays, so the next init retries. Remove this step when the pinned CLI applies the project icons itself. Then use `pnpm --filter @apps/delidev tauri android dev`, `pnpm --filter @apps/delidev tauri android build`, `pnpm --filter @apps/delidev tauri ios dev` and `pnpm --filter @apps/delidev tauri ios build`.

After `pnpm --filter @apps/delidev tauri icon`, the wrapper rewrites the iOS marketing icon that the CLI wrote, in the single location that the CLI selects, which is `src-tauri/gen/apple/Assets.xcassets/AppIcon.appiconset/` when that directory exists and `src-tauri/icons/ios/` otherwise, without an alpha channel. The wrapper leaves the other location untouched, and a malformed file there does not fail the run. The stock `icon` command writes it with one. The wrapper makes no change when the `icon` command selects custom PNG sizes with `--png <sizes>`, `--png=<sizes>`, `-p <sizes>`, `-p=<sizes>`, an attached `-p<sizes>` or a combined short flag such as `-vp<sizes>` (options after `--` are not read), because that run does not write the marketing icon, and it makes no change when the CLI fails. Regenerate the tracked icons before you initialize the mobile projects, because the CLI writes into an existing project instead of `src-tauri/icons/ios/`.

`tauri dev` and `tauri build` for desktop compile the Rust crate with CEF. Physical Android and iOS devices load the development server through the LAN address in `TAURI_DEV_HOST`, which the Tauri CLI sets; `rsbuild.config.ts` binds to that address instead of the loopback address, and `turbo.json` passes `TAURI_DEV_HOST` to the `dev` task. Remove `apps/delidev/dist/` after validation.

The wrapper uses the explicit bundle list when present, including an empty list. Otherwise it uses the effective Tauri configuration after the platform file and ordered CLI overrides. An attached `--config=<value>` or `-c<value>` option, including inline JSON that spans several lines, counts as the same override in the same position as the separated `--config <value>` form. Embedded Debian, RPM and AppImage selections stage the CEF notices in their package-specific paths.

The published CLI builds every bundle. It declares GTK 3 for CEF packages, but CEF uses GTK 4, so `bundle.linux` in `apps/delidev/src-tauri/tauri.conf.json` adds the GTK 4 dependency to embedded and shared CEF packages: `libgtk-4-1` in Debian and `libgtk-4.so.1()(64bit)` in 64-bit RPM. The packages also keep the GTK 3 dependency of the CLI, which the app does not need. Remove the added dependencies when the pinned CLI declares GTK 4 for CEF.

The pinned bundler copies a fixed list of CEF files into each package and fails when a file is missing. The list belongs to the CEF version of the Tauri release, so update `@tauri-apps/cli` together with `tauri` and `tauri-runtime-cef`.

The pinned bundler creates an AppImage with a script from one commit of `pkgforge-dev/Anylinux-AppImages`. It downloads the script with one request and does not repeat it, so a server error fails the bundle. The `delidev-linux` job therefore bundles the AppImage in a separate `tauri bundle` command after the build. It repeats that command after an HTTP 5xx status: at most four attempts, with waits of 10, 20 and 40 seconds. It repeats no other failure and does not compile the app again. For the same error in a local build, run `pnpm --filter @apps/delidev tauri bundle --bundles appimage` again. The script retries its own downloads. The downloads have no checksum. The script can use other tools of its authors that are not fixed. Remove the repeat when the pinned bundler retries the download.

The CEF notice hook reads the CEF version from `Cargo.lock` with LF or CRLF line endings.

CI runs the Rust checks in the `rust-fmt`, `rust-clippy` and `rust-test` jobs of the [workflow contract](repository-workflow-contract.md#validation) on Ubuntu, and clippy and the tests on the macOS and Windows desktop targets in the `rust-platforms` job. CI type-checks and builds the frontend in the `workspace-packages` job of the [workflow contract](repository-workflow-contract.md#validation). The `delidev-*` jobs of the [workflow contract](repository-workflow-contract.md#validation) build the unsigned app for every release target. CI does not run mobile init or the app; the wrapper tests cover the icon step with a fake CLI. The project has no e2e suite yet.

## Release and Distribution

This section owns the release channels, the signing decisions and the setup of the app. The [deployment workflow](repository-workflow-contract.md#delidev-releases) owns the release jobs. The [setup](#setup-before-the-first-release) is complete for every target except Android, so changesets of `@apps/delidev` select releases.

### Channels

| Target                                             | Channel                                  | Signing                                                                       |
| -------------------------------------------------- | ---------------------------------------- | ----------------------------------------------------------------------------- |
| iOS                                                | TestFlight internal testing              | Apple Distribution certificate and an App Store Connect provisioning profile. |
| Android                                            | Google Play internal testing track       | Play App Signing. The workflow signs the app bundle with the upload key only. |
| macOS on Apple Silicon and Intel, one app for each | GitHub Release `@apps/delidev@<version>` | Developer ID Application certificate and notarization.                        |
| Windows x64                                        | The same GitHub Release                  | No code signature in the first releases.                                      |
| Linux x64                                          | The same GitHub Release                  | No package signature.                                                         |

- The first release covers every target in the table except Android. Google closed the earlier developer account of the maintainer, and a new personal account needs a [physical Android device](https://support.google.com/googleplay/android-developer/answer/14316361) for its verification. Until the account and the Android setup are ready, [`deploy.googlePlay`](repository-workflow-contract.md#google-play-switch) stays `false`. App Store and Google Play production releases, Windows ARM64 and Linux ARM64 are not part of it.
- The GitHub Release is a normal release, not a pre-release or a draft. Publish it with `--latest=false`, like the other [binary releases](repository-workflow-contract.md#binary-releases).
- The Windows release is one NSIS installer. It installs the app for the current user without administrator rights, and an update can run it without a window. There is no MSI package. The Linux release has an AppImage, a Debian package and an RPM package.
- Windows installers without a code signature cause a Microsoft Defender SmartScreen warning. The notes of each GitHub Release tell users about it. Record the signing method here before the first signed Windows release.
- The app uses a personal Google Play developer account, not an organization account. A personal account that was created after November 13, 2023 must run a closed test with at least 12 testers for 14 days in a row before a production release. Internal testing does not have this condition. See the [Google Play testing requirements](https://support.google.com/googleplay/android-developer/answer/14151465).

### Versions and workflow

- A changeset for `@apps/delidev` selects the app, and `.github/workflows/deploy.yml` builds and releases it together with the other packages. DeliDev has no separate release workflow.
- One version applies to every target. The [native version step](repository-workflow-contract.md#native-app-versions) updates `apps/delidev/package.json`, `apps/delidev/src-tauri/Cargo.toml`, the root `Cargo.lock`, `apps/delidev/src-tauri/tauri.conf.json` and the iOS host project together.
- Tauri derives the iOS bundle version and the Android version code from the version in `tauri.conf.json`. Do not set them separately.
- The maintainer has declared that DeliDev uses only exempt encryption. The iOS target sets [`ITSAppUsesNonExemptEncryption`](https://developer.apple.com/documentation/bundleresources/information-property-list/itsappusesnonexemptencryption) to `false` in both `project.yml` and `delidev_iOS/Info.plist` so App Store Connect receives the declaration with each build. The maintainer must review this declaration when the app or its dependencies change how they use encryption.
- Server and static site deployments run independently of DeliDev builds, signing and store checks. If any of those DeliDev jobs fails, deployments can still finish and stay live, but the run creates no version commit or tags for any package.
- Store uploads and the GitHub Release start after the version commit and the tags exist. Each store upload can be retried separately, also when the store already has the build of that version.

### Mobile projects

- Commit the generated Android and iOS host projects, `src-tauri/gen/android/` and `src-tauri/gen/apple/`, so that signing settings and native changes are reviewed. `src-tauri/gen/schemas/` stays ignored.
- CI builds both mobile targets without store credentials and fails when a build changes a committed project file.
- `pnpm --filter @apps/delidev tauri ios build --archive-only --no-sign` writes the unsigned archive to `src-tauri/gen/apple/build/`. `pnpm --filter @apps/delidev tauri android build --aab` writes the unsigned app bundle to `src-tauri/gen/android/app/build/outputs/bundle/universalRelease/`. Git ignores both directories.
- The Android build needs Android NDK 28 or newer in `NDK_HOME`, because Google Play requires native libraries that are aligned to 16 KiB pages. CI uses NDK 29.0.14206865.
- Gradle downloads the Android build dependencies from public repositories and does not repeat a request that gets a 403 answer. The `delidev-android` job therefore repeats `tauri android build --aab` when a repository answers a Gradle download with 403, 429 or 5xx: at most four attempts, with waits of 30, 60 and 120 seconds. It repeats no other failure. Cargo reuses the libraries that an earlier attempt compiled. Remove the repeat when Gradle repeats these requests itself.
- To update a host project for a new Tauri version, delete it, run the `init` command, and then restore the changes of this repository from the diff. `bindings.h` in the iOS project has an added license header.

### Automatic updates

`src/updater.rs` updates the desktop app with the Tauri updater plugin, pinned to an exact Tauri 3 alpha version. Mobile apps receive updates only from the stores.

- After each start, the app reads a static manifest from the releases R2 bucket, at `https://releases.delino.io/delidev/manifest.json`. When the manifest has a newer version, the app downloads the package to `updates/` in its cache directory and verifies the signature. It does not download a verified package again.
- The app installs the update when it exits, and the next start runs the new version. It never replaces files while it runs, because CEF starts helper processes from the bundle at any time and they must have the same version as the app. The app asks no question and shows no message.
- These bundles update themselves: the macOS app, the AppImage and the Windows NSIS installer, which runs without a window. Debian and RPM packages do not, because they belong to the package manager and need a password. Users of these packages install a new version by hand.
- The Windows installer and the AppImage are published uncompressed. The updater plugin is built without its `zip` feature, so it does not install a ZIP package on Windows or a compressed AppImage.
- On macOS, the app skips the update when the user cannot write to the app bundle or its directory. Without this check, the plugin would ask for an administrator password during the exit.
- The app contains the public key (`plugins.updater.pubkey` in `tauri.conf.json`). A build with an empty key and a development build do not update.
- DeliDev has its own update signing key. Do not use the release key of the OwnSand device agent. The updater always verifies the signature, also for Windows installers without a code signature. The signature must contain the version that the manifest announces (`requireSignedVersion`), so a changed manifest cannot offer an older package as a new version. Sign with `tauri signer sign --app-version <version>`.
- Keep one offline backup of the private update key. Without the key, installed apps cannot receive another update.
- The manifest lists macOS on Apple Silicon and Intel, Windows x64 and Linux x64. Its download URLs point to the assets of the GitHub Release. Upload the manifest only after every asset that it lists is available.
- A failed update logs a warning, and the app continues to work. The next start tries again.
- Before the first release, test an update from one version to the next with the CEF runtime on every desktop target.

### Credentials

The `releases` GitHub environment holds every release credential of the app. Do not create another environment.

- macOS uses the Developer ID certificate and the notarization key that the environment already has.
- The TestFlight upload uses an App Store Connect API key with the Developer role. The existing notarization key has this role.
- The [environment secrets](repository-workflow-contract.md#deployment-environments) list the names and formats of the other credentials: the Apple Distribution certificate, the provisioning profile, the Android upload keystore, the Google Play service account key and the update signing key.

### Setup before the first release

The maintainer does these steps once. All steps except the Android steps are complete. While `@apps/delidev` is not in the Changesets `ignore` list, a missing credential stops the releases of all packages. The Android steps (the Google Play part of step 1 and steps 4 to 6) can follow later. Complete them before a pull request sets `deploy.googlePlay` to `true`.

1. Register the app `io.delino.delidev` in App Store Connect and in the Google Play Console. In App Store Connect, create an internal TestFlight group that gets new builds automatically.
2. Create the update signing key with `pnpm --filter @apps/delidev tauri signer generate -w <file>` and a password. Store the private key and the password as secrets. Keep an offline backup of both.
3. Create the Apple Distribution certificate and an App Store Connect provisioning profile for `io.delino.delidev`. Export the certificate with its private key as a password-protected `.p12` file. Store both files base64-encoded.
4. Create the Android upload key with `keytool -genkeypair -keystore <file> -storetype PKCS12 -alias upload -keyalg RSA -keysize 4096 -validity 9125`. Store the keystore base64-encoded with its password. Keep an offline backup.
5. Build the first app bundle locally, sign it with `jarsigner -keystore <file> <bundle> upload`, and upload it to the internal testing track in the Google Play Console by hand. The [Tauri Google Play guide](https://v3.tauri.app/distribute/google-play/) requires this for the first upload. Accept Play App Signing.
6. Create a Google Cloud service account with a JSON key, and enable the Google Play Android Developer API in its project. Invite the account in the Google Play Console with the permission to release this app to testing tracks. Store the JSON key.
7. In one pull request, write the content of the `.pub` file to `plugins.updater.pubkey` in `tauri.conf.json` and remove `@apps/delidev` from `ignore` in `.changeset/config.json`. The pending changesets of the app then select its first release.

With the first release, check that an update from one version to the next works on every desktop target.

### Open decisions

- The Windows code signing method.

## Dependencies and Integrations

- npm: the three Sand protocol packages, Protobuf, Connect, Connect Web, Connect Query, `@tauri-apps/api`, `delino-ui` (components and design tokens), `@tanstack/react-query` (state of the commands), `react` and `react-dom`; development: `delino-i18n` (bundled frontend runtime and translation check), `@rstest/core`, `@testing-library/*` and `happy-dom` (frontend tests), `@tauri-apps/cli`, `@rsbuild/core`, `@rsbuild/plugin-react`, `@types/*` and `typescript`, pinned in `apps/delidev/package.json`.
- Cargo: `tauri`, `tauri-build`, `tauri-plugin-byoa` from this repository, `tauri-plugin-updater` and `tauri-runtime-cef` (desktop targets), `rustix` (macOS), `tauri-runtime-wry` (mobile targets), `serde`, `serde_json`, `tracing` and `tracing-subscriber`, `tauri-plugin-opener` and the HTTP and telemetry dependencies in `apps/delidev/src-tauri/Cargo.toml`. Root `Cargo.lock` records the resolved versions.
- The Go command `cmds/byoa`, built from the same revision as the app.
- CEF binary distribution, downloaded by the `cef` crate build script from the CEF build server on the first build.
- Tauri crates and packages use `Apache-2.0 OR MIT`. CEF uses a BSD license; the bundles ship its license files. The bundles also ship the [license files](#third-party-licenses) of the Rust crates, the Rust standard library and the npm packages.

## Change Triggers

- Update [project-delidev.md](project-delidev.md) when paths, component IDs, the runtime per target or the bundle identifier change.
- Update [repository-workflow-contract.md](repository-workflow-contract.md) when the Rust checks, Linux packages, CI selection or release steps for this app change.
- Update [repository-environment-contract.md](repository-environment-contract.md) when the development server port or host binding changes.
- Update the root `AGENTS.md` only under the [instruction-update policy](README.md#instruction-update-policy).

## References

- [project-delidev.md](project-delidev.md)
- [project-byoa.md](project-byoa.md)
- [repository-defaults.md](repository-defaults.md)
- [repository-workflow-contract.md](repository-workflow-contract.md)
- [repository-environment-contract.md](repository-environment-contract.md)
- [repository-license-contract.md](repository-license-contract.md)
- [Tauri CEF runtime](https://v3.tauri.app/develop/cef/)
- [Rsbuild documentation](https://rsbuild.rs/)
