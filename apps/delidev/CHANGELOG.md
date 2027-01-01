# @apps/delidev

## 0.6.6

### Patch Changes

- 3514f1d: Show one transcript row per tool call with its latest title and diff content.
- 087ce8e: Preserve whitespace in approved local agent folder paths when adding or removing them. Reject folders whose canonical paths are not valid UTF-8.
- fe645a0: Keep internal DeliDev helpers private.
- Updated dependencies [e61e86e]
- Updated dependencies [cdc13e8]
- Updated dependencies [7e24c2d]
- Updated dependencies [1bc50ae]
- Updated dependencies [26f0930]
- Updated dependencies [d3ce673]
- Updated dependencies [86e8c4c]
- Updated dependencies [98dae2e]
- Updated dependencies [40a5f81]
- Updated dependencies [e05e293]
- Updated dependencies [94e8349]
- Updated dependencies [8771090]
  - delino-ui@0.0.14
  - @delino/ownsand-protos@0.5.3
  - @delino/sandcrew-protos@0.1.2
  - @delino/sandrun-protos@0.4.2
  - @delino/sandflow-protos@0.0.3

## 0.6.5

### Patch Changes

- c304386: Report an explicit selection of the current language from the shared language menu, so the next selection clears a failed catalog notice in Accounts, Console and DeliDev.
- 4f1c94c: Update outdated session introduction and billing subscription help copy in DeliDev across all locales.
- 62887a7: Use sha2 0.11 in `native-session` to align direct SHA-2 dependencies across the Rust workspace.
- Updated dependencies [f3484e4]
- Updated dependencies [c304386]
- Updated dependencies [ae61073]
- Updated dependencies [b252e72]
- Updated dependencies [fce5045]
- Updated dependencies [0127e51]
- Updated dependencies [424bbed]
- Updated dependencies [0ac4e51]
- Updated dependencies [2ce3358]
- Updated dependencies [b442c5e]
  - delino-ui@0.0.13
  - @delino/byoa-react@0.1.7
  - @delino/sandrun-protos@0.4.1
  - @delino/sandcrew-protos@0.1.1
  - @delino/byoa-tauri@0.1.7
  - @delino/byoa-protocol@0.1.7

## 0.6.4

### Patch Changes

- Updated dependencies [f2f39fe]
  - delino-ui@0.0.12

## 0.6.3

### Patch Changes

- 6388e35: Adopt shared `delino-ui` components (`Card`/`CardHeader`, `DetailList`/`DetailItem`, `LanguageSelect`, `delino-ui/icons`) and remove duplicated `[data-theme]` token overrides in `@apps/delidev`.
- 656e24e: The message for a local agent login or logout that is already in progress names the agent and no longer says that another window is logging in.
- Updated dependencies [4579124]
- Updated dependencies [eaee1cd]
- Updated dependencies [01a3031]
- Updated dependencies [621c3b3]
  - delino-ui@0.0.11

## 0.6.2

### Patch Changes

- Updated dependencies [8142a9b]
- Updated dependencies [1d94d29]
  - delino-ui@0.0.10
  - @delino/ownsand-protos@0.5.2

## 0.6.1

### Patch Changes

- Updated dependencies [c2b47f0]
  - @delino/accounts-protos@0.1.1
  - @delino/ownsand-protos@0.5.1

## 0.6.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.
- Updated dependencies [5046ae2]
- Updated dependencies [832bdf5]
  - @delino/ownsand-protos@0.5.0
  - @delino/accounts-protos@0.1.0
  - @delino/sandcrew-protos@0.1.0
  - @delino/sandrun-protos@0.4.0

## 0.5.0

### Minor Changes

- 45076a0: Remove retired agent integrations and workload filters from Compute. Show the OwnSand connection that Accounts manages without offering manual changes.
  Use the current OwnSand device limits API and show exact vCPU totals. Use the generic SandCrew profile message for unsupported eligibility reasons.
- 6c812a3: Use Paddle for direct top-ups and remove Stripe links and bank confirmation prompts. Retry unresolved charges with the original idempotency key in replay-only mode. If Accounts cannot replay a charge, check your invoices before starting a separate top-up.
- 19b7fe3: Use the Accounts organization switcher across DeliDev. Use `#/compute` for SandRun and omit organization IDs from workspace links. Open runner profiles in Compute when a session has no eligible profile.

### Patch Changes

- 406ed26: Update the Rust crates `zbus` (5.19.1 to 5.19.2, and 6.9.0 to 6.10.0) and `zvariant` (5.15.1 to 5.15.2) in DeliDev and Lino for Linux (RUSTSEC-2026-0740, RUSTSEC-2026-0741).
- Updated dependencies [fbc6d36]
- Updated dependencies [afed486]
- Updated dependencies [ef82335]
- Updated dependencies [21ebf72]
- Updated dependencies [f1bf2ce]
  - delino-ui@0.0.9
  - @delino/sandcrew-protos@0.0.7
  - @delino/sandflow-protos@0.0.2
  - @delino/sandrun-protos@0.3.0

## 0.4.1

### Patch Changes

- 1c6ef35: Show ACP execute tool working directories and warn when they are outside the run directory.
- 9bcdaf5: Count each tool call's current diff content once in Changed files totals.
- 9a3e804: Load DeliDev session and run history one page at a time and poll only loaded pages.
- 665d680: Preserve approved BYOA folders when DeliDev cannot read the saved list.
- 31ea646: Open subscription checkout with Paddle.js on Delino Accounts and allow Paddle invoice PDFs in DeliDev. Set the public DELINO_ACCOUNTS_PADDLE_CLIENT_TOKEN repository variable before deployment and use the same Paddle environment as Accounts API.
- 7c8ba15: State that each subscription payment adds up to 10,000 credits.
- 7c8ba15: Reword unclear text in Lino, DeliDev and the marketing site, and call an organization an organization in Lino.
- 0158734: Show localized labels for DeliDev Compute audit actions.
- dafcf67: Select third-party Rust notices from all supported Tauri target option forms.
- a314af6: Send each analytics event at most once per app process.
- Updated dependencies [2453a60]
- Updated dependencies [1c6ef35]
- Updated dependencies [ce62e4e]
- Updated dependencies [2bdca0e]
- Updated dependencies [794579f]
- Updated dependencies [fb6229a]
- Updated dependencies [c51c685]
- Updated dependencies [f4f0bcf]
- Updated dependencies [c6f6154]
- Updated dependencies [d61a5d6]
  - delino-ui@0.0.8
  - @delino/byoa-protocol@0.1.6
  - @delino/byoa-react@0.1.6
  - @delino/accounts-protos@0.0.6
  - @delino/sandcrew-protos@0.0.6
  - @delino/ownsand-protos@0.4.4
  - @delino/byoa-tauri@0.1.6

## 0.4.0

### Minor Changes

- 7861fa8: DeliDev no longer includes the AI Gateway workspace or its access controls. Use Delino Console to manage Gateway and replace any bookmarks to `#/gateway`.

### Patch Changes

- 7a75f7f: Keep recording the log of `byoa` after it writes a line that is not valid UTF-8. Before, DeliDev stopped at that line and lost all later log lines of the connection.
- 9607392: Start the `byoa` command from a `bin` directory only when DeliDev on Linux runs from a `share/DeliDev` directory, as the Debian and RPM packages install it. Before, an app in another directory without its own `delidev-byoa` could start an unrelated file with that name, for example `/bin/delidev-byoa`. It now reports that the command is missing.
- 5f011cd: Keep error message text out of DeliDev stack frames in error reports.
- 71ee2d6: Say that DeliDev creates an invitation ID and does not email invitations, describe everything that the Inbox collects, use sentence case in English labels and use one term for each concept in the translations.
- 60df580: Start DeliDev on Linux when the launcher passes an `argv[0]` that is not valid UTF-8, for example the path of a symbolic link with such a name. Before, the app stopped before it opened a window.
- b4b8038: Label read-only sessions as read-only instead of "Auto-approve" in the chat header and the context inspector.
- 20c2d82: Use a new Stop request ID for each turn so a lost response cannot prevent stopping a later turn.
- a632d19: Run Lino on Linux with desktop notifications and a native save dialog. Use Chat, Memories, Tasks and Briefing without setting up a computer.
  The AppImage build now checks the licenses for the binaries of each app separately.
- c735beb: Sign in to DeliDev and Lino in your browser without a device code. The browser returns the result to the app.
- 8a1c6a5: Update the Android Gradle plugin of the Android build.
- c01ee82: Update the Rust crate `zbus` in DeliDev and Lino for Linux from 5.19.0 to 5.19.1 (RUSTSEC-2026-0724).
- 8ceb6db: Include the WebView2 Rust bindings' MIT license in Windows packages.
- Updated dependencies [5524ccd]
- Updated dependencies [3ed46a9]
- Updated dependencies [df096ae]
- Updated dependencies [2b4711b]
- Updated dependencies [df096ae]
- Updated dependencies [600681b]
- Updated dependencies [02d1859]
- Updated dependencies [97e732f]
- Updated dependencies [74a9514]
- Updated dependencies [ae92256]
- Updated dependencies [273cbba]
- Updated dependencies [84d497c]
- Updated dependencies [4d81a5c]
- Updated dependencies [ce14318]
- Updated dependencies [ac26e4d]
- Updated dependencies [921956e]
- Updated dependencies [4e149ff]
- Updated dependencies [268535e]
- Updated dependencies [4f1de35]
  - @delino/accounts-protos@0.0.5
  - @delino/byoa-react@0.1.5
  - @delino/byoa-tauri@0.1.5
  - delino-ui@0.0.7
  - @delino/ownsand-protos@0.4.3
  - @delino/sandcrew-protos@0.0.5
  - @delino/sandrun-protos@0.2.3
  - @delino/byoa-protocol@0.1.5

## 0.3.8

### Patch Changes

- a69a328: Keep users signed in when DeliDev or Lino restarts on iOS and Android. DeliDev hides the workspace immediately on sign-out and lets users retry if the device cannot clear the saved session.

## 0.3.7

### Patch Changes

- 024eb56: Redesign the DeliDev shell with a global Accounts organization switcher, command palette, theme switcher, 3-pane Cloud and local BYOA Sessions cockpit, and unified Action Center Inbox.

## 0.3.6

### Patch Changes

- Updated dependencies [b5c8378]
- Updated dependencies [81fd9c9]
- Updated dependencies [6d1e2a8]
  - delino-ui@0.0.6

## 0.3.5

### Patch Changes

- ddba003: Reword the Korean description of the product analytics choice.
- cfc13b5: Expand the DeliDev Rust shell transport to support Accounts, SandCrew, SandRun, OwnSand, SandFlow, and Gateway Connect RPCs, verified external browser handoffs, and persisted desktop BYOA project directories.

## 0.3.4

### Patch Changes

- 2dfa037: Open the current product and organization in Delino Console from DeliDev.

## 0.3.3

### Patch Changes

- bd4edd2: Use one term for each concept in the Spanish and Brazilian Portuguese translations.
- bd4edd2: Use the glossary terms in the French and German translations.
- bd4edd2: Use one term for each concept in the Korean and Japanese translations, as the shared glossary defines, and ask Korean confirmation questions in the formal register.
- 222db8e: Keep the CEF notice staging directory when a canceled build cannot signal the Tauri CLI process group.
- 1add82a: Replace all service logos with a unified Delino folded-ribbon vector logo system grounded in the finalized Delino brand mark across web favicons, desktop and mobile Tauri icons, Lino share PWA icons, Gateway console, and shared `delino-ui` brand and app-switcher components.
- 484840f: Update the Jackson libraries of the DeliDev Android app to 2.18.11.
- 70afe63: Update the Kotlin Gradle plugin of the DeliDev Android app to 2.4.20.
- Updated dependencies [db3ea64]
- Updated dependencies [2fca572]
  - @delino/ownsand-protos@0.4.2
  - @delino/sandrun-protos@0.2.2
  - delino-ui@0.0.5

## 0.3.2

### Patch Changes

- 8ae91fd: Redesign all DeliDev screens to use the unified Delino Suite shell, semantic badges, KPI stat grids, structured chat cards, and alert dialogs from `delino-ui`.
- c761a3e: Show operating system names instead of enum values, describe the signed-out Inbox in a sentence, and make several translations read naturally.
- 10f4320: Add the Lino Desktop assistant and device setup. Share the native license generator with DeliDev.
- 2127067: Remove the `zip` 4.6.1 dependency of the updater (RUSTSEC-2026-0367, RUSTSEC-2026-0368, RUSTSEC-2026-0369, RUSTSEC-2026-0429, RUSTSEC-2026-0545, RUSTSEC-2026-0548).
- Updated dependencies [d230657]
- Updated dependencies [81eca3a]
- Updated dependencies [acbbff1]
- Updated dependencies [c80ead8]
  - @delino/sandcrew-protos@0.0.4
  - delino-ui@0.0.4
  - @delino/ownsand-protos@0.4.1

## 0.3.1

### Patch Changes

- 3387a19: Enable Delino sign-in on iOS and Android by passing the native Logto registration to the mobile builds.
- 3387a19: Keep sign-in pending if the app loses its connection while you confirm the device code in your browser.
- 27cf91b: Build with Go 1.26.12, which fixes GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in the standard library.

## 0.3.0

### Minor Changes

- aa4f12e: DeliDev now opens SandCrew sessions, SandRun jobs and OwnSand environments. Third-party service connections, their notifications and settings sync are no longer available. The app leaves previous local files and cloud copies untouched.

### Patch Changes

- a5c3cce: Include the licenses of the bundled system libraries, for example GTK, GLib and Pango, in the Linux AppImage, with the addresses of their source packages. The AppImage no longer contains icons of other programs from the build machine.
- cdd62d8: Include the export compliance declaration in iOS builds so TestFlight can distribute updates to internal testers without waiting for a manual response on each upload.
- 8a3339e: Include the licenses of the open source Rust and npm packages in the app, in the `licenses` directory of its resources. The list also tells you where to get the source code of the packages that use MPL-2.0.
- b9e374e: Address users formally ("您") in the Simplified Chinese consoles and app.
- 570a6bb: Address users formally ("usted") in the Spanish consoles, app and website.
- 2cc983f: Update the `cookie` crate to 0.18.3 (RUSTSEC-2026-0594).
- Updated dependencies [633a42e]
  - @delino/sandrun-protos@0.2.1

## 0.2.1

### Patch Changes

- 48be7d4: Move the `byoa` command, the BYOA npm packages and the Tauri plugin to the repository directories for their kind. The names of the packages, the command, the crate and the release files stay the same.
- 442cb6d: Update the embedded Chromium from version 154 to 156. The Linux packages also depend on GTK 3 in addition to GTK 4.
- be605f7: Make the text of the app easier to read in every language.
- 1738427: Fail mobile init in a Git checkout when a required launcher icon source is on disk but Git does not track it.

## 0.2.0

### Minor Changes

- 441d8c5: Add, change and delete connections to your services, and see their problems in one place.
- eda4975: Read Cloudflare deployments, PostHog insights and Search Console data, edit DNS records and clear the cache.
- 6cf9637: Read and manage Sentry and GlitchTip issues, Grafana alerts and dashboards, Supabase projects and Firebase apps.
- 5a8bb83: Set up notifications for your connections, select a relay and sync your settings through your own Google Drive.
- e57c9f3: Sync the connections and settings between devices with one encrypted copy in the user's own Google Drive. Only a passphrase that the user chooses opens the copy.
- 0c14dc1: Choose at the first start whether DeliDev sends product analytics and error reports.
- 0744aa1: Open DeliDev with a list of its tools. The connections to your services are now in the tool AnyDash, and a problem with the saved connections does not block the rest of the app.

### Patch Changes

- 11dd679: Keep the notice staging and CLI build directories when `/proc` hides or denies a live member of the canceled process group, and still send SIGKILL on schedule, instead of reporting a verified exit.

## 0.1.0

### Minor Changes

- 59e028a: List the zones, DNS records and deployments of Cloudflare, edit DNS records and purge the cache.
- 4f4fc6e: Add an encrypted vault for the service connections. The app can create, list, change and delete connections, and it keeps the vault key in the secure storage of the operating system.
- 89034ba: List the projects and the apps of Firebase after a Google sign-in on desktop.
- 59e028a: List the firing alerts and the dashboards of Grafana, and create silences.
- 9a700bc: Read, resolve and ignore the issues of Sentry and GlitchTip. When a service cannot be reached, the app returns its last successful data with the time and the failure.
- d5c184a: Register the notifications of a connection with Sentry, GlitchTip, Grafana, Cloudflare, PostHog or Supabase, and remove only these registrations again. A user can also read the endpoint URL and add it without the app.
- 89034ba: Sign in to Sentry with a device code and to Cloudflare in the browser. The app uses no client secret, refreshes the access and keeps the tokens on one device.
- 1cc047d: Read the saved insights and the dashboards of PostHog.
- c269ece: Receive notifications through the push relay. The desktop app keeps a connection to the relay open while it runs, shows a notification for each event and checks Search Console and Supabase for new problems. The relay URL is a setting.
- 89034ba: Read the search performance and the sitemaps of Google Search Console after a Google sign-in on desktop.
- 1cc047d: List the projects of Supabase and read their health.
- 0cc6e95: Release DeliDev for macOS, Windows, Linux and iOS, and verify desktop updates with the public update key.
- 16bf766: Update the desktop app automatically. The app downloads a new version in the background, verifies its signature and installs it when the app exits. Debian and RPM packages do not update themselves.

### Patch Changes

- 0471d99: Apply the DeliDev launcher and App Store icons after `tauri android init` and `tauri ios init`, which otherwise leave the Tauri template artwork in the generated projects. The iOS marketing icon is now 1024x1024 without an alpha channel, and the wrapper keeps it opaque after `tauri icon`. Desktop icons are unchanged.
- 8104671: Render the first screen on iOS 15.0 to 15.3, where WebKit lacks `Object.hasOwn`, by picking up the `delino-i18n` runtime that checks own keys with `Object.prototype.hasOwnProperty.call`.
- ffb7f9e: Send `SIGKILL` one second after packaging is canceled even when the `ps` process probe stalls. Each `ps` call now ends at the next escalation or verification deadline.
- effad9f: Build the AppImage with fixed versions of its tools. The build failed because the pinned Tauri CLI downloads files that no longer exist.
- 8525b58: Ship the `byoa` command with the DeliDev desktop bundles as the sidecar `delidev-byoa`, and connect it to the app with the BYOA Tauri plugin.
- 48b082f: Stop the cold-cache Linux Tauri CLI build when the wrapper receives SIGINT or SIGTERM. The wrapper stops Cargo and its descendants, removes the incomplete build directory and exits with the signal status. A later run rebuilds and publishes the CLI.
- f2b8217: Stop the macOS stock Tauri CLI and its hook processes before removing the CEF notice staging directory when packaging is canceled.
- effad9f: Commit the Android and iOS host projects, so that every mobile build uses the same reviewed project files.
- 8d4417a: Declare macOS 13.0 as the minimum system version of the DeliDev app bundle and its disk image. The embedded CEF framework requires macOS 13.0, but the bundle declared Tauri's default of 10.13.
- 5123dc2: Keep `tauri android init` and `tauri ios init` read-only when a help or version flag such as `--version`, `-V` or `-hv` follows `init`. The wrapper no longer writes the pending icon marker for these queries, so a later real init does not replace customized launcher icons.
- 81ea88a: Keep the Tauri wrapper from skipping the SIGKILL escalation when the process table cannot be read, keep staging when the group stays unverified, and publish no Linux CLI when Cargo exits with status zero after cancellation.
- 1546b87: Finish a canceled DeliDev packaging or cold-cache CLI build when the process shutdown cannot be verified, even if the CLI or Cargo is still open. The wrapper now keeps the staging or build directory, prints its path, returns the signal status (`143` or `130`) and exits without waiting for the surviving process.
- 7265886: Flatten only the iOS marketing icon that `tauri icon` writes, and leave the other location untouched.
- 55ded3a: Read attached multiline inline JSON in `--config=` and `-c` options when the Tauri wrapper plans CEF notice staging.
- 784afdc: Install the original CEF `LICENSE.txt` and `CREDITS.html` as `licenses/cef/` files in the DeliDev MSI and NSIS installers, and stop packaging before an installer is emitted when a notice is missing.
- 252c7fc: Include the Debian CEF license and credits files after a top-level `bundle: null` config override.
- 55b078e: Show the product name "Chromium Embedded Framework" untranslated in the Simplified Chinese app information, as in every other language.
- 40073f4: Keep the Windows `delidev.log` of a running DeliDev process active when a second DeliDev process starts. A start now rotates the log only when no other process has its file sink open, so a relaunch appends to `delidev.log` and leaves the rotated files intact instead of redirecting the first process into `delidev.log.1`.
- ac38156: Keep each event in the Windows log file intact when a file write accepts only part of it and another thread logs at the same time.
- 93fcbd0: Keep the CEF notice staging directory on Windows when a canceled build cannot stop its process tree.
- 9a73215: Keep DeliDev starting on Windows when it cannot open its log file and also cannot write to stderr, for example with a broken inherited pipe. The app now ignores the failed diagnostic write instead of stopping.
- e8ae9d1: Keep an empty `bundle.resources` override in DeliDev MSI and NSIS builds: adding the CEF notices no longer restores inherited resource entries.
- 44917d0: Leave no pending icon marker and apply no icons when a root help or version flag comes before a mobile init command, such as `tauri --help android init`.
- 17adad9: Serialize the Windows log rotation of two DeliDev starts through a lock file in the log directory, so that two concurrent starts on an oversized `delidev.log` keep every rotated generation instead of dropping the previous `delidev.log.1`.
- 68e9bdc: Build the DeliDev MSI and NSIS installers with the pinned CEF distribution. The wrapper builds the pinned Tauri CLI without the two ANGLE libraries that CEF no longer ships.
- 1191aab: Pass root help and version flags that come before `build` or `bundle` to the stock Tauri CLI without preparing the Linux backport or staging notices.
- 8d04713: Keep the launcher icons of an existing mobile host project during mobile init, add an opt-in refresh and verify the installed launcher files.
- 6107132: Require a tracked source for every launcher icon that the generated mobile project names, so mobile init no longer passes with Tauri template artwork.
- 3e4277c: Windows release builds of DeliDev now also write their native log to `delidev.log` in `%LOCALAPPDATA%\io.delino.delidev\logs`, so launches from File Explorer, which have no standard error handle, keep the startup event. The log has no ANSI escapes, follows `DELIDEV_LOG`, and keeps at most three files. The size is checked only at start, so a file can exceed 1 MiB.
- d71afc3: Finish an interrupted `DELIDEV_REFRESH_LAUNCHER_ICONS=1` launcher icon refresh on the next plain mobile init, instead of keeping a partial icon install.
- c8dc3f6: Install the DeliDev launcher icons on the next mobile init when an earlier init created the host project but failed to install them, instead of keeping the stock Tauri artwork.
- 3f2ef45: Pass grouped short version and help flags such as `tauri build -dV` directly to the stock Tauri CLI without resolving bundle configuration or preparing the patched CLI.
- 74602e3: Set a content security policy. The app loads scripts, styles and other content only from itself and sends requests only to itself and to the app shell.
- 1bb6f0c: Show a localized alert when the catalog of the selected language fails to load, so the user knows why the language menu returned to the active language.
- e917297: Show a pending language choice in the language menu so the user can replace it before its catalog finishes loading.
- dabc57b: Allow the CEF helper processes to run their JavaScript engine in a signed macOS app. Without this entitlement, a notarized app shows no page.
- 6107132: Leave the iOS marketing icon unchanged when `tauri icon` selects custom PNG sizes.
- 93c45a0: Stop the `rustc -vV` host probe, with its process group, when a signal cancels the Linux Tauri CLI preparation. The wrapper previously ran the probe before it handled signals, so a canceled preparation could leave the probe running after the wrapper exited.
