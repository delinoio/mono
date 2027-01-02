# Lino desktop and mobile hosts

## Scope

The Rust host in `apps/lino/src-tauri/` serves the bundled Lino frontend. It owns sign-in, the tray, the system save dialog and management of the independent OwnSand installation. It cannot run assistant code.

## Runtime and Language

Rust 2024 and Tauri 3 use the system webview on macOS, Windows, iOS and Android. The app does not include the OwnSand service. The UI bundle runs locally and does not deploy to Pages. Linux uses the same Chromium Embedded Framework (CEF) and GTK 4 as DeliDev. All desktop platforms support file saving and system notifications. Only macOS and Windows provide the tray, computer setup and uninstall commands.

## Users and Operators

A person signs in from a normal user account. The operating system requests administrator approval for service installation, repair or removal. Other local users do not inherit permission to manage the service.

## Interfaces and Contracts

- On macOS and Windows, closing the window hides it. The UI sends localized tray labels with `lino_tray` and asks for a system notification with `lino_notify` when the user should act. The tray shows readiness, work, paused intake, offline or setup state. It reopens Lino and My computer. Quitting the client leaves OwnSand and its current jobs running. On Windows, launching Lino again while it runs shows and focuses the existing window, including a hidden one, and exits the new process, so one process, one tray icon and the signed-in session remain. A launch with `--review-ownsand-removal` still starts the removal review while Lino is open, and a launch after the tray Quit action starts normally.
- Register `Lino Native PKCE` as a Logto native application. Register `http://127.0.0.1:47832/callback` for desktop and `io.delino.lino://login/callback` for iOS and Android. Follow the [native sign-in rules](repository-auth-contract.md#native-sign-in). Supply public build settings `LINO_LOGTO_ENDPOINT` (the tenant HTTPS origin) and `LINO_LOGTO_APP_ID` (the authorization code application ID). An unconfigured build disables sign-in. Request `openid`, `offline_access`, `lino:use`, `ownsand:use`, `sandrun:use` and `sandcrew:use`. Request each product's API origin as the resource, for example `https://lino.api.delino.io`.
- `lino_status`, `lino_sign_in` and `lino_sign_out` manage a local session. The host opens Logto in the system browser, receives the redirect and returns an opaque session ID to the UI. `lino_rpc` accepts only listed unary Connect procedures, a session ID and a JSON message. It adds a token for the corresponding API and caps responses at 32 MiB. `lino_open` opens an HTTPS link after a user request. `lino_save_file` asks the user to select the destination for an original.
- `ownsand` accepts status, install, repair, enroll, image, pause, resume, impact and uninstall actions. For a service without compatible management IPC, offer repair or adoption. Never install a second agent. A different organization allows chat only. Ask for a fresh impact review if the local jobs or data changed after confirmation. By default, uninstalling Lino leaves OwnSand installed. A user can remove it separately from My computer before removing Lino. After confirmation, `lino_uninstall` moves the running application bundle to the Trash on macOS or opens the Windows uninstaller. An interactive Windows uninstall also offers to review removal of the service, with No as the default. On Windows, a user can still remove OwnSand after disabling Hyper-V; installation and repair require Hyper-V. Silent removal and updates always keep the service. A user who removes the macOS bundle directly in Finder keeps the service.

- On macOS, a user can opt into local text extraction for shared PNG and JPEG screenshots or a PDF. The `lino_recognize` command accepts only the selected bytes and MIME type. It uses Vision or reads the text of up to 32 pages with PDFKit. It accepts files up to 16 MiB, rejects images larger than 32 megapixels and returns up to 8192 bytes of text. An unreadable file, missing text or unsupported platform returns an explicit error. No file name, URL, network request or assistant tool is involved. A Windows NSIS installation lacks the package identity required by [Windows OCR](https://learn.microsoft.com/en-us/uwp/api/windows.media.ocr), so it offers original sharing without this option.

### Linux desktop

Linux opens Chat without computer setup. It uses the same limited Logto scopes and RPC allowlist as Android. It keeps the desktop session in memory and refreshes in the background while the window is open. Closing the window exits Lino. The GTK save dialog runs on the UI thread and writes only after the user selects a local destination.

On Ubuntu 24.04, install the [DeliDev Linux build packages](apps-delidev-foundation.md) and run `pnpm --filter @apps/lino tauri build --ci` for the Debian, RPM and AppImage packages. The wrapper includes CEF notices in each package and the licenses of the system libraries in the AppImage. Run the Rust tests and Clippy on Linux as well as macOS and Windows.

CEF uses the same sandbox policy as DeliDev. Debian and RPM packages install the `chrome-sandbox` helper. Development builds need unprivileged user namespaces or a correctly installed helper. On hosts that restrict user namespaces, verify the packaged app separately. Keep the default sandbox policy in release builds.

### Mobile boundary

The iOS and Android launchers use the Lino L and orb from `apps/lino/public/icon.svg`. To refresh the icons, run `pnpm --filter @apps/lino tauri icon public/icon.svg -o <scratch>/icons`. For Android adaptive foregrounds only, run the command again with a copy of the SVG that uses `viewBox="-128 -128 768 768"`. This padding keeps the logo inside the launcher mask. Use `flattenPng` from `apps/delidev/mobile-icons.mjs` to remove the alpha channel from each iOS PNG on a white background, including the 1024 × 1024 App Store icon. Replace the matching PNGs in the Android resources and iOS asset catalog under `src-tauri/gen/`.

The iOS and Android hosts use the same native Logto client and redirect flow, but request only `openid offline_access lino:use` and the Lino API resource. The wrapper forwards the public build settings as `TAURI_LINO_LOGTO_ENDPOINT` and `TAURI_LINO_LOGTO_APP_ID` because the pinned CLI filters other names when it starts Xcode or Gradle. Remove the aliases when it forwards the original names.

On Android, the native client verifies HTTPS certificates for Logto and the Lino API against the Mozilla roots bundled with the app, not the device trust store. The system browser uses its own trust settings.

Register `lino_status`, `lino_sign_in`, `lino_sign_out`, `lino_rpc` and `lino_open` on both platforms. Only iOS also registers `lino_share` and `lino_finish_share`. Accept the assistant procedures but not `ConfigureExecution` or any OwnSand, SandRun or SandCrew procedure. Mobile builds exclude the desktop module and its installation, enrollment and service management code. A file input lets the user choose attachments.

The iOS share extension has no account credentials. Stage each batch under complete file protection in the `group.io.delino.lino` cache, then rename it into the inbox only when all items are ready. Use item indexes, never provided names, as file paths. Expire drafts after 15 minutes and clean them up, including abandoned staging directories, on the next read or share. Show the oldest eligible batch after `GetHome` and on return to the foreground. Require explicit confirmation, bind retries to the authenticated owner and reuse one UUID v7 per original with `SaveMemory`. Remove the batch on success or confirmed discard. Never expose file paths or bytes to the webview through the share commands.

## Storage

On desktop, keep Logto credentials in process memory. On iOS and Android, follow the [native mobile session rules](repository-auth-contract.md#native-mobile-sessions) to restore sign-in after a restart. Fetch the owner again from `GetHome` before showing any shared items. Keep one pending OwnSand enrollment in macOS Keychain or Windows Credential Manager for retries across restarts. Clear it when enrollment succeeds, when a later status check from My computer or the tray confirms the computer is still enrolled, when an expired or revoked token is rejected, or when removal from Lino succeeds, including the Windows uninstall review. If the store refuses deletion after removal but allows an overwrite, clear the token and its organization by overwriting the entry. A timeout keeps the same token for retry while the computer is still unenrolled. The agent also binds the pending enrollment to its original organization. The operating system protects the service state. Lino reads only the local management response.

## Security

Allow local UI content only. For OwnSand billing, allow only `GetBillingStatus`. Do not expose shell or filesystem commands to assistant messages. Check the owner of the local socket or pipe before sending enrollment data. Use the fixed release origin and verify the detached Ed25519 manifest signature and the installer SHA-256 digest. Only the default non-revoked package for this host can run. OwnSand handles its own upgrades. Desktop requires at least 0.3.4, the first package version with local management. Neither enrollment secrets nor user data enter installer arguments.

The desktop main window allows navigation within the bundled UI origin. The origin is `tauri://localhost` on macOS and `http://tauri.localhost` on Windows and Linux. Debug development builds also allow the exact origin of the configured `devUrl`. Lino cancels other navigation without opening it in the system browser. Chat accepts dropped attachments, and explicit HTTPS link requests through `lino_open` open in the system browser.

## Logging

Use tracing events for RPC status, installation outcomes and local management failures. Never log credentials, message content, file data or local service responses.

## Build and Test

Run `cargo test --locked -p lino` and `cargo clippy --locked -p lino --all-targets -- -D warnings` on macOS and Windows. Run `pnpm --filter @apps/lino tauri build` on each native build host to package the UI and the host together. Validate a clean install, canceled elevation, reconnect after enrollment, a different organization, paused intake, window close and service removal on each supported OS before distribution. The packaging wrapper adds the Apache license, NOTICE and third-party notices from the [shared license generator](apps-delidev-foundation.md#third-party-licenses). It selects target-specific Rust notices for all supported target option forms, including attached short options, and accepts leading verbose options before the Tauri command. The macOS build produces a DMG and Windows uses NSIS. Production packages need platform signing before distribution.

### Mobile builds

Use the tracked hosts under `gen/apple` and `gen/android`. With Xcode 27 or later, the iOS 27 SDK or later and the `aarch64-apple-ios` Rust target, run `pnpm --filter @apps/lino tauri ios build --ci --archive-only --no-sign`. With JDK 21, Android SDK Platform 37 (`platforms;android-37.0`), the NDK and the four Android Rust targets, run `pnpm --filter @apps/lino tauri android build --ci --aab`. On Windows, the Gradle build tries Windows executable names only when a candidate cannot start; a Tauri CLI non-zero exit fails immediately with its original diagnostic. Neither command publishes an app. Check sign-in and return from the system browser, attachment selection, navigation, refresh and sign-out on a phone. Check that a user without a computer gets Chat without an installation prompt.

### iOS encryption

The [TestFlight release workflow](repository-workflow-contract.md#lino-testflight-releases) signs and uploads each new Lino version automatically after deployment creates its tag. Review changes to encryption, bundled SDKs and network providers before merging them. Review changes to the distribution territories before adding testers.

For iOS, reqwest uses `native-tls` and Apple's Security framework for HTTPS. The webview and browser use system networking. Desktop installer verification and the Android and desktop Rustls provider are not part of this build. Set `ITSAppUsesNonExemptEncryption` to Boolean `false` in both the XcodeGen source and the app property list. This declares no **non-exempt** encryption, not a lack of HTTPS. [Apple's documentation table](https://developer.apple.com/help/app-store-connect/reference/app-information/export-compliance-documentation-for-encryption/) requires no App Store Connect encryption document for encryption limited to the Apple OS.

Before distribution, the exporter must review the actual build, destination countries and any separate reporting obligations under [EAR § 740.17](https://www.bis.gov/regulations/ear/740). The plist is not a government filing. Reassess the declaration and any required documentation before shipping changes to encryption, bundled SDKs, network providers or distribution territories.

### Android release

Keep `deploy.googlePlay` off until the app and its upload key are ready. Create `io.delino.lino` in Play Console, configure Play App Signing and upload the first signed bundle to internal testing manually. Grant the Lino service account access to internal testing. Configure the three Lino Android and Google Play secrets in the [releases environment](repository-workflow-contract.md#lino-google-play-releases). Use a dedicated PKCS#12 upload key with alias `upload` and the same password for the key and keystore. Verify that the next app version has a higher version code. Enable `deploy.googlePlay` in a reviewed change to send subsequent versions to internal testing.

### Desktop release

After tagging, deployment prepares a [draft release](repository-workflow-contract.md#lino-desktop-releases). If preparation fails, retry with `gh workflow run lino-desktop.yml --ref main`. Download the draft with `gh release download '@apps/lino@<version>'` into an empty directory. Verify `shasum -a 256 -c SHA256SUMS` and `xcrun stapler validate Lino_<version>_macos-arm64.dmg`. Run the macOS acceptance checks above on a disposable Apple silicon Mac with the signed disk image and the matching OwnSand installer. Validate the staple on `Lino_<version>_macos-x64.dmg` and repeat the Mac checks on Intel. Verify installation and removal of the unsigned Windows x64 NSIS installer. On Linux x64, test the AppImage, Debian and RPM packages. Verify sign-in, chat, file saving, notifications and sign-out on each desktop before publication. Leave the draft unpublished if any check fails. Once the checks pass, publish the tested files unchanged with `gh release edit '@apps/lino@<version>' --draft=false --latest=false`. These installers require manual updates.

## Dependencies and Integrations

The existing `cc` build dependency compiles the macOS Objective-C adapter to the system Vision, ImageIO, Foundation and PDFKit frameworks. Tauri provides application lifecycle, menu events, webview and the system opener. The `tauri-plugin-single-instance` plugin reopens the running Windows client on a second launch. The `tray-icon` crate supplies the native macOS and Windows tray menus on the UI thread with Linux backends disabled. Rustls and reqwest transport HTTPS outside iOS. The native save dialog uses rfd. The OwnSand local service owns authorization and execution. The Delino APIs enforce authorization and billing.

## Change Triggers

Update the frontend and onboarding contracts with changes to command names, authorization, packaging or local management. Coordinate release key rotation with OwnSand.

## References

- [Lino](project-lino.md)
- [OwnSand](project-ownsand.md)
- [Authentication](repository-auth-contract.md)
- [Repository defaults](repository-defaults.md)
