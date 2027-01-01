# Delino Console foundation

## Scope

`apps/console/` is the browser application of [Delino Console](project-console.md). Product contracts continue to own their pages and operations. The directory layer shows access and activation at each product root. The shell and all five product modules share one workspace package, `@apps/console`. Each directory under `apps/console/products/` owns its lazy entry point, translations and tests. `apps/console/src/shared/` holds request helpers that several product modules share, and the media query hook of the shell and the product modules. They have no standalone development server or Pages deployment. Keep the self-hosted Gateway, Accounts, CLI and SDK entry points independent.

## Runtime and Language

Use React, TypeScript, Rsbuild, Connect Query, Delino UI, Delino Auth and Delino i18n. Deploy static assets to Cloudflare Pages. Load only the selected product's module.

Cloudflare Pages lets browsers cache the content-hashed JavaScript and CSS bundles under `/static/js/` and `/static/css/` for one year without revalidation. Keep HTML, the app manifest and the push worker at revalidatable URLs so browsers can discover updates.

Keep a failed Console language selection available after the compact account drawer closes, so reopening the drawer shows which language could not load.

## Users and Operators

Opening `/ownsand/enroll/{linkCode}` preserves the link across sign-in. Show only organizations where the signed-in user has the OwnSand administrator role, including owners. Selecting one opens its OwnSand approval page. The link alone never approves a device.

Opening `/invite/{id}` requires explicit acceptance when `id` is a UUID v7. A malformed invitation ID shows the access-denied page and does not offer acceptance.

Users sign in once. Operators register one Logto SPA with the callback at `/callback` and allow the console origin on each API. Keep personal account and billing account management at `https://accounts.delino.io`.

Set `PUBLIC_LOGTO_ENDPOINT` and `PUBLIC_LOGTO_APP_ID` from `LOGTO_ENDPOINT` and `CONSOLE_LOGTO_APP_ID` for the `console` Pages project. For local development use `/apps/console` in Infisical and `pnpm --filter @apps/console dev`. Override `PUBLIC_API_ORIGIN` only with a trusted Accounts API origin. The audience stays `https://accounts.api.delino.io` with scope `accounts:organizations`. Missing configuration disables sign-in. The callback consumes a same-origin path from session storage once, never a query or fragment.

On sign-in ensure the personal organization, then list all pages of current memberships. Select the personal organization at `/`. Load a fresh document on organization change. Owners can create invitations, change roles, manage grants, rename and delete teams, and transfer ownership; the confirmation warns that the transfer removes the product access of both members, so the former owner becomes an administrator without product access until granted again. Administrators can invite and remove ordinary members. Non-owners can leave. A pending transfer, removal, leave or delete confirmation closes with an explanation when a refresh removes its target membership, including when the same user rejoins under a new membership ID, or the viewer's role no longer allows the action. A fresh decision is required for the new membership. Share the invitation link with the intended recipient. Mark an invitation link as copied, and announce it, only for the invitation whose copy finished. Opening `/invite/{id}` requires explicit acceptance. Billing settings link to Accounts and do not create a billing link. A confirmation to delete the organization, transfer ownership, remove a member or leave stays open when its request fails and shows the error inside the dialog, so the person can retry or cancel.

When the browser is offline, Console queues Accounts changes submitted from Members, Permissions, invitation acceptance and confirmation dialogs instead of sending them. While a change is queued, Console shows a notice that explains the change will be sent after reconnect, and the affected controls stay disabled. The notice includes a Cancel action that discards the queued change before reconnect; after cancellation, reconnect does not send the request, the controls are enabled again, and an open confirmation dialog closes without an error. Confirmation dialogs show the same queued notice inside the dialog. If the user does not cancel, Console sends the queued change once after the browser reconnects.

Accepting an invitation requires a verified primary email address. If Accounts rejects acceptance because the primary email address needs verification, Console tells the user to verify the address before retrying. Other acceptance failures, including when account deletion is in progress, show a general retry message.

A successful Create organization opens the new team while the dialog that sent the request is still open. When creation starts from Members, it opens the new team's Members page. If the user dismisses the dialog while the request is pending, a later success refreshes the organization list and keeps the current page and its drafts. Each opening of the dialog starts with empty fields and shows no result of an earlier attempt. An organization name must have 1 to 100 Unicode code points after leading and trailing white space is removed as the Accounts API trims it. A blank name, including one made only of Unicode white space such as U+0085, or a name longer than 100 code points is explained at the name field and is not sent. When the URL is already taken, the URL field names the rejected value and asks for a different URL until the value changes, and focus returns to that field after the failed request. Other failures show a general retry message and focus that message inside the dialog. If a later attempt with that unchanged URL fails for another reason, the URL field keeps the taken warning and the dialog also shows the general retry message. A URL that Accounts reserves for personal organizations or application routes is explained at the URL field while it is in the field, and the dialog does not send it.

In organization settings, the Organization name field shows the current name from the directory until the owner edits it. Save is available only for a name that differs from the current name, so a page that was open during a rename elsewhere cannot revert it. A successful rename confirmation uses the language active when the request completes. If the roster refresh fails after a successful rename, keep the saved name and rename confirmation visible alongside the roster retry message. If the rename request fails, the Members page shows the error at the Organization profile form and keeps the draft for a retry. A name that is blank after the Accounts API trimming, including one of only Unicode white space such as U+0085, or longer than 100 Unicode code points is explained at the field while it is in the field, and Console does not send it. The Members page loads the pending, unexpired invitations created by the signed-in inviter from Accounts, including when the page reloads after a directory refresh error. If a roster refresh denies access or succeeds without a viewer whose membership ID and role match the directory, hide the cached roster and all settings controls and do not offer Retry. Keep them hidden through later transient failures and until a fresh successful roster confirms the current directory membership. For other roster refresh failures, Retry reloads the roster; after a successful retry, focus moves to the Members page heading. Each invitation shows the recipient address, expiry date and time, shareable link, and Revoke action. A successful invitation shows its link, replaces a previous link for the same address, empties the email field, and clears its validation message. The email field checks the address against the Accounts invitation rules before sending, accepts bracketed IPv4 and IPv6 domains, and keeps a missing, overlong or otherwise invalid address unsent with an explanation at the field. A rejected invitation leaves the previous links and Revoke actions available. An invitation to one's own address creates no link, and the email field explains that the person is already a member until the address changes. When the browser refuses to copy the link, Console says to copy it from the link field. Each member row's role, transfer ownership, removal and leave controls include that member's identifier in their accessible name. The Members page description names only the actions available to the viewer's organization role: owners can invite teammates, manage organization roles, and configure organization settings; administrators can invite teammates, remove ordinary members, and view the organization roster; ordinary members can view the roster and leave the team.

The Members heading and the Permissions footer format the member count for the selected Console language.

While an invitation revocation is pending, Console hides that invitation's link and disables its Copy link button. Sharing stays paused if Members reappears after a directory refresh error. If the revoke request fails and the invitation is still listed, the link is available again.

While a team rename or an invitation is pending, only the button for that request shows a pending indicator; other settings controls remain disabled without indicating submission.

## Interfaces and Contracts

The home link in the top bar and the sign-in, loading and authentication error cards show the Delino Console logo. The product switcher and catalog show each product’s own logo. Each catalog shortcut shows “Open”, and its accessible name also contains the product name, so the links list tells the shortcuts apart. An inaccessible product card shows one “No access” status and no “Open” shortcut.

The organization switcher shows each organization’s name and full slug. Long slugs wrap in the menu so their distinguishing suffix remains visible before switching.

Users can install Delino Console from the browser’s install or Add to Home Screen menu. All Console routes share one app identity and the Console logo. The home screen icon opens a standalone window at `/`, even when the user installed the app from a product or invitation link. The app requires a network connection and follows the usual sign-in and organization selection rules.

When a product cannot load or render, Console keeps the top bar with its organization and product navigation. The content area shows a failure message with a retry action that loads the current page as a new document. A new document does not keep the GitHub installation parameters that `/github/setup` captured, so the user starts that setup again.

`/` selects an accessible organization. `/orgs/{slug}/` shows its product catalog. A top-level slug path such as `/studio/` or `/studio/sandrun` shows the access-denied page without redirecting. Product roots are `/orgs/{slug}/ownsand`, `/orgs/{slug}/sandrun`, `/orgs/{slug}/sandcrew`, `/orgs/{slug}/sandflow` and `/orgs/{slug}/gateway`. Each has its own overview, navigation, settings and resource routes. Organization settings use `/orgs/{slug}/settings/{members,permissions,billing}`. Preserve the selected organization on product switches. Selecting the current product in the product switcher opens its root from any other path, including a missing page, and does nothing at the root. A missing path inside a mounted product keeps the Console and product navigation, renders a not-found page inside a main landmark, and links to that product's root. Resolve an incoming route against current membership before showing resource data. Do not redirect an inaccessible deep link to the same resource in a different organization. The Console sidebar marks a destination as current only when its page is displayed, so an access-denied or missing route marks no destination as current.

For a slug that matches the UUID format, prefix it with `~` in the URL, as in `/orgs/~018f0000-0000-7000-8000-00000000abcd/`. This keeps bare UUIDs available for organization ID links even when the user cannot access the named ID. For clients without a slug, resolve `/products/{product}` in the personal organization and `/orgs/{id}/{product}/...` against the current directory, comparing a UUID `{id}` without regard to letter case as the API does. After checking product access, replace the current history entry with the canonical slug in the same document. Keep the query and fragment so the same product view opens. Reject unknown IDs and products.

Within one organization, the home link, sidebar, catalog shortcuts, product switcher and same-tab links between products and the catalog update the URL in the current document. This includes the link from SandRun Integrations to OwnSand devices. When no organization matches a link, the user can return to the personal catalog in the same document. Back and Forward restore the route. These visits keep the signed-in directory and do not repeat the personal organization check or list all memberships. Directory refreshes and access checks still apply. Opening a link in a new tab, changing organizations or leaving a sign-in, invitation or GitHub handoff loads a new document. When SandCrew detects that the user lost access to the organization, it loads a fresh document for the organization catalog with the `left=1` marker so the directory explains that access changed; the catalog removes the marker after showing the notice.

Each authenticated page sets the browser tab title to the active page and product, separated by `·`, such as `Members · Delino Console`, `Requests · SandRun`, `Devices · OwnSand` or `Runs · SandFlow`. The title follows the selected Console language. Signed-out and loading screens use the localized Console sign-in title.

A settings page drops its drafts and dialogs when the user leaves it. Members and Permissions can reuse the same membership's roster for ten seconds when switching directly between them. A reconnect refreshes the roster. A successful change still invalidates the directory and roster. When the user switches products, remove the previous product's styles and unmount its workspace before displaying the next product.

The catalog supplies route builders, navigation and lazy entry points. Product modules use these interfaces, not another product's internals. A link from a run to a session uses the organization recorded for that attempt. Keep invitation handoffs, GitHub installation callbacks and push notification targets distinct from sign-in.

On compact viewports (`<= 900px`), the sticky top bar remains a single non-wrapping row with a navigation menu trigger that opens the active Console or embedded product sidebar inside a slide-in left `Drawer`, compact organization and product switchers, and on signed-in pages a bottom drawer for language selection, the Delino Accounts link and sign-out. The account drawer closes when the viewport leaves the compact breakpoint and stays closed if the viewport returns until the user opens it again. On signed-out pages, the language menu stays directly in the top bar. On invitation pages, the language menu stays directly in the top bar beside the account menu button, and the account drawer does not repeat it. Organization permissions switch from the horizontal matrix table to stacked per-member permission cards at `760px` and below. Role selects show the full role name in every language. Each editable product grant select names both its member and product. When columns do not fit, the focusable matrix region scrolls horizontally while the page and its controls stay within the viewport. Keyboard navigation reaches the role selects in every column. Page text and confirmation dialogs that repeat the organization name wrap it inside their containers, including a name with no spaces.

The close button inside the compact navigation drawer uses the active Console language in the catalog and in embedded products.

A product module follows the Console language with its own catalogs. If a product cannot download its translation, the session, the organization workspace and unsaved input stay as they are, and the product keeps its current language. OwnSand, SandRun, SandCrew, SandFlow and Gateway Cloud show a container-aligned message with a retry action above the workspace. A failed translation download never ends the session.

Listing products does not provision resources. Use the first successful device registration, runner configuration, agent setup, workflow save or hosted workspace creation to record use. A failed operation, a page view and a delegated operation for a different product do not activate a product. A product retries an unacknowledged activation after its local commit. A repeated notification does not change the original activation.

## Storage

Scope query keys and subscriptions by subject, organization ID and product. Keep open pages and unsaved input when another tab refreshes the established sign-in for the same user. Discard old forms, secrets and cached results and cancel subscriptions on sign-out, an identity or organization change, or when a change to the saved sign-in leaves the identity uncertain. A saved route or product preference does not prove access.

## Security

Request an access token for the receiving API only. A product rechecks current membership and product access server-side and enforces its own ownership policy. Do not use a catalog entry, organization role alone or product activation as authorization. On a failed access check do not serve cached private data. OwnSand and SandRun hide the mounted organization view if an organization refresh fails.

## Logging

Record the product and operation for failures. Never log tokens, invitation links, credentials or user content.

## Build and Test

Run `pnpm exec turbo run build typecheck test --filter=@apps/console` for the shell and all five products. Check the push worker separately from browser code to keep worker event types out of the window APIs. Run browser tests as described in the [e2e contract](repository-e2e-contract.md#commands). Cover direct links, a product download that fails, identity and organization changes during a pending request, revoked roles, first use, retries and cross-product navigation. Test delegated work separately from direct API access.

## Dependencies and Integrations

The shell calls Accounts for organization state. Each module connects directly to its own API. Hosted Gateway may reuse embedded Gateway pages without changing the self-hosted identity model.

OwnSand and SandRun load their own modules at `/orgs/{slug}/ownsand` and `/orgs/{slug}/sandrun`. Use the respective API audience and `ownsand:use` or `sandrun:use`. Configure trusted development origins with `PUBLIC_OWNSAND_API_ORIGIN` and `PUBLIC_SANDRUN_API_ORIGIN`. Each router converts resource links and history entries to the selected slug. A route never supplies a different organization ID. Use the shared settings for membership, transfer and deletion. Product settings such as runner limits, device policy and billing remain in the product.

A product request that the API denies, or whose organization access check is unavailable (the message `organization directory unavailable`, or `The membership cannot be checked right now. Try again in a moment.` from SandCrew), hides the product behind the access-denied notice. Any other transient failure of a product request, such as `unavailable` from one read, write or stream, leaves the product mounted. The affected page keeps its content and drafts, shows its own error with a scoped retry or reconnect, and keeps the request ID of a pending creation, so a repeated submission cannot create a duplicate.

Register `https://console.delino.io/github/setup` as the GitHub App setup URL. Store only the initiating organization ID in session storage before leaving. Capture the single-use installation parameters in memory and clear the query before loading catalogs. A malformed or missing callback keeps the initiating organization and shows the invalid-address message with restart instructions instead of the access-denied notice; the Console does not link the installation. The Console waits for signed-out visitors to select Sign in and tells them to start the installation again after sign-in. Require a matching active membership and a SandRun grant. SandRun verifies the installation state and organization. Do not retry a lost handoff with another organization.

At cutover, deploy the APIs with shared directory mode, allow the Console origin and validate the new routes before retiring the five former Pages sites and Logto registrations. Removing the deploy manifests does not delete existing hosted resources. Redirect old public entry points to Console without forwarding secrets. Keep product API, relay, webhook and self-hosted Gateway origins unchanged.

The SandFlow route loads `apps/console/products/sandflow/src/embed.tsx` with a separate query cache. It requests `sandflow:use` for `https://sandflow.api.delino.io`, sends the verified directory ID in `Delino-Organization-Id` and never sends the Accounts token to SandFlow. `PUBLIC_SANDFLOW_API_ORIGIN` can override the trusted API origin, not the audience. Use this route with the [shared-directory configuration](servers-sandflow-api-foundation.md#shared-directory). A denied check or an unavailable directory removes the workflow view. A lost start response preserves the pending request ID so a retry cannot duplicate the run.

Gateway Cloud loads the hosted workspace and Hybrid installation pages at `/orgs/{slug}/gateway`. Request `gateway:manage` for `https://gateway.api.delino.io`. `PUBLIC_GATEWAY_API_ORIGIN` can change the trusted API origin, not the audience. Use [shared directory mode](servers-gateway-api-contract.md#shared-directory) on the receiving API. Keep the Hybrid policy editor open when the policy publication service is unavailable. Hide the product when the organization access check is denied or unavailable. The Access page lets a Gateway administrator create the first team and workspace.

SandCrew loads `apps/console/products/sandcrew/src/embed.tsx` at `/orgs/{slug}/sandcrew`, using `sandcrew:use` for `https://sandcrew.api.delino.io`. Override the trusted origin with `PUBLIC_SANDCREW_API_ORIGIN`. Enable [shared directory mode](servers-sandcrew-api-foundation.md#shared-directory). The web push worker sends an organization ID and session ID to the shell, which resolves the current slug only after sign-in and an access check.

## Change Triggers

Update this contract when routes, module boundaries or shared session behavior change.

## References

- [Organization API](protos-accounts-api-contract.md#shared-organizations)
- [Browser sign-in](repository-auth-contract.md#browser-sign-in-sessions)
- [Local Console Bug Bash](repository-qa-contract.md)

## Browser tests

The Console browser tests start the real shell with the development server. Only the test configuration substitutes the Logto and Connect clients. The directory and the product fixtures share organization IDs so a test can follow a user across products. The local Bug Bash uses its separate configuration and live APIs.
