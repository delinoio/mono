# apps-sandcrew-console foundation contract

## Scope

This contract owns the SandCrew web console, component `sandcrew-console`, of [`sandcrew`](project-sandcrew.md) at `apps/sandcrew/` (workspace package `sandcrew-console`). The console is served at `https://sandcrew.delino.io`. Members of SandRun organizations use it to create agent sessions, chat with the agent, and manage their vendor credentials, session secrets and notifications; `owner` and `admin` members also configure SandCrew for the organization.

## Runtime and Language

- Rsbuild React single-page application in TypeScript, like the [SandRun console](apps-sandrun-console-foundation.md).
- Deployment: static output on Cloudflare Pages through the [deployment workflow](repository-workflow-contract.md#deployment-workflow). The `deploy` field of `apps/sandcrew/package.json` names the Pages project `sandcrew-console`, and its `buildEnv` maps `PUBLIC_LOGTO_ENDPOINT` to `LOGTO_ENDPOINT` and `PUBLIC_LOGTO_APP_ID` to `SANDCREW_CONSOLE_LOGTO_APP_ID`.
- Server state: React Query with `@connectrpc/connect-query` and the TypeScript bindings of `@delino/sandcrew-protos`.
- UI components: [`delino-ui`](packages-delino-ui-foundation.md) with light and dark themes.
- Service worker: one service worker at the site root, only for Web Push. Rsbuild emits the worker at `/sw.js` with the notification strings from the app catalogs. It caches nothing. `rsbuild preview` serves the compiled worker of an earlier build and does not read the source catalogs; `build` and `dev` reject a catalog that lacks a push key.
- Development port: `127.0.0.1:13700` for `dev:app`, behind the portless name `sandcrew.delino` (`https://sandcrew.delino.localhost`), according to the [environment contract](repository-environment-contract.md#frontend-development-urls).
- The console calls the control plane only through its absolute origin. It trims surrounding whitespace from `PUBLIC_API_ORIGIN` and uses `https://sandcrew.api.delino.io` when the setting is unset or blank.
- Authentication: a Logto single-page application (`@logto/react`) with the API resource `https://sandcrew.api.delino.io` and the scope `sandcrew:use`, which the console always requests. The auth bridge, the sign-in callback, the unreadable sign-in session guard and the `Unauthenticated` recovery follow the [SandRun console](apps-sandrun-console-foundation.md#interfaces-and-contracts).
- The console follows SandRun’s local-storage recovery at startup. It shows a localized notice with **Try again**, which reloads the current address after the user enables local storage.
- Build-time variables (all public, listed in `apps/sandcrew/.env.example`): `PUBLIC_API_ORIGIN`, `PUBLIC_LOGTO_ENDPOINT`, `PUBLIC_LOGTO_APP_ID`, `PUBLIC_LOGTO_SCOPES` and `PUBLIC_SANDCREW_MOCK_API` (`true` or `false`). `rsbuild.config.ts` validates them with the origin rules of the SandRun console and fails the build or development server on an invalid value. The Turbo `dev` task passes them through `passThroughEnv`, and the `build` task declares them as `env`.
- Mock API (recorded decision): `PUBLIC_SANDCREW_MOCK_API=true` runs the console against an in-browser fake control plane (`src/mock/mock-api.ts`, a Connect router transport) and a fake signed-in user whose session lives in `sessionStorage`. It seeds an organization of each role (an `owner` organization with sessions in every state, an `admin` organization at the SandRun session limit and a `member` organization without an allowed runner profile), runner profiles with each `ProfileIneligibility`, a profile ID that SandRun deleted, credentials and a session secret, and a transcript with every event kind. It simulates agent turns, permission requests, pause and resume, and the streams. A session that waits for input moves to `PAUSING` and then `PAUSED` after the organization's pause delay, which the mock reads when the idle period starts; new input, a resume or deletion cancels the timer, and each transition goes to the live session streams. Like the control plane ([input delivery](servers-sandcrew-api-foundation.md#input-delivery)), the mock keeps an input that it accepts before the mock agent is ready pending, and delivers pending inputs one at a time in acceptance order: messages, permission answers, mode changes and config option changes accepted while a session is `QUEUED` or `STARTING` run after the first prompt, and those accepted while a paused session is `RESUMING` run after the resume. Like the bridge, the mock runs one turn at a time: a message delivered while a turn is active (including one that waits for a permission answer or for `CancelTurn`) starts when that turn ends, in acceptance order, and the session reports no idle state between the two turns. The first accepted answer to a permission request decides it; a different answer to the same request fails with `failed_precondition` as for a request that is no longer pending. The startup `modeChanged` event reports the permission mode in effect when it is written. It applies the [authorization rules](servers-sandcrew-api-foundation.md#authorization) and the ranges of the control plane, including the [session secret limits](servers-sandcrew-api-foundation.md#credentials-and-secrets): `SetSessionSecret` fails with `invalid_argument` for a value over 32 KiB and with `resource_exhausted` for a new secret beyond 100 per organization and user, and `CreateSession` fails with `invalid_argument` before it creates a session when the names and values of the selected secrets together exceed 192 KiB. The mock keeps only the encoded size of each secret value. Production builds reject the flag, and the minifier removes the separate mock module from builds with the flag disabled. The mock serves the development server, the unit tests and the end-to-end suite. Repeated Web Push opt-in with the same endpoint returns the existing subscription. The mock keeps different endpoints on the same origin separate and exposes only the origin in subscription rows. Both mock watches send a keepalive after 20 seconds without output (`watchKeepaliveMs`) and end gracefully after 13 minutes (`watchRotationMs`), so the console exercises the stream contract of the [API contract](protos-sandcrew-api-contract.md). Deleting a mock session ends its open transcript watches at once with the `not_found` result of a deleted session, without another transcript frame, and releases their listeners and timers; watches of other sessions continue.

## Users and Operators

Members of SandRun organizations who sign in with Logto. `owner` and `admin` members also see the organization settings.

## Interfaces and Contracts

### Routes

| Route ID            | Path                                          | Content                                                                                                                        |
| ------------------- | --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `ORGANIZATION_PICK` | `/`                                           | Select one of the user's SandRun organizations.                                                                                |
| `SESSION_LIST`      | `/orgs/:organizationId/sessions`              | Session list.                                                                                                                  |
| `SESSION_NEW`       | `/orgs/:organizationId/sessions/new`          | New-session form.                                                                                                              |
| `SESSION_CHAT`      | `/orgs/:organizationId/sessions/:sessionId`   | Chat view (owner) or metadata view (other members).                                                                            |
| `SETTINGS_USER`     | `/orgs/:organizationId/settings`              | The user's vendor credentials, session secrets and Web Push opt-in.                                                            |
| `SETTINGS_ORG`      | `/orgs/:organizationId/settings/organization` | Organization vendor credentials, allowed runner profiles, pause delay and paused-session retention (`owner` and `admin` only). |
| `SIGN_IN_CALLBACK`  | `/callback`                                   | Logto sign-in callback.                                                                                                        |

- The organization picker lists the organizations from `OrganizationService.ListOrganizations`, the last used organization first. It links to the SandRun console (`https://sandrun.delino.io`) to create organizations and manage members. SandCrew has no member pages. Account management links to `https://accounts.delino.io`.

### Session list

- Lists sessions with their state (queued, starting, running, waiting for input, pausing, paused, resume queued, resuming, disconnected, or ended with its reason), vendor, label, owner and times. It updates live with `WatchSessions`. The first response on each stream starts a new request for the selected filter. This includes the first load, filter changes and reconnects. If the first load fails, the console keeps its error and retry action. Updates and deletions received during a list request take precedence over its response. After a successful first load, the console requests a fresh list if the response omits a session that the stream announced during the request and that matches the selected filter. The server supplies the resulting order and page boundaries.
- Filters: "My sessions" (default) and "All sessions". Sessions of other members show metadata only and open the metadata view.
- A paused session shows its scheduled deletion time when the retention is limited.

### New-session form

- Fields: vendor, runner profile (only the allowed and selectable profiles), first message (the single critical input, focused when the form opens), optional label, session secrets (none preselected), and the model and mode when `GetAgentOptions` returns options for the vendor.
- The first eligible runner profile is the default until the user chooses a profile. Selecting the displayed default counts as a choice. A refresh keeps an explicit choice by ID. If that profile becomes ineligible and other eligible profiles remain, the picker clears its displayed value, asks the user to choose an available profile, and blocks session creation until the user chooses a replacement or the original profile becomes eligible again. The form keeps the draft.
- A successful refresh clears selections for session secrets that are no longer listed. The form keeps the other selections and uses the last successful list during a refresh failure.
- A successful `GetAgentOptions` refresh for the selected vendor clears a mode or model selection that the agent no longer advertises. The form shows the agent default for a cleared choice and omits that choice from `CreateSession`. The form keeps the other selections and draft fields.
- If `GetAgentOptions` fails, the form shows an inline error with a retry for the selected vendor. Users can keep editing the draft and start a session with the agent defaults. A successful empty response leaves the optional controls hidden.
- Without a vendor credential for the selected vendor (user or organization), the form explains it and links to the settings.
- When `CreateSession` fails with `resource_exhausted` for the SandRun session limit, the form shows the server message: delete a session or ask an administrator.
- A failed query or action shows its localized message followed by the stable, unlocalized Connect code of a `ConnectError` in parentheses, for example `(unavailable)`, in error notices, the refresh-failed notice and action toasts. An error that is not a `ConnectError` shows no code.
- When no runner profile is eligible, the form tells members to ask an administrator and shows `owner` and `admin` a link to the organization settings.

### Chat view

- Streams the transcript with `WatchSession` from the last sequence it has, and loads earlier events with `ListSessionEvents`. It reconnects when the stream ends and keeps the stream open only while the page is visible (the Page Visibility API), so that the server can suppress notifications for a visible session. When the stream catches up, the console refreshes session metadata. A streamed session update takes precedence over a pending metadata lookup.
- Send, permission, Stop and Resume again replies update the session when its metadata has not changed since the action began. If an intervening session update arrived, the console keeps it and requests fresh metadata. A subsequent stream update supersedes that lookup.
- Permission, Stop and Resume again show feedback only on the chat visit that started the action. The sign-in notice follows the newest completed success or authentication failure in order of attempts. A successful retry clears the notice even when the reply contains no session metadata.
- While the reader follows the transcript, new output stays above the sticky composer as its height changes. Scrolling back keeps the reader's position while output arrives. Returning to the end resumes following.
- For an edit with nonempty old and new text, the tool diff indicates when the final newline was added or removed. LF and CRLF both count as final newlines. The diff also indicates when a matching line switches between LF and CRLF.
- Shows user and agent messages (Markdown), agent thoughts (collapsed), tool calls with their status, collapsible input and output, plans, diffs, permission requests with one button per option (the tool call details that the agent sends with a request update its tool call, which the console adds when no tool call event came before), permission answers and auto-approved records (marked as auto-approved), turn ends with their stop reason, bridge errors and unknown updates (collapsed, with their raw JSON).
- Tool output: a nonempty output on a full tool call replaces any earlier output for the same call. If the full tool call has no output, the console keeps the earlier output. A partial update changes the output only when it supplies the field. An explicit empty value on a partial update clears the output.
- Composer: sends messages with `SendMessage`. While a turn runs, a "Stop" button calls `CancelTurn`. A permission button calls `AnswerPermission`. In mock mode, Stop closes the current turn’s pending permission request, if any, and records one cancelled turn end. Delayed work from the stopped turn cannot emit more events. The next turn runs independently.
- Mode and model: a menu with the modes and configuration options that the agent advertised, and the switch between auto-approve and ask mode (`SetSessionMode`, `SetSessionConfigOption`). The configuration options come from the latest transcript update, including an empty one that clears them; the session metadata supplies them only before the first update arrives.
- Session state: a banner for `PAUSED` (with the scheduled deletion time), `RESUME_QUEUED`, `RESUMING` and `DISCONNECTED`. Sending a message or a permission answer to a paused session resumes it. When a resume waited too long, the banner offers "Resume again" (`ResumeSession`).
- Ended sessions: the transcript stays readable, the composer is replaced by the end reason and the action "Start new session from transcript" (`RestartSessionFromTranscript`, with a first message). A start failure caused by an agent download failure explains that the session could not install the agent.
- Delete: "Delete session" opens a confirmation dialog that says that the transcript is deleted permanently.

### Settings

- User settings: vendor credentials per vendor (API key, Claude Code token from `claude setup-token`, or the Codex `auth.json` file), session secrets (name and value), and Web Push. Values are write-only: the page shows only kinds, names and times.
- Web Push: a "Turn on notifications on this browser" button. The browser permission prompt appears only after the click, and the console asks for the permission before any request, because some browsers (Safari) show the prompt only while the click's transient activation lasts. The console then registers the service worker, subscribes with the VAPID public key of `GetWebPushConfig` and calls `RegisterPushSubscription` with a browser name such as "Firefox on Linux" as the label. The page lists the user's subscriptions and can delete them. A browser without the Push API shows that it does not support notifications, and a browser that blocks notifications for the site shows how to allow them instead of the button.
- VAPID key rotation: the opt-in retries once after the browser reports an options conflict and the console confirms that the stale subscription is still current. The console sends the endpoint and keys of the successful subscription to the API. Users can remove obsolete server registrations from the subscription list.
- Organization settings (`owner` and `admin`): organization vendor credentials, allowed runner profiles (profiles that are not selectable are shown disabled with their reason), pause delay and paused-session retention (with "Unlimited").
- Organization Settings accepts whole minutes for a new pause delay and whole days for finite retention, within the control plane ranges. Leaving a duration field or pressing Enter exposes its validation error if the entered duration is invalid. The console keeps the entered text for correction and blocks the update. An untouched pause delay from the control plane can display a fractional minute and stays outside the update mask when other fields are saved.
- When organization settings refresh, the form updates untouched fields and retains unsaved edits for that organization. A value that matches the latest saved value no longer counts as an edit. A successful save uses the confirmed values even if the follow-up refresh fails.
- Web Push notification copy: the service worker uses the effective console language for the generated title and body, including when all console tabs are closed. If it cannot read a supported preference, it uses the best supported browser language, then English. The title uses the server label when the payload has a non-empty one, even when it equals the English generated text. When the label is omitted or empty, the title is the localized untitled-session text of that language.
- Notification click: opens the chat view of the session from the `organization_id` and `session_id` of the [push payload](servers-sandcrew-api-foundation.md#notifications). The service worker asks each same-origin console tab, over a `MessageChannel`, to open the chat URL in-app (an `open-chat` message), because a browser reports a tab by the URL it loaded with, not by its current route. The router of the first tab that confirms within 1.5 seconds navigates (without a duplicate history entry when the tab already shows the chat) and the worker focuses that tab. When no tab confirms, the worker opens a new window at the chat URL. If sign-in is required, the console saves the chat destination for that attempt in the current tab. A successful callback consumes the destination and replaces the callback address with the chat path. With no valid destination, the callback returns to the organization picker. The restored path goes through the same organization and session access checks as any other chat path.

### States and accessibility

- Every view has empty, loading, error and permission states. A `not_found` for an organization that the user no longer belongs to returns to the organization picker, which explains that the user no longer has access. An organization route whose organization is not in the caller's list does the same, but only after a successful organization list read that the route itself observed confirms the absence: a cached list that lacks the organization, even one inside the freshness window, is read again first, and the route waits instead of redirecting. A failed read shows the error with a retry, keeps the route and keeps the saved organization. A list that follows continuation tokens ends only at an empty token: when the server returns a nonempty token that it returned before, the read fails with an internal error instead of returning the rows read so far, so an incomplete list never confirms an absence. This covers every organization-scoped read on the session list, New session and Settings views (sessions, runner profiles, vendor credentials, session secrets, organization settings and agent options). A `not_found` for one child, such as a deleted session, or for a user-scoped read, such as push subscriptions, stays local and keeps the saved organization. The console keeps the last-used organization unless the failed request identifies it or a successful organization list confirms it is absent.
- The layout works down to 320 px wide.
- Follows the Toss Design Guidelines. Dialogs close with `Esc`. A form with a single critical input focuses it.

## Localization

- The console follows the [localization contract](repository-localization-contract.md#react-apps) with the [`delino-i18n`](packages-delino-i18n-foundation.md) runtime. The source catalog is `apps/sandcrew/i18n/messages/en.json`, the registry is `apps/sandcrew/i18n/locales.json`, and `src/i18n.ts` creates the provider. `src/index.tsx` loads the selected catalog before the first render and wraps the whole console, so the sign-in and callback pages are translated too.
- The language menu is in the top bar: at the start of the account links on signed-in pages, and alone in the top bar of the signed-out sign-in page.
- Product, vendor and guest OS names, identifiers, commands, file names, user messages, agent output and server error text stay unchanged. Dates, numbers and lists use `Intl` with the selected language.

## Storage

- Logto session storage by the Logto browser SDK. The selected organization and the "My sessions" filter in `localStorage`, wrapped in error handling; the console works without them. The selected language is stored under the `localStorage` key `delino.language`. The console also stores the effective language in same-origin IndexedDB for Web Push.
- No transcript, credential or secret is stored in the browser beyond the React Query memory cache.

## Security

- The console sends only the user's Logto access token for `https://sandcrew.api.delino.io` (scope `sandcrew:use`) and never receives credential or secret values.
- The console treats agent output as untrusted content. Markdown renders without raw HTML. External links open with `rel="noopener noreferrer"`. Raw JSON displays the supplied text verbatim, including numeric tokens and malformed payloads.
- Markdown renderer: `react-markdown` with `remark-gfm` (GitHub Flavored Markdown) in `src/markdown.tsx`. It drops raw HTML (`skipHtml`) and allows only `http`, `https` and `mailto` URLs in content-authored links and images. External links open in a new tab with `rel="noopener noreferrer"`. Generated footnote references and return links navigate within the originating message in the current tab, even when messages reuse a label. Message headings render below the page headings.
- Credential and secret forms use password fields (and a file input for the Codex `auth.json`), clear their values after a save and never show a value again. The console rejects an `auth.json` file larger than 64 KiB before it reads the file. It shows a field error if the browser cannot read the current selection. The console checks that the selected bytes contain a valid UTF-8 JSON object before it sends the original bytes. It shows a field error for invalid UTF-8. It also checks the names of session secrets against the control plane rules before it sends them.
- No PostHog autocapture and no session recording. Product analytics are server-side only.

## Logging

The console sends no logs. Errors appear in the user interface with the Connect error code; no prompt or output reaches a third-party service.

## Build and Test

- `pnpm exec turbo run build lint typecheck test --filter=sandcrew-console` and `pnpm test` from the repository root, with unit tests for the session list, the new-session form, the chat view (every event kind, permission buttons, cancel, mode switch), the settings and the Web Push opt-in.
- Package scripts: `dev` (portless, started as `node node_modules/portless/dist/cli.js run --prefix=` through `scripts/dev/with-infisical.mjs` with the Infisical folder `/apps/sandcrew`), `dev:app` (`rsbuild dev`), `build`, `preview`, `lint` and `typecheck` (`tsc --noEmit`), `test` (`delino-i18n check`, then `rstest run` with `happy-dom`), `test:e2e` (`e2e run`), `i18n:check` and `i18n:translate`.
- `pnpm --filter sandcrew-console preview` serves the existing production build locally with the settings compiled into it. Preview skips validation of the current build-time settings.
- A language menu test selects another language with a fake catalog and checks that the text changes without a reload and that the selection is kept; another test checks the menu on the signed-out page, and a catalog test checks that every enum label has source text.
- Browser end-to-end tests in `apps/sandcrew/e2e/` according to the [e2e contract](repository-e2e-contract.md), against the development server with the mock API and the browser locale `en-US`: the session list, the new-session form, the chat view, the settings, the Web Push opt-in, and the empty, loading, error and permission states. For the loading states, a test stores a response delay for the mock in `sessionStorage` (`sandcrew.mock-response-delay-ms`), which only mock builds read. The suite sets `sandcrew.mock-single-row-list-pages` to `true` in `sessionStorage` to verify that the console follows continuation tokens with the mock API. It sets `sandcrew.mock-repeat-organizations-token` to `true` to make the mock return the same continuation token for every organization page, which verifies that the console shows the error with a retry and keeps the route and the saved organization. The app command uses Node to run the Rsbuild CLI with `dev --no-env --mode development`, `NODE_ENV=production` and a padded `PUBLIC_SANDCREW_MOCK_API=true` value. Headless Chromium blocks notifications and has no push service, so the opt-in test replaces only the permission prompt and `PushManager.subscribe` in the page; the service worker registration is real. A configured auth fixture runs the Logto SDK with synthetic stored sessions. The suite does not use a deployed control plane, Logto tenant or push service.

## Dependencies and Integrations

- Upstream: [`sandcrew-api`](servers-sandcrew-api-foundation.md), Logto, the browser Push API, `delino-ui` and `delino-i18n`.
- Links: the SandRun console for organizations and members, `https://accounts.delino.io` for account management.
- Dependencies: the pins of the [SandRun console](apps-sandrun-console-foundation.md#dependencies-and-integrations), and `react-markdown` `10.1.0` and `remark-gfm` `4.0.1` for the Markdown rendering (owner-approved).
- New dependencies need owner approval and a [dependency security](repository-dependency-security-contract.md) review in the change that adds them.

## Change Triggers

- Update the [protos contract](protos-sandcrew-api-contract.md) first when the console needs an RPC change.
- Update the [project index](project-sandcrew.md) when routes, the origin or the deployment change.

## References

- [project-sandcrew.md](project-sandcrew.md)
- [apps-sandrun-console-foundation.md](apps-sandrun-console-foundation.md)
- [repository-defaults.md](repository-defaults.md)
- [repository-e2e-contract.md](repository-e2e-contract.md)
- [repository-workflow-contract.md](repository-workflow-contract.md)
