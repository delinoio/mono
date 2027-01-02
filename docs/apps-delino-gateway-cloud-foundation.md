# Gateway Cloud Web console

## Scope

`apps/console/products/gateway-cloud/` owns the web console of [Gateway Cloud](project-delino-gateway-cloud.md) at `https://console.delino.io/orgs/{slug}/gateway`. Users manage hosted workspaces and their Hybrid installations there.

## Runtime and Language

`apps/console/products/gateway-cloud/src/embed.tsx` is the production entry point for `/orgs/{slug}/gateway`. The [Console contract](apps-console-foundation.md) owns navigation, shared organization management, sign-in, language and deployment. The standalone routes, app configuration and mock credentials described below apply only to test fixtures. Do not use them to publish a second app.

Gateway Cloud is a React module of `@apps/console` in strict TypeScript, built with Rsbuild. It embeds the workspace pages and the stylesheet of the [self-hosted console](apps-delino-gateway-contract.md#hosted-use). Its own code covers the configuration, sign-in and the Installations page.

Deployment: [Console](apps-console-foundation.md) owns the Pages project, Logto registration, callback and public build settings. This module is not a deployment target.

## Users and Operators

People with a Delino account who route model requests through Gateway Cloud or manage self-hosted installations with Hybrid.

## Interfaces and Contracts

The `src/embed.tsx` entry loads the same hosted pages in [Console](apps-console-foundation.md) with its session, language and selected organization. Send the organization ID on both management actions and Hybrid user requests. In `src/embed.tsx`, Console owns the top bar, account link, language menu and sign-out; the embedded Gateway workspace omits its own top bar, renders a non-sticky workspace utility strip, and on compact viewports (900 px or less) opens its grouped navigation in a modal drawer via the [hosted mobile-navigation bridge](apps-delino-gateway-contract.md#hosted-use), keeping a local navigation trigger in the utility strip until Console signals host readiness.

Before automatic sign-in, run the [in-app browser script](packages-delino-ui-foundation.md#in-app-browsers). Sign-in callbacks stay in the original browser.

The console calls the Gateway Cloud API at its absolute origin. `PUBLIC_GATEWAY_API_ORIGIN` replaces the default `https://gateway.api.delino.io`. The API must allow the console origin in `CORS_ORIGINS`.

On **Provider keys**, treat each credential's `Provider` and `Endpoints` as supported providers for search, filtering and provider counts. Update each row and the active credential count when `Block.Until` passes while the page is open. The overview uses the same active credential count.

In the alias editor, each unweighted route group is named as the primary route or a numbered fallback. Each weighted group is named by its priority tier, listed candidate position and effective weight.

On **Models**, show an unknown context capacity until a positive token limit is available. Treat zero, missing and invalid context values as unknown in both the model list and the edit form; do not prefill an unknown limit as zero.

On **Access**, the organization row shows the host organization name for the selected organization together with its identifier. Without a distinct name, the row shows the identifier once.

After a team or workspace is created, [Access](apps-delino-gateway-contract.md) confirms creation even if the directory refresh fails. The operator can select **Refresh** to see the new entry without creating it again.

In the hosted **Provider presets** catalog, local loopback defaults are unavailable. Their endpoint must be replaced with a supported public HTTPS endpoint before registration.

Offer only the management actions in `src/actions.ts`. The API must permit each of them. Agent runs, Health, Configuration, invitations, member roles, service accounts and local sessions are unavailable. In the standalone test fixture (without an organization ID), the top bar shows `Cloud` and links to [Delino Accounts](https://accounts.delino.io).

On entry, [delino-auth](packages-delino-auth-foundation.md) starts Logto sign-in once if the SDK finds no session. `/callback` completes it and restores the page and tab that the user opened. A callback without a pending redirect opens the start page. A retry from the sign-in screen of a failed callback keeps the saved page and tab, also when that retry cannot start, until a successful callback restores it. A new sign-in from a page replaces the saved page, and a sign-in from a page that cannot start discards it. The sign-in screen appears after a failed attempt, a failed callback, a sign-out, an ended session on any page or denied browser storage, and offers the matching retry. A temporary failure to refresh the token keeps the console open and reports a connection problem.

**Installations** lists the installations of the signed-in user. Show `Not connected` until a successful sync has established the first lease. Show `Serving` only while the last report says so and its lease is valid. Otherwise show `Not connected`, `Lease expired`, `Not serving`, `Serving · sync failed` or `Revoked`. Update the state when a lease expires while the page is open. The page has its own **Refresh** control and status. Keep the previous list and last successful update time while the installation list is refreshing. Advance that time only after a successful list reply. If the list fails, keep the previous result and time, mark the result stale, show the error and allow another refresh. A confirmed revocation updates the installation to `Revoked` and removes its unavailable actions before the list refresh, and keeps that status if the refresh fails. A directory reply does not change the list status or update time.

- When two or more displayed installations share a name after Unicode NFC normalization, collapsed whitespace runs and trimmed edges, each shows its shortened installation ID in the list, its action names and its dialog titles. Two displayed installations whose shortened IDs match show their full IDs instead. An installation whose name equals the complete generated label of another installation also adds its own ID, repeating until no complete rendered label is shared. An installation with a distinct rendered label keeps its name alone.
- Registration removes leading and trailing whitespace with the same rules as the API, including U+0085, before it checks for a blank name and counts UTF-8 bytes. It sends the trimmed name of at most 128 UTF-8 bytes, the limit of the API. The name field is invalid when the trimmed name is blank or above that limit and explains the limit before submission; registration does not send a blank or longer name and keeps the input.
- Registration explains a name that is in use and a reached installation limit, and keeps the input. While a registration request is pending, **Register** stays focusable and ignores repeated activation. A rejected registration returns focus to the name field unless the user moved focus to another dialog control. When a rejected registration arrives after the form closes, the page shows the error and keeps the submitted input; reopening the form shows the error and that input for correction.
- Registration and rotation show the token, the base64 signing key and the matching `HYBRID` settings once. Show them also when the user closes the form before the reply arrives. A result whose form was closed waits while another dialog is open. When more than one result is waiting, show one at a time and keep every result until the user dismisses it.
- Each opening of **Publish policy** fetches the current policy and waits for a successful reply before offering the editor. If the reply reports a revoked installation, show the revocation notice and do not offer the editor or a publication action. When the editor appears, focus moves to the policy editor unless the user has already moved focus. Publishing sends the version from the same reply as the policy text. The editor keeps the original text if formatting would exceed 2 MiB in UTF-8 or change the policy's numeric precision. A version conflict keeps the draft in the open editor. Close it, refresh the list and reopen it to review the current policy. Check that the input is one JSON object of at most 2 MiB in UTF-8. The API and the installation validate the rest.
- If a list refresh confirms that the installation in the open policy editor is revoked, show a revocation alert. Keep the draft read-only so the user can copy it. Disable confirmation and publication for the rest of that dialog session.
- While publication is pending, keep **Publish policy** open on Escape and disable **Close**, **Cancel**, the policy editor and confirmation controls. If publication fails, including when the policy service is unavailable, allow dismissal again, keep the draft and re-enable the controls so the user can edit it or explicitly retry unless the installation is revoked. A failed organization access check hides the editor.
- Rotation, revocation and publishing need an explicit confirmation. Publishing confirmation applies only to the policy text the user reviewed; changing the policy text clears it. A pending revocation stays associated with its installation after the dialog closes, so reopening it cannot start another revocation until the request settles. A confirmation dialog with a long installation name scrolls its title with its body so the action controls and their focus indicator stay visible on short screens.
- Details use the most recent known report from the list and detail responses for status and report facts, including while a detail read is loading or has failed. Revocation takes precedence over the reported state. Held events show the reported count, including zero; without a status report, show that no count was reported. Details show the published policy version and configuration together from the detail response with the highest installation version, regardless of the report time. They show hourly usage from all loaded detail responses. Each usage row shows the settlement hour in UTC with the calendar year, regardless of the browser's time zone, and formats every count from its exact 64-bit value. **Load older usage** continues from the oldest returned hour. A failed request for older usage keeps the loaded rows and shows the failure beside that control so another attempt retries the same hour.
- Details keep lease expiry and last-sync facts visible when a reported Unix time is outside the browser's supported date range. Show **Unsupported date** for that fact, and keep valid dates and missing dates distinct.

## Localization

The console follows the [localization contract](repository-localization-contract.md#react-apps). One language state holds the catalogs of this app in `i18n/` and the [catalogs of the self-hosted console](apps-delino-gateway-contract.md#localization), so one menu translates the complete page. The keys of this app start with `cloud.`. In `src/embed.tsx`, Console provides the language menu; in the standalone fixture, the menu is in the top bar and on the sign-in screen.

Model retirement dates include the calendar year wherever they appear so deadlines in different years remain distinguishable.

In `src/embed.tsx`, a translation that fails to load keeps the workspace, the unsent input and the current language. A notice above the workspace names the language that could not be loaded and offers **Retry**. While **Retry** runs, the notice shows a busy loading status instead of the failure alert and ignores further retry presses. The failure never ends the session. The workspace and the notice declare the language of their visible text so assistive technology does not read retained English content in the language selected by the Console shell.

## Storage

The Logto SDK keeps its session in the browser. The browser also keeps the selected language under the `localStorage` key of the localization contract. The tab's `sessionStorage` holds the page route during sign-in. It never holds a record ID. The state of the history entry holds the ID of the selected workspace, as the [console contract](apps-delino-gateway-contract.md#storage) describes. Keep access tokens, virtual keys and installation credentials in memory only. Remove the console from the page before the browser puts it in the history cache.

## Security

Register a Logto single-page application with the redirect URI `https://console.delino.io/callback`, the post-sign-out redirect URI `https://console.delino.io` and the CORS origin `https://console.delino.io`. The console requests the API resource `https://gateway.api.delino.io` with the scope `gateway:manage`. Send the access token only to the configured API origin. Never send cookies.

All `PUBLIC_` settings are visible in the bundle. Reject an invalid origin at build time. Render server values as text and show fixed error messages instead of server details.

## Logging

The console sends no logs. Never write tokens, credentials or policies to the browser console.

## Build and Test

Run `pnpm exec turbo run lint typecheck test --filter=@apps/console`. The tests cover sign-in, the callback, session recovery, sign-out, configuration, the language selection and the Installations page. The `test` script also runs `delino-i18n check`. One test compares the offered actions with the API source. It reads `oss-servers/gateway/managed.go`, so `turbo.json` of the package declares that file as a `test` input. Without it, Turbo restores a cached pass after a change to the API.

Use `pnpm --filter @apps/console dev` and open `https://console.delino.localhost/orgs/{slug}/gateway`. Set `PUBLIC_GATEWAY_API_ORIGIN` to use a local API.

## Dependencies and Integrations

The self-hosted console package, `@delino/gateway-protos`, Logto, Connect, React Query and Cloudflare Pages.

## Change Triggers

Update this contract when the origin, sign-in, permitted actions or Hybrid management change. Update the API contract in the same change when the interface changes.

## References

[Project](project-delino-gateway-cloud.md) · [Defaults](repository-defaults.md) · [Authentication](repository-auth-contract.md) · [Environment](repository-environment-contract.md) · [Workflow](repository-workflow-contract.md)
