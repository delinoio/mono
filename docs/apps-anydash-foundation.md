# apps-anydash foundation contract

## Scope

This contract owns the `anydash-app` component of [`anydash`](project-anydash.md) in `apps/anydash/`: the frontend, the Rust shell in `src-tauri/`, the service connections, the encrypted vault and the settings sync.

## Runtime and Language

- Shell: Rust with Tauri 3 alpha, `tauri-runtime-cef` on desktop and `tauri-runtime-wry` on mobile, pinned to exact versions under the [project index](project-anydash.md#deviations-from-repository-defaults). It owns network requests to services, credentials, the vault, sync, the relay client and the work that a check request starts.
- Frontend: React and TypeScript, built with Rsbuild. It never receives a stored credential.
- Targets: iOS, Android, macOS, Windows and Linux. Phone layouts are the primary design target.

## Users and Operators

- People who run small products or services and check them from a phone.
- Maintainers who register the OAuth clients and publish the app.

## Interfaces and Contracts

### Services

A user can add more than one connection for each service. A connection has a UUID v7 ID, a service ID, a display name and a credential.

| Service ID       | Connection                               | First scope                                                          |
| ---------------- | ---------------------------------------- | -------------------------------------------------------------------- |
| `sentry`         | OAuth device authorization or auth token | List and read issues; resolve and ignore them                        |
| `glitchtip`      | Server URL and auth token                | List and read issues; resolve and ignore them                        |
| `grafana`        | Server URL and service account token     | List firing alerts; read dashboards; create silences                 |
| `cloudflare`     | OAuth with PKCE or API token             | List zones and deployments; edit DNS records; purge the cache        |
| `posthog`        | Region or server URL and API key         | Read saved insights and dashboards                                   |
| `supabase`       | Personal access token                    | List projects and their health                                       |
| `search_console` | Google sign-in                           | Read search performance and sitemaps                                 |
| `google_forms`   | Google sign-in                           | Read responses; create and edit forms; share a form by link or QR    |
| `firebase`       | Google sign-in                           | List projects and apps; confirm other features against official APIs |

- Implement the services in this order: services that accept a token, then the Google services, because publication of the Google services depends on Google's verification of the app.
- Use documented public APIs only. Do not use browser cookies, private endpoints or credentials of another client.
- Request the narrowest scopes that the enabled features need. Request write access only when the user enables a feature that needs it.
- Do not request a restricted Google scope. For Google Forms, the user selects existing forms with the Google Picker under `drive.file`; the app does not list the whole Drive.
- Every action that changes or deletes data at a service asks for confirmation and names the affected resource.
- A failed connection shows its last successful data with the time and a specific failure. It does not block other connections.

### OAuth

Use the system browser and PKCE where the service supports it. Do not embed a client secret and depend on its secrecy. A service whose OAuth flow needs a confidential client uses a user-supplied token instead.

### Notifications

- The [relay](servers-anydash-relay-contract.md) starts every notification. iOS and Android receive push notifications. The desktop app keeps an event stream to the relay open while it runs and shows local notifications. It receives nothing when it is closed.
- The app does not schedule its own background checks on any platform.
- When the user enables notifications for a connection, the app creates a relay endpoint and, after the user confirms, registers it with the service. The [event sources](servers-anydash-relay-contract.md#event-sources) define what the app registers and what the user does.
- Automatic registration needs write access. The first connection asks only for the access that its other features need. The app asks for the write access when the user selects automatic registration.
- For every service that sends webhooks, the user can add the endpoint URL without the app. The app then shows the URL and the steps, and needs no write access. Google Forms has no such option, because the app must create the watch.
- The app stores the ID of each registration that it creates in the vault. It changes or deletes only these registrations and does not change other alert settings of the user. When it deletes an endpoint, it also deletes the registration, or shows the steps when it has no write access.
- The endpoint secret and the subscription secret are part of the connection in the vault. Another device that receives the connection through settings sync or a QR transfer subscribes to the same endpoint, so the user sets up each service one time.
- A check request from the relay starts the app in the background. The app reads the connection from the vault, asks the service for changes since the last check, renews the Google Forms watches that need it and shows a local notification for each new problem. This work runs without the frontend and without the Tauri setup.
- iOS and Android can delay or discard a check request, and iOS discards it when the user force quits the app. The app states this limit where the user enables notifications for a source that uses check requests.
- Users can change the relay URL to a relay that they host.

## Storage

### Vault

- Connections, credentials and settings are in one local vault file, encrypted with XChaCha20-Poly1305 and a random vault key. The operating system's secure storage holds the vault key. On iOS, the key is readable after the first unlock and only on this device, so that a check request works while the screen is locked.
- Cached service data stays on the device, is not synced and is deleted with its connection.

### Settings sync

- Sync is optional. It stores one encrypted copy of the vault in the `appDataFolder` of the user's own Google Drive, with the `drive.appdata` scope. Delino stores no copy.
- The user sets a sync passphrase. The app derives a key from it with Argon2id and a random salt, and encrypts the vault key with the derived key. The passphrase and the derived key never leave the device.
- A lost passphrase cannot be recovered. The user can delete the remote copy and start again from a device that still has the vault.
- Google refresh tokens, relay device credentials and push tokens belong to one device and are not synced.
- Every record has an update time and a device ID. Merge records one at a time: the latest update wins and a deletion leaves a tombstone. Check the remote revision before a write; when it changed, read, merge and try again. Never replace a remote copy that the app cannot decrypt.
- For users without a Google account, one device can transfer its vault to another with a QR code. The code contains a key that expires after one use or five minutes, and the devices transfer the encrypted data on the local network.

## Security

- Credentials stay in the Rust shell and the vault. Commands return data without credentials, and the content security policy blocks remote scripts.
- Requests that carry a credential use HTTPS. A self-hosted server on a private network can use HTTP only after the user accepts a warning for that connection.
- Do not follow a redirect to another origin with a credential.
- Treat all text from a service as untrusted. Do not render it as HTML.
- Users can require the device's biometric or passcode check to open the app.

## Logging

Use `tracing`. Log the service ID, connection ID, operation, duration and failure class. Never log credentials, passphrases, endpoint URLs, response bodies or form responses. Logs stay on the device.

## Build and Test

- Unit tests cover vault encryption, a wrong passphrase, damaged data, merge conflicts, tombstones and redirects to another origin.
- Service clients run against local HTTP fixtures, including expired credentials, rate limits and unreadable responses. Tests never call a real service.
- Before a store release, check every service with a real account and check notifications on real iOS and Android devices.
- Run `pnpm check:changed` before each commit.

## Dependencies and Integrations

- The frontend uses [`@delino/ui`](packages-delino-ui-foundation.md) and [`delino-i18n`](packages-delino-i18n-foundation.md), and follows the React app rules and languages of the [localization contract](repository-localization-contract.md).
- Before a feature depends on a Tauri plugin, confirm that the plugin supports the pinned Tauri 3 version on iOS and Android. Write a small native plugin in the app when no maintained plugin does.
- Desktop bundles include the CEF license notices. Follow the CEF packaging, helper process and notice rules of the [DeliDev foundation contract](apps-delidev-foundation.md), and share its build tools instead of copying them.
- New dependencies follow the [dependency security contract](repository-dependency-security-contract.md).
- Store publication needs an Apple Developer Program membership, a Google Play developer account, a privacy policy and Google's OAuth verification.

## Change Triggers

- Update the [project index](project-anydash.md) when a path, service ID or identifier changes.
- Update the [relay contract](servers-anydash-relay-contract.md) when registration or notification behavior changes.

## References

- [project-anydash.md](project-anydash.md)
- [repository-defaults.md](repository-defaults.md)
- [Google Drive application data folder](https://developers.google.com/workspace/drive/api/guides/appdata)
- [Google Drive scopes](https://developers.google.com/workspace/drive/api/guides/api-specific-auth)
- [Cloudflare OAuth clients](https://developers.cloudflare.com/fundamentals/oauth/create-an-oauth-client/)
- [Sentry API authentication](https://docs.sentry.io/api/auth/)
