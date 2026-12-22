# apps-delidev foundation contract

## Scope

This contract owns both components of [`delidev`](project-delidev.md):

- `apps/delidev/package.json`: workspace package `@apps/delidev` with the frontend scripts and the `tauri` CLI script.
- `apps/delidev/tauri.mjs`: the Tauri CLI entry point.
- `apps/delidev/mobile-icons.mjs`: the helper that applies the tracked DeliDev icons to the generated Android and iOS projects and makes the iOS marketing icon opaque.
- `apps/delidev/cef-notices.mjs`: the Debian, macOS and Windows CEF notice staging hook.
- `apps/delidev/tauri-debian-cli.mjs`: the Tauri CLI backport for Linux bundles with embedded CEF.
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

## Runtime and Language

- Frontend: Rsbuild `@rsbuild/core` 2.x with `@rsbuild/plugin-react`, React 19, TypeScript. Node.js from root `.nvmrc`.
- App shell: Rust, edition 2024, with the toolchain from root `rust-toolchain`. Minimum Rust version 1.95, from Tauri 3.
- Tauri 3 alpha, pinned to exact versions: `tauri`, `tauri-build`, `tauri-runtime-cef`, `tauri-runtime-wry`, `@tauri-apps/cli` and `@tauri-apps/api`.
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
- In a plain browser (the Rsbuild development server opened without the Tauri shell) the frontend does not call commands and shows a browser notice instead.
- Capabilities: `capabilities/default.json` grants `core:default` to the `main` window only.
- Business flows with Delino services must use Connect RPC through `@connectrpc/connect-query` and React Query, not new Tauri commands.

### Localization

The frontend follows the React app rules of the [localization contract](repository-localization-contract.md#react-apps). `src/i18n.ts` binds the `delino-i18n` runtime to `i18n/messages/en.json`; `src/index.tsx` loads the selected language before the first render. The webview's browser languages, which follow the system language, select the initial language. The header shows a language menu next to the app name. The Rust shell has no user-visible text.

## Storage

The scaffold stores no app data other than the selected language tag in the webview's `localStorage` (`delino.language`). CEF keeps its Chromium profile (cookies, cache and persisted permission decisions) in the runtime's default cache directory under the user cache directory. The CEF binary distribution is cached per machine outside the repository: `~/.cache/tauri-cef` on Linux, `~/Library/Caches/tauri-cef` on macOS and `%LOCALAPPDATA%\tauri-cef` on Windows, or `CEF_PATH` when it is set. App icons are below the Git LFS threshold of 512 KiB.

## Security

- The content security policy is not set (`app.security.csp` is `null`) in the scaffold. Define and validate a policy against the CEF IPC transport before the app loads remote content or user content.
- CEF sandboxing uses the runtime default `SandboxPolicy::Auto`. macOS always sandboxes. Linux sandboxes with unprivileged user namespaces or the setuid `chrome-sandbox` helper that Debian and RPM packages install; AppImages depend on user namespaces. Windows currently runs unsandboxed with every policy.
- On a Linux host that allows neither (for example a container without user namespaces, or Ubuntu 23.10 and later where AppArmor restricts unprivileged user namespaces for unbundled binaries), Chromium stops at startup with `No usable sandbox!`. `SandboxPolicy::Auto` turns the sandbox off only for an AppImage on such a system. For local diagnosis only, a debug build accepts `--no-sandbox` on its command line; do not ship a build that turns the sandbox off.
- DevTools open with F12 or Ctrl+Shift+I. Release builds include DevTools because the crate enables the `devtools` feature of `tauri-runtime-cef`; decide the release DevTools policy before the first release.
- Do not commit signing certificates, provisioning profiles, keystores or store credentials.

## Logging

- `src/logging.rs` installs a `tracing` subscriber that writes structured events to stderr.
- Windows file log: a release build starts from File Explorer without a standard error handle, and Rust discards stderr writes then. On Windows, the subscriber therefore also writes the same events to `delidev.log` in the Tauri application log directory, `%LOCALAPPDATA%\io.delino.delidev\logs` (the identifier is the `identifier` of `tauri.conf.json`). The file uses the `DELIDEV_LOG` filter, never contains ANSI escapes, and is opened in append mode. To retrieve it, open that directory from File Explorer or the Run dialog (`%LOCALAPPDATA%\io.delino.delidev\logs`) and attach `delidev.log` to a support request. Other platforms have no file sink.
- Retention: when `delidev.log` is at least 1 MiB at start, it becomes `delidev.log.1`, the previous `.1` becomes `.2`, and the previous `.2` is deleted, so at most three log files remain. Only the start checks the size: an active file written past 1 MiB during one run keeps growing until the next start, so a retained file can exceed 1 MiB and the three files have no total size bound. Concurrent starts coordinate through an exclusive lock on `delidev.log.lock` in the log directory: the size check, the rotation and the creation of the active file run under that lock, so a second start waits and then finds the fresh `delidev.log` instead of rotating again. The lock file is not a rotation generation and rotation never moves it. The operating system releases the lock when the starting process exits. A start rotates only when no other DeliDev process has an active file sink: every running sink holds a shared lock on `delidev.log.sink` in the log directory, and a start rotates only when it takes the exclusive lock on that file without waiting. A relaunch while another process still logs therefore appends to `delidev.log` and leaves `delidev.log.1` and `delidev.log.2` unchanged, because renaming the file would redirect the running process into `delidev.log.1` (Rust opens files with `FILE_SHARE_DELETE` on Windows). The first start after every sink closed rotates a file of at least 1 MiB once. As a consequence, a file can keep growing past 1 MiB while any process keeps its sink open. The sink lock file is not a rotation generation and rotation never moves it, and the operating system releases the shared lock when the process exits. When a lock cannot be taken, the file sink falls back to stderr only, as for any other log file failure.
- When the log directory or file cannot be created or opened, the app still starts with stderr only and prints the failure to stderr when stderr exists. This print is best effort: when stderr cannot be written, the app ignores the error and continues to start.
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
- macOS 13.0 or newer to run the app. The pinned CEF runtime (`tauri-runtime-cef`, CEF 154) embeds a framework whose Mach-O minimum is macOS 13.0 on Apple Silicon and Intel, so `bundle.macOS.minimumSystemVersion` in `apps/delidev/src-tauri/tauri.conf.json` is `13.0`. Tauri otherwise defaults to `10.13`. The bundler writes the value as `LSMinimumSystemVersion` in the app's `Info.plist`, also for the app inside the disk image. When the CEF pin changes, check the `minos` of `Contents/Frameworks/Chromium Embedded Framework.framework/Chromium Embedded Framework` with `xcrun vtool -show-build` and raise the declared minimum if the framework requires a newer version.
- About 1 GB of disk space for the CEF distribution, which the first build downloads.
- Android: Android SDK, NDK and the Rust Android targets. iOS: macOS with Xcode and the Rust iOS targets.

Run from the repository root:

- `pnpm install --frozen-lockfile`
- `pnpm --filter @apps/delidev dev`: frontend development server at `http://127.0.0.1:13200` without the native shell. The server fails when the port is in use.
- `pnpm --filter @apps/delidev tauri dev`: desktop app on CEF. The Tauri CLI starts `pnpm dev` and loads `http://127.0.0.1:13200`. On macOS the CLI runs the app from an `.app` bundle.
- `pnpm --filter @apps/delidev tauri build`: desktop bundles. The CLI ships `libcef`, its resources and the `en-US` locale with the app.
- `tauri build` and `tauri bundle` delegate `--help`, `-h`, `--version`, `-V` and short-flag groups of `-d`, `-v`, `-h` and `-V` that contain `-h` or `-V` (for example `-dV`) before `--`, and the same root flags before the command word, to the stock CLI without resolving bundle configuration, preparing the Linux backport or staging notices.
- On Linux, `pnpm --filter @apps/delidev tauri build` and `pnpm --filter @apps/delidev tauri bundle` stage the original CEF `LICENSE.txt` and `CREDITS.html` once when the effective configuration embeds CEF and selects Debian, RPM or AppImage. Debian and RPM install the files under `/usr/share/doc/delidev/cef/`. AppImage contains them at `usr/share/doc/delidev/cef/` inside the image. If the selected distribution has no unpacked `LICENSE.txt`, the hook verifies the cached archive checksum and uses `tar` to read the license. The wrapper stages the notices before running the effective Tauri `beforeBundleCommand` in its configured working directory. If staging or the custom hook fails, Tauri stops before packaging.
  - The wrapper keeps the staging directory until the CLI closes and removes it if the CLI fails to start. It returns the CLI's normal exit code. To cancel, send `SIGTERM` to the Node wrapper PID or press Ctrl-C in the foreground terminal. The wrapper forwards the signal to the CLI's process group, including active hook processes in that group. It gives the group one second to stop before sending `SIGKILL` to any processes still running. It waits for the group to stop before removing staging. It exits with status `143` for `SIGTERM` and `130` for Ctrl-C. The wrapper checks the group through `/proc`. When `/proc` is missing or unreadable, it falls back to `ps` with a two-second deadline and then to a presence-only `kill(-group, 0)` probe. A failed probe never skips the `SIGKILL` after one second. When the wrapper cannot verify that the group ended within five seconds after `SIGKILL`, it keeps the staging directory, prints its path in an error and still exits with the signal status.
  - The same cancellation applies while the wrapper prepares the patched Linux CLI on a cold cache. `SIGTERM` or Ctrl-C stops the crate download and the `tar` and `cargo` subprocess groups, including `rustc`, with the same one-second `SIGKILL` limit. The wrapper then removes the incomplete `build-*` directory, publishes no executable, starts no packaging and exits with `143` or `130`. It publishes no executable even when `cargo` handles the signal and exits with status `0`. When the wrapper cannot verify that a subprocess group ended, it keeps the `build-*` directory and prints its path in an error. A later run rebuilds the CLI and publishes it; runs after that reuse it.
- On macOS, use `pnpm --filter @apps/delidev tauri build --bundles app` to build an app or `pnpm --filter @apps/delidev tauri bundle --bundles dmg` to package an existing build. When the effective configuration embeds CEF, the app and the app inside the disk image contain the original `LICENSE.txt` and `CREDITS.html` under `Contents/Resources/cef/`. The hook uses the selected CEF distribution from `CEF_PATH` or the target's versioned cache. If the distribution has no unpacked license, the hook verifies the cached archive checksum and extracts the license. Missing or unverifiable notices stop packaging. The wrapper stages the notices before the configured bundle hook runs in its configured working directory, then keeps the staging directory until the stock CLI closes and removes it afterwards, also when the CLI fails to start. The wrapper returns the CLI's normal exit code. To cancel, send `SIGTERM` to the Node wrapper PID or press Ctrl-C in the foreground terminal. The wrapper forwards the signal to the CLI's process group, including active hook processes, gives the group one second to stop before sending `SIGKILL`, and waits for the group to stop before removing staging. It exits with status `143` for `SIGTERM` and `130` for Ctrl-C. Without `/proc`, the wrapper checks the group with `ps`, which has a two-second deadline, and then with a presence-only `kill(-group, 0)` probe. When the wrapper cannot verify that the group ended within five seconds after `SIGKILL`, it keeps the staging directory and prints its path in an error.
- On Windows, `pnpm --filter @apps/delidev tauri build` and `pnpm --filter @apps/delidev tauri bundle` (the default selection, `--bundles msi`, `--bundles nsis` or both) stage the original CEF `LICENSE.txt` and `CREDITS.html` once when the effective configuration embeds CEF and selects MSI or NSIS, also for a `--target` of a `-pc-windows-` triple. Both installers install the files as `licenses/cef/LICENSE.txt` and `licenses/cef/CREDITS.html` in the installation directory, next to `libcef.dll`, through `bundle.resources` entries that the wrapper adds as a map; the wrapper stops with a diagnostic when the effective configuration already lists `bundle.resources` in its list form, and leaves a caller's map entries intact. The hook uses the selected CEF distribution from `CEF_PATH` or `%LOCALAPPDATA%\tauri-cef\<CEF version>\cef_windows_<arch>` (`x86_64`, `aarch64` or `x86`), which must contain `libcef.dll`. If the distribution has no unpacked license, the hook verifies the cached archive checksum and reads the license with the `tar.exe` (bsdtar) of Windows. A missing `CREDITS.html`, a missing or invalid archive or an absent distribution stops packaging before an installer is emitted, and the diagnostic names the input. `build --no-bundle` skips staging, and Debian keeps `/usr/share/doc/delidev/cef/`. The Tauri CLI runs hooks as `cmd /S /C <script>` and escapes double quotes in the script, so the wrapper registers a quote-free hook, `delidev-cef-notices.cmd`, which is a batch launcher in the staging directory that the wrapper puts first in `PATH` for the CLI. The launcher runs the Node helper, and the helper then runs the caller's `beforeBundleCommand` (kept in `DELIDEV_CEF_CALLER_HOOK`) in its configured working directory. The wrapper stages below `apps/delidev/src-tauri/target/` because the pinned bundler resolves absolute resource paths against the drive of its working directory, `src-tauri`, and removes the staging directory when the CLI closes, also when the CLI fails to start. Windows has no process groups. To cancel, press Ctrl-C or Ctrl-Break in the foreground console: the wrapper then ends the CLI's process tree with `taskkill /T /F` before it removes staging, and it exits with `128` plus the signal number. Closing the console window is best effort, because Windows gives the wrapper only a limited time to finish this cleanup, so a CLI descendant or the staging directory can remain. A programmatic `SIGTERM` (for example `process.kill(pid, "SIGTERM")`) gives no such cleanup: Node on Windows terminates the wrapper at once without running its handlers, so the wrapper ends no process tree and removes no staging, so a CLI descendant and the `delidev-cef-*` staging directory below `apps/delidev/src-tauri/target/` can remain and must be removed by hand. Use Ctrl-C or Ctrl-Break to cancel. To check an installer, install it into an empty directory and compare the two installed notice files byte for byte with the files in the CEF distribution (`Get-FileHash`); the license comes from the verified archive when the distribution has none.
- `pnpm exec turbo run typecheck build --filter=@apps/delidev`: frontend type check and production build into `apps/delidev/dist/`.
- `pnpm --filter @apps/delidev test`: offline translation check (`delino-i18n check`) and the Tauri wrapper tests.
- `cargo fmt --all --check`, `cargo clippy --workspace --all-targets --locked -- -D warnings` and `cargo test --workspace --locked`: Rust checks of the root workspace on the host desktop target.
- `pnpm --filter @apps/delidev tauri android init` and `pnpm --filter @apps/delidev tauri ios init`: generate the Android and iOS host projects under `src-tauri/gen/`. The pinned CLI fills a new project with the Tauri template artwork. After a successful init that created the platform's host project (`src-tauri/gen/android` or `src-tauri/gen/apple`), the wrapper copies `src-tauri/icons/android/` into `src-tauri/gen/android/app/src/main/res/` and `src-tauri/icons/ios/` into `src-tauri/gen/apple/Assets.xcassets/AppIcon.appiconset/`, and rewrites the copied iOS marketing icon without an alpha channel, which App Store validation requires. The wrapper makes no change, and writes no pending marker, for a help or version flag (`--help`, `-h`, `--version`, `-V` or a short-flag group that contains `-h` or `-V`, for example `-dV`) before the platform word (for example `--help android init`) or after `init` (for example `android init --version`; flags after `--` are forwarded to the app and do not count), and does not touch desktop icons. Each platform's init changes only its own host project. Before the stock CLI creates a missing host project, the wrapper writes a per-platform pending marker (`src-tauri/gen/.delidev-pending-icons-android` or `src-tauri/gen/.delidev-pending-icons-ios`, ignored by Git and outside the host directory) and removes it only after the icons are installed and verified. When init fails before that point, the host keeps the template artwork and the marker stays, so the next init of that platform installs the icons even though the host exists, and a retry that fails again stays retryable. When a host project that has no marker (a completed or legacy host) already exists before init runs, the wrapper leaves its launcher icons untouched so customizations survive and prints a notice; set `DELIDEV_REFRESH_LAUNCHER_ICONS=1` for that run to install the tracked icons into the existing host, for example one generated before the wrapper installed them. After copying, the wrapper checks that the files the generated project names exist: the `ic_launcher.png` of every `mipmap-*` density and `mipmap-anydpi-v26/ic_launcher.xml` for Android's manifest-selected `@mipmap/ic_launcher`, and every `filename` listed in the iOS `AppIcon.appiconset/Contents.json`. The Tauri template already ships files with the same names, so the wrapper also requires a tracked source for each of those files: `src-tauri/icons/ios/AppIcon-512@2x.png` (the marketing icon, required even when the generated slot already holds a PNG), every other `filename` in the generated catalog under `src-tauri/icons/ios/`, and, under `src-tauri/icons/android/`, every required `ic_launcher.png` together with its `ic_launcher_foreground.png` and `ic_launcher_round.png` for each `mipmap-*` density, `mipmap-anydpi-v26/ic_launcher.xml` and the `values/ic_launcher_background.xml` color resource that the adaptive icon references. It stops with an error and a non-zero exit code when the tracked icons, the generated icon directory, any of those files in the generated project or any of their tracked sources are missing, and the error names the missing path. The pending marker stays, so the next init retries. Remove this step when the pinned CLI applies the project icons itself. Then use `pnpm --filter @apps/delidev tauri android dev`, `pnpm --filter @apps/delidev tauri android build`, `pnpm --filter @apps/delidev tauri ios dev` and `pnpm --filter @apps/delidev tauri ios build`.

After `pnpm --filter @apps/delidev tauri icon`, the wrapper rewrites the iOS marketing icon that the CLI wrote, in the single location that the CLI selects, which is `src-tauri/gen/apple/Assets.xcassets/AppIcon.appiconset/` when that directory exists and `src-tauri/icons/ios/` otherwise, without an alpha channel. The wrapper leaves the other location untouched, and a malformed file there does not fail the run. The stock `icon` command writes it with one. The wrapper makes no change when the `icon` command selects custom PNG sizes with `--png <sizes>`, `--png=<sizes>`, `-p <sizes>`, `-p=<sizes>`, an attached `-p<sizes>` or a combined short flag such as `-vp<sizes>` (options after `--` are not read), because that run does not write the marketing icon, and it makes no change when the CLI fails. Regenerate the tracked icons before you initialize the mobile projects, because the CLI writes into an existing project instead of `src-tauri/icons/ios/`.

`tauri dev` and `tauri build` for desktop compile the Rust crate with CEF. Physical Android and iOS devices load the development server through the LAN address in `TAURI_DEV_HOST`, which the Tauri CLI sets; `rsbuild.config.ts` binds to that address instead of the loopback address, and `turbo.json` passes `TAURI_DEV_HOST` to the `dev` task. Remove `apps/delidev/dist/` after validation.

The wrapper uses the explicit bundle list when present, including an empty list. Otherwise it uses the effective Tauri configuration after the platform file and ordered CLI overrides. An attached `--config=<value>` or `-c<value>` option, including inline JSON that spans several lines, counts as the same override in the same position as the separated `--config <value>` form. The patched CLI gives embedded and shared CEF packages a GTK 4 dependency: `libgtk-4-1` in Debian and `libgtk-4.so.1()(64bit)` in x86_64 RPM. Embedded Debian, RPM and AppImage bundles also use the Linux portion of the upstream ANGLE fix, which removes the two standalone ANGLE libraries from their copy lists. Embedded Debian, RPM and AppImage selections stage the CEF notices in their package-specific paths. The wrapper verifies both published source archives and builds with the CLI's published Cargo lockfile. This path uses Cargo and `tar` and caches the CLI under `$XDG_CACHE_HOME/delidev/tauri-debian-cli` or `~/.cache/delidev/tauri-debian-cli`. The stock CLI handles other selections, including shared AppImage. Remove each patch when the published CLI pin includes its fix. [Upstream ANGLE fix](https://github.com/tauri-apps/tauri/commit/6620118f0fe85472abfdccea8d99fd0ec9447c3f)

The CEF notice hook reads the CEF version from `Cargo.lock` with LF or CRLF line endings.

CI runs the Rust checks in the `rust-fmt`, `rust-clippy` and `rust-test` jobs of the [workflow contract](repository-workflow-contract.md#validation) on Ubuntu, and clippy and the tests on the macOS and Windows desktop targets in the `rust-platforms` job. CI type-checks and builds the frontend in the `workspace-packages` job of the [workflow contract](repository-workflow-contract.md#validation). CI does not run `tauri build`, mobile init or builds, or the app; the wrapper tests cover the icon step with a fake CLI. The project has no e2e suite yet. The Android and iOS host projects are not generated in the repository yet.

## Dependencies and Integrations

- npm: `@tauri-apps/api`, `react` and `react-dom`; development: `delino-i18n` (bundled frontend runtime and translation check), `@tauri-apps/cli`, `@rsbuild/core`, `@rsbuild/plugin-react`, `@types/*` and `typescript`, pinned in `apps/delidev/package.json`.
- Cargo: `tauri`, `tauri-build`, `tauri-runtime-cef` (desktop targets), `tauri-runtime-wry` (mobile targets), `serde`, `tracing` and `tracing-subscriber`, and `serde_json` for tests, in `apps/delidev/src-tauri/Cargo.toml`. Root `Cargo.lock` records the resolved versions.
- CEF binary distribution, downloaded by the `cef` crate build script from the CEF build server on the first build.
- Tauri crates and packages use `Apache-2.0 OR MIT`. CEF uses a BSD license; the bundles ship its license files. Check bundle notices in the distribution checks of the first release.

## Change Triggers

- Update [project-delidev.md](project-delidev.md) when paths, component IDs, the runtime per target or the bundle identifier change.
- Update [repository-workflow-contract.md](repository-workflow-contract.md) when the Rust checks, Linux packages or CI selection for this app change.
- Update [repository-environment-contract.md](repository-environment-contract.md) when the development server port or host binding changes.
- Update the root `AGENTS.md` only under the [instruction-update policy](README.md#instruction-update-policy).

## References

- [project-delidev.md](project-delidev.md)
- [repository-defaults.md](repository-defaults.md)
- [repository-workflow-contract.md](repository-workflow-contract.md)
- [repository-environment-contract.md](repository-environment-contract.md)
- [repository-license-contract.md](repository-license-contract.md)
- [Tauri CEF runtime](https://v3.tauri.app/develop/cef/)
- [Rsbuild documentation](https://rsbuild.rs/)
