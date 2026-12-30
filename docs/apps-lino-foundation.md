# Lino desktop and mobile interface

## Scope

This contract owns the Lino desktop and mobile frontend in `apps/lino/`, including the `@apps/lino` workspace package, language catalogs, Rsbuild configuration and React source. The [native shell](apps-lino-desktop.md) owns `src-tauri/`. [Computer setup](apps-lino-onboarding.md) owns `src/onboarding/`.

## Runtime and Language

TypeScript and React 19 run inside Tauri. Rsbuild bundles the frontend into the app, so it needs no separate site. The interface uses Delino UI colors, system fonts, light and dark schemes, and the shared language selection and catalog rules. Navigation stays accessible in a narrow window.

Lino supports the system webview on iOS 15.0 and macOS 13.0. Sign-in, RPCs, Chat, Tasks and Briefing work with the WebKit versions included in those releases. The interface keeps its theme and control styles on these versions. Confirmation panels keep focus inside the panel, begin on Cancel, and close when the user presses Escape. On older webviews, closing a confirmation returns focus to the button that opened it if that button is still available.

## Users and Operators

A person signs in with Delino, chooses how this computer will help and talks to one assistant. The computer can run work for the selected organization, display conversations, or do both.

## Interfaces and Contracts

- Sign-in opens Logto in the system browser. After sign-in, the browser redirects to Lino. Cancel ends the attempt. On iOS and Android, sign-in survives restarts until the user signs out or the session expires. A plain web browser has no native session or access to commands. A signed-out person can still change the language.
- The Chat view receives text, pasted or dropped files, links and references to saved material. Save keeps the original without asking for work. Sending a link alone saves it. A user can ask a question with attachments or refer to previous memories. Enter sends the current input and Shift+Enter inserts a line break; Enter used to commit an active input method composition must remain with the composition and never submit the chat. A failed save or send keeps its UUID v7 for retry of the same input.
- Memories lets the user look up clues, inspect the source, distinguish a user note from an inference, download the original through a save dialog, change a note or title, unlink related material and confirm deletion. Refresh reloads the active search and open original, including changes from another device. Fields with unsaved edits keep their local values. Each original file can be at most 16 MiB. macOS users can opt in per submission to recognize text from shared PNG, JPEG and PDF files. The native shell reads only the selected bytes and the service gets recognized text separately. Failure asks for a retry or a save without recognition. The client can accept a title from a plain URI list comment without fetching remote content.
- Saving memory edits reloads the record and applies the edited title, note and individual link changes to the latest values. This preserves the latest note and its inference when the user leaves the note unchanged. If the reload fails, Lino shows the save error and keeps the draft for retry. After a successful save, Lino keeps the confirmed values if the next refresh fails. Edits made while a save is in progress stay in the draft for the next save.
- Tasks displays the condition, previous result, last success, gaps, next check and history. Users can edit the condition, pause, resume or stop tracking. Stopping keeps memories.
- Briefing shows findings and evidence and lets the user mark them read. The settings control research, topics, quiet hours, concurrency and daily budgets. Polling and manual refresh keep unsaved fields and update the rest, including previously saved edits. Saving applies the edits to the latest settings shown. The app keeps the confirmed settings if the next refresh fails. The desktop sends a generic system notification for each unread urgent finding. While delivery is pending, refreshes suppress duplicates. A failed notification retries on the next successful refresh if the finding is still urgent and unread. Successful delivery stores a marker per owner and briefing on this computer to suppress duplicates on restart. Reading a finding grants no permission to act.
- My computer explains the installation and access boundaries before setup, shows progress, provides recovery, and keeps pausing new work separate from stopping an individual task. Removal requires a new confirmation after a review of affected local data. Removing Lino from My computer keeps OwnSand and its work by default. Account and billing links open Delino Accounts.
- Refresh assistant data while signed in. A failed refresh keeps the last successful view and offers a retry. Signing out, or losing the session, discards the in-memory query cache and drafts for that session.
- In app error banners, a Connect `resource_exhausted` error with `delino.lino.v1.RateLimitDetail` tells the user to wait a moment and try again. This includes failed refreshes, computer setup and native share saves. Preserve the existing error messages for other failures and leave retries to the user.

### Linux desktop

Use desktop navigation, file downloads and urgent notifications. Open Chat directly and put language selection and sign-out in Settings. Omit the computer setup controls, tray events and local text recognition.

### Native mobile app

The native platform, not the screen width, determines whether to offer computer setup. On iOS and Android, open Chat even when the user has no execution settings. Show Chat, Memories, Tasks, Briefing and Settings in a bottom bar on phones and a sidebar on wider displays. Respect the screen's safe areas. Keep language selection and sign-out in Settings. Do not show My computer, setup prompts, the desktop save dialog or local recognition. Refresh in the foreground without tray events or desktop notifications.

### Share from a phone

On iPhone, choose Lino in the share sheet to send text, web links, photos or files from another app. Open Lino within 15 minutes and sign in if necessary. Review the items and the account, then choose **Save only** or delete the local draft. Lino keeps the Chat draft intact. It does not fetch links or start tasks. A share can contain up to 24 items, with files up to 16 MiB each and 32 MiB combined. If a save fails partway through, retry with the same account. Deleting the draft does not remove items already saved to Memories.

On browsers that register an installed [Web Share Target](https://developer.chrome.com/docs/capabilities/web-apis/web-share-target), open `https://lino.api.delino.io/share/` and install Lino. Send text, a link or files to Lino from another app. The [Lino API](servers-lino-api-foundation.md) serves the small standalone client from `servers/lino-api/internal/share/assets/` so the browser can call Connect on the same origin. It uses browser modules and no third-party scripts. It has no desktop privileges.

A service worker scoped to `/share/` intercepts the multipart POST to `/share/receive`. It accepts at most 24 files, 16 MiB each and 32 MiB in total. It stores an encrypted draft in the browser's Cache API for the sign-in redirect. Only the receiving tab retains the decryption key after it clears the initial URL fragment. Never put the original or a credential in a query parameter. Expire drafts after 15 minutes, remove expired encrypted entries on the next visit, and discard them after cancellation or successful save. A browser that bypasses the worker may send the POST to the host. The server rejects it without processing or retaining its body.

The Logto SPA uses authorization code with PKCE, a one-time state and the redirect URI `https://lino.api.delino.io/share/`. Request `openid` and `lino:share` for `https://lino.api.delino.io`. Keep the access token in memory. Get the account ID from the authenticated Lino API. Save only on explicit confirmation of the contents and account. Bind retries to that owner and reuse one UUID v7 per original. A partial failure can leave confirmed originals saved. Retrying finishes the remaining saves. The share target never starts work, executes content or fetches a shared link.

## Storage

The service keeps conversation state and originals under the signed-in owner. The webview keeps draft files in memory until sent, discarded or signed out. The webview and the share page each store the selected language and its generation in one `delino.language.selection` record on their own origin. If the record is missing or invalid, each uses the browser languages, then English. A storage failure does not prevent a language change on the current page. Computer settings follow the setup contract.

## Security

The session handle selects the signed-in session in the native process. Only that process attaches Logto bearer tokens to allowed Connect procedures. Treat chat, assistant output and memory data as plain text. Open external HTTPS links only on user action. Never evaluate content, grant access to the host, or run attachments. Require confirmation for destructive operations. All dialogs close with Escape.

## Logging

Log failures by operation and machine-readable code. Exclude request bodies, messages, addresses, filenames, credentials and other personal data.

## Build and Test

For a physical device, run `pnpm --filter @apps/lino tauri ios dev` or `pnpm --filter @apps/lino tauri android dev`. Rsbuild binds to the LAN address the Tauri CLI supplies in `TAURI_DEV_HOST`. The Turbo `dev` task passes this variable through. If it is unset or empty, Rsbuild binds to `localhost`. In both cases the server requires port 1420.

Use `pnpm --filter @apps/lino dev` for the webview frontend and `pnpm --filter @apps/lino tauri dev` for the native app. The development origin matches the shell's dev URL. Run the package's `typecheck`, `test` and `build` scripts. Unit tests use Rstest and Happy DOM. The webview compatibility test also builds the production assets. `rsbuild.config.ts` imports `apps/delidev/third-party-licenses.mjs`, which reads `apps/delidev/license-texts/`. The app's `turbo.json` lists the script as an input to `build`, `typecheck` and `test`, and the license texts as inputs to `build` and `test`. Changes to these files invalidate the corresponding cached results. Run `pnpm --filter @servers/lino-api test:launcher` for the phone share client. On a supported phone, install the share target, send a file and a link, check the owner after sign-in and test cancellation before saving. Validate the native browser sign-in, tray, file picker, installation and removal on each supported platform before distribution.

## Dependencies and Integrations

The app uses the generated Lino, OwnSand, SandRun and SandCrew Connect bindings, React Query, the Tauri API, Delino UI and Delino i18n. The app uses English source text and all registered translations.

## Change Triggers

Update the native contract and IPC bindings together. Keep the Lino API and frontend contracts consistent when a procedure, role or permission changes.

## References

- [Lino](project-lino.md)
- [Lino API](servers-lino-api-foundation.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [Localization](repository-localization-contract.md)
