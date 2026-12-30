# @apps/ownsand

## 0.4.1

### Patch Changes

- f7271fb: Show the first-page limit in the OwnSand billing account picker when more eligible accounts exist.
- c2b47f0: Link OwnSand, SandRun, SandFlow and Gateway Cloud together in Delino Accounts. Existing links keep their payer. To add a missing service, link the organization again. If different accounts pay for the services, unlink the other account first. Directory organizations can no longer change billing through the OwnSand link RPCs. OwnSand checks active approvals in batches so a slow scan of individual organizations does not interrupt paid work.
- 7950b29: Refresh billing usage for the new UTC month after a pending first read completes across the month boundary.
- 626b135: Continue polling sandbox deletion when an offline device reports the sandbox as unreachable.
- f02ebeb: Show the control plane's capacity message when resuming a sandbox fails.
- Updated dependencies [c2b47f0]
  - @delino/ownsand-protos@0.5.1

## 0.4.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- 7611b3f: Open settings and switch products in the same organization without reloading Console or repeating the initial organization requests. Remove each product's styles when leaving it.
- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.
- Updated dependencies [6b32813]
- Updated dependencies [5046ae2]
- Updated dependencies [832bdf5]
  - delino-i18n@0.2.0
  - @delino/ownsand-protos@0.5.0

## 0.3.10

### Patch Changes

- 904a034: Move Console organization pages to `/orgs/{slug}/`. Update bookmarks and shared links to include `/orgs`. Top-level slug links no longer open an organization.
- 5ec6f70: OwnSand no longer accepts `UpdateDeviceLimits`. Use `ReplaceDeviceLimits` with explicit capacities, including zeros. In Go, use `DeviceService.ReplaceLimits`. In TypeScript, use `client.devices.replaceDeviceLimits`.

  Read `effective_vcpu_limit_count` and `allocation.vcpu_total_count` in device responses and CLI output. The server no longer fills the 32-bit fields. The console uses revisions to order limits and agent policy changes.

- Updated dependencies [53d055a]
- Updated dependencies [fbc6d36]
  - delino-i18n@0.1.10
  - delino-ui@0.0.9

## 0.3.9

### Patch Changes

- 955978f: Keep product navigation and recovery links available on unknown mounted routes.
- d73d7e0: Clarify OwnSand console text about billing restrictions, memory state restore, device limits, device enrollment and the number of online devices.
- Updated dependencies [2453a60]
- Updated dependencies [68b2ed1]
- Updated dependencies [2bdca0e]
- Updated dependencies [fb6229a]
- Updated dependencies [c6f6154]
  - delino-ui@0.0.8
  - delino-i18n@0.1.9
  - @delino/ownsand-protos@0.4.4

## 0.3.8

### Patch Changes

- 11f7b6d: Clear a field error in the Create a sandbox dialog as soon as the corrected value satisfies the field's rules, without another submission.
- 97e732f: Close the mobile navigation menu when you use browser Back or Forward, so that you can see and use the restored page.
- e01e178: Keep the Console session and the open workspace when the translation of OwnSand, SandRun, SandCrew or Gateway Cloud fails to load. The product keeps its current language and shows a message with a retry action.
- 1ecd5e5: Add no browser history entry when you select the page that SandRun or OwnSand already shows, so one press of Back returns to the previous page.
- 02ed7ee: Reject an API or sign-in origin setting that has a control character in its authority, as the SandRun console already does. Before, a trailing control character could hide an empty port.
- ae92256: Reject number field text with misplaced digit group separators, such as "1,2,3" or "12,5" in English, instead of reading it as 123 or 125. The field keeps the text and shows its error.
- 85454a4: When the Create a sandbox dialog rejects a submission, move the focus to the first invalid field and scroll the dialog to it, so the error is visible on small screens.
- f61d39e: Keep the language that you chose last. A product translation that finishes loading late no longer overwrites a newer language choice that you made in another tab.
- ce621f0: The Create a sandbox dialog no longer rounds a fractional idle or maximum TTL. It keeps the typed value and asks for a whole number of minutes or hours when you submit.
- 84d497c: Keep the mobile navigation menu closed after you widen the window to the desktop layout and return to the compact width. Before, the menu opened again and took focus.
- 4d81a5c: Keep an integer draft that is too large to parse when no-break spaces separate its digit groups, so forms show their range error instead of using the previous value.
- 0c3b161: Move the focus to the pinned version field when a save of the agent version policy has no version.
- 0c3b161: Show the saved agent version policy, not an unsaved draft, when the caller loses permission to change it.
- ac9bb15: Keep the organization Create API key dialog closed when a scope change brings you back to the organization scope, until you select Create API key again.
- ac9bb15: Show the key ID for API keys whose names differ only by interior whitespace, so that you can tell their rows and Revoke buttons apart.
- 17e67cb: Show the account ID next to billing accounts in the link dialog when their names look the same, also when they differ only in repeated spaces.
- 07ac18c: Keep the billing association unknown and offer no link action when the billing status response has no billing data, instead of showing that no billing account is linked.
- f08bdeb: Keep the unsaved agent version policy of the OwnSand console when you open another settings section and return.
- f08bdeb: Bring the OwnSand billing section into view and focus it when you follow a billing link, including on small phone screens.
- f08bdeb: Move the keyboard focus to the OwnSand Settings heading when browser Back or Forward closes a settings dialog.
- 50c44e1: Select No network in the Create sandbox dialog for a Windows source and explain why, instead of sending Outbound access that the scheduler rejects.
- a3d97a8: Disable Create in the sandbox dialog until the source picker has loaded, so that a quick click no longer creates a sandbox from the default Linux image without showing the source.
- c5b3c92: Hide the billing phase badge when a terminal status error follows a loaded billing status.
- b290ba2: Returning to the sandbox list now restores its search text and filters.
- 921956e: OwnSand suspends an organization immediately when it removes another billing link less than 30 days after the last removal. The first unlink still gives a paying organization 72 hours to link a paying account, and an ownership transfer follows the same rule.
- 3b50391: Show the vCPUs, memory, disk and network that restore a memory snapshot in the Create a sandbox dialog, and warn when the form settings would boot the snapshot cold without its memory state.
- b290ba2: The sandbox list now says that a search is partial while not every sandbox is loaded, instead of saying that no sandbox matches.
- 8506424: Start the Create an enrollment token dialog with the 1-hour lifetime, also after a canceled dialog had another one.
- 527176d: Show the disk size that a snapshot or template needs in the create sandbox dialog and block a smaller disk before the request.
- c5b3c92: Read the billing status again when Try again follows a usage response for a different billing account.
- 4ae37c3: Show the device ID for devices that share a name: in the Devices list, on the device page and in the removal confirmation.
- de1dd0f: Show a newly taken snapshot in the Snapshots list even when the first list read was still loading, instead of keeping the older empty result until a reload.
- 8506424: Show the invitation revoke, enrollment token revoke and changed billing account toasts in the language that is active when the request completes.
- c5b3c92: Underline the Accounts link in the billing guidance so it is not marked by color alone.
- ac26e4d: When no device can run a new sandbox now, the Create a sandbox dialog says that no sandbox was created, shows the reason and keeps the form editable.
- Updated dependencies [97e732f]
- Updated dependencies [e01e178]
- Updated dependencies [02ed7ee]
- Updated dependencies [3ba80e8]
- Updated dependencies [74a9514]
- Updated dependencies [ae92256]
- Updated dependencies [f61d39e]
- Updated dependencies [273cbba]
- Updated dependencies [4d1c0fb]
- Updated dependencies [84d497c]
- Updated dependencies [4d81a5c]
- Updated dependencies [ce14318]
- Updated dependencies [ac26e4d]
- Updated dependencies [921956e]
  - delino-ui@0.0.7
  - delino-i18n@0.1.8
  - delino-auth@0.0.5
  - @delino/ownsand-protos@0.4.3

## 0.3.7

### Patch Changes

- 90ad9a6: Improve mobile and tablet responsive layout in the OwnSand console: render sandbox and device tables as stacked cards on narrow viewports, align compact breakpoints and filter grids, fix API keys heading order above the scope switcher, wrap the billing usage table in a focusable scroll region, and pad callback error notices.
- 59d0cd6: Show the localized billing text, and not the English server message, when the control plane rejects an action with a billing reason that the console does not know.
- 6a23d44: Add `useLatestTranslate` to `delino-i18n/react` and use it in the OwnSand, SandCrew and SandRun console modules instead of three local copies. The pages behave as before.
- Updated dependencies [a1601d9]
- Updated dependencies [4b0908c]
- Updated dependencies [b5c8378]
- Updated dependencies [605bf9a]
- Updated dependencies [6a23d44]
- Updated dependencies [81fd9c9]
- Updated dependencies [6d1e2a8]
  - delino-i18n@0.1.7
  - delino-ui@0.0.6

## 0.3.6

### Patch Changes

- Updated dependencies [db3ea64]
- Updated dependencies [bd4edd2]
- Updated dependencies [2fca572]
- Updated dependencies [6e624e5]
- Updated dependencies [0ec5868]
- Updated dependencies [9cf58c2]
  - @delino/ownsand-protos@0.4.2
  - delino-i18n@0.1.6
  - delino-ui@0.0.5
  - delino-auth@0.0.4

## 0.3.5

### Patch Changes

- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.
- f76a9b0: Complete the message for a sandbox with too many labels: `invalid labels: must have at most 32 entries`.
- d94298e: Share the pending sign-in session check of the web consoles' sign-in callback through `delino-auth`. No behavior changes.
- Updated dependencies [81eca3a]
- Updated dependencies [acbbff1]
- Updated dependencies [d94298e]
  - delino-ui@0.0.4
  - @delino/ownsand-protos@0.4.1
  - delino-auth@0.0.3

## 0.3.4

### Patch Changes

- b9e374e: Address users formally ("您") in the Simplified Chinese consoles and app.
- 570a6bb: Address users formally ("usted") in the Spanish consoles, app and website.
- c2a81b3: Share the access token refresh failure handling of the web consoles through `delino-auth`. No behavior changes.
- Updated dependencies [c2a81b3]
  - delino-auth@0.0.2

## 0.3.3

### Patch Changes

- e0b21fd: Give every device in the sandbox **Device** filter a different label, also when a device name equals the label that the console generates for another device.
- cd01963: Keep **Unlink billing account** available to the owner when a refresh of the billing status fails temporarily.
- c594c56: Add `AgentVersionPolicy.revision`, an ordering token that the control plane increments when it changes the agent version policy, so the console keeps a newer policy with the same update time when a delayed save response arrives.
- da5ceee: Billing settings reads usage again after it sees an organization unlinked and then linked, so an admin no longer sees the previous billing account.
- ef292b9: Do not link a billing account that the latest account list no longer includes. The owner must choose an account from the refreshed list.
- 08ab358: Refresh the sandbox list when the reply to a sandbox create request is lost, so a sandbox that the service created is visible after you dismiss the dialog.
- a7ae26f: Hide "Try again" in the OwnSand console after a read is denied with `permission_denied`, because a retry cannot succeed.
- 37bd205: Show the template ID in the sandbox Source picker when two template names look the same.
- e6cc13e: Stop the OwnSand console from revoking an enrollment token that its latest loaded row shows as used or expired, and close the stale confirmation.
- f67f37a: Send no template create request after a complete snapshot list read omits the source, also before the form updates.
- db8509c: The sandbox page closes its delete confirmation when the sandbox ends and sends no delete request for an ended sandbox.
- 152186a: Leave organization checks the caller's current role again when the confirmation is submitted, so a caller who became the owner sends no request.
- 30a60d0: Make the console text easier to read in every language, and use the same term for the same thing on every page.
- Updated dependencies [f146801]
- Updated dependencies [52f0aab]
- Updated dependencies [a5d347b]
- Updated dependencies [8b0d814]
- Updated dependencies [1743a24]
- Updated dependencies [20ff96b]
- Updated dependencies [0954341]
- Updated dependencies [e6885d5]
- Updated dependencies [c594c56]
- Updated dependencies [f28f1a9]
  - delino-i18n@0.1.5
  - @delino/ownsand-protos@0.4.0

## 0.3.2

### Patch Changes

- efc5a97: Reject a `PUBLIC_LOGTO_APP_ID` that is not a valid OAuth client identifier (printable ASCII) during build and development validation.

## 0.3.1

### Patch Changes

- 8b118bc: Keep the API key, enrollment token and invitation secrets out of the console's shared mutation cache, so a secret exists only in the one-time display that requested it.
- ab9cdf7: Make the mock `DeleteTemplate` of the console return `invalid_argument` for an empty or non-UUID-v7 `template_id`, like the control plane, instead of `not_found`.
- ae8ea91: Show "Restore failed" as the end reason of a paused sandbox whose saved memory state could not be restored on its device.
- 5bb7e29: Fail the build or development server when `PUBLIC_LOGTO_SCOPES` contains an entry that is not a valid OAuth scope token.
- Updated dependencies [ae8ea91]
- Updated dependencies [0b61a62]
  - @delino/ownsand-protos@0.3.0
  - delino-i18n@0.1.4

## 0.3.0

### Minor Changes

- 2a3f37f: Add a **No maximum TTL** option to the Create sandbox dialog, and show "No limit" for the maximum TTL and the maximum deadline of a sandbox without one.

### Patch Changes

- Updated dependencies [340de9e]
- Updated dependencies [a1e9348]
- Updated dependencies [2a3f37f]
  - delino-i18n@0.1.3
  - @delino/ownsand-protos@0.2.0

## 0.2.2

### Patch Changes

- 06daf71: Link a console that runs on a `.delino.localhost` host to the local Delino Accounts, not to production.
- 716cf54: Show billing errors in the selected language of the console.
- 68602c5: Read the sandbox once after Pause or Resume fails with `unavailable`, so the detail page shows a state change that the control plane stored after the response and keeps the original error visible.
- 0997b9b: Use one Korean word, "기기", for devices everywhere in the console.

## 0.2.1

### Patch Changes

- 495614f: Give every eligible member a distinct label in the New owner picker and the ownership transfer confirmation, also when a member's display name equals the generated `Name (userId)` label of another member.
- 3225a36: Keep a failed access token refresh retryable when the identity provider answers with a structured HTTP 429 or 5xx response. The consoles no longer show the ended-session notice for a temporary outage. A rejected refresh token (`invalid_grant`, HTTP 400 or 401) and a missing refresh token still end the session.
- db48e9d: Keep the keyboard focus in the snapshot row when the Export button disappears after an export starts.
- 8e61b2b: Keep an uncertain sandbox create recoverable after the dialog is dismissed. The create dialog offers the earlier request, which a retry sends again with its original key.
- d70407b: Keep the session and offer a retry when the identity provider answers a token
  refresh with a JSON 429 or 5xx response. Before, the console asked the user to
  sign in again.
- 9369a85: Match the control plane's blank display-name rule in the mock API: keep a U+FEFF-only or U+FEFF-prefixed name, and report a U+0085-only name as missing.
- a851ba6: Show the device limits confirmation in the active language when the language changes while the save or its readback is still pending.
- 9d975ab: Round large device memory and snapshot or disk size labels from the exact int64 value, so values above 2^53 show the correct GiB or TiB figure.
- 9a99bca: Keep mock agent policy timestamps from moving backward after a clock correction.
- 9a99bca: Reset mock seeded billing usage at the UTC month boundary.
- 05eac2d: Make the mock API list linkable billing accounts by creation time and then account ID, like the Accounts service.
- c431cad: Show a field error for an empty or whitespace-only organization or template name instead of sending a create request.
- ea7382b: Add `Device.limits_revision`, an ordering token that the control plane increments when it changes the device limits, so the console keeps newer limits that a read observed when a delayed save response arrives.
- 7da2094: Keep the submitted device label in the locked Create a sandbox form while the device inventory changes.
- c0ba492: Close the sandbox delete confirmation without an error when a deadline read shows a pending deletion on an offline device.
- aa57698: Refresh the billing usage in Billing Settings when the UTC month changes while the view stays open. A failed refresh keeps the previous usage labeled with its own month.
- 1662638: Refresh the sandbox list right away when a delete that timed out is still in progress.
- 14912d2: Make the mock billing link return `invalid_argument` for an empty or malformed billing account ID and `permission_denied` for an account that the caller only views, like the control plane.
- 960db6f: Reject malformed invitation, enrollment token and API key IDs in the mock revocation handlers with `invalid_argument`, like the control plane.
- ee824d5: The OwnSand mock now returns `invalid_argument` for an empty or malformed `sandbox_id` or `snapshot_id` when it reads or changes a sandbox or a snapshot, like the control plane. A valid ID that names no record still returns `not_found`, and either hex case of a valid ID names the same record.
- 1921fc6: The OwnSand mock now rejects pause, resume and snapshot requests for a sandbox on a device that is not online. It returns `unavailable` and changes nothing, like the control plane.
- 3a7ac32: Show the error toast of a delayed direct action in the language that is active when the action fails, and keep an older authentication failure from showing the sign-in notice after a newer action failed for another reason.
- c523169: Recover the Sandboxes, Snapshots and Templates lists after the server rejects a Show more page token: Try again reloads the list from the first page instead of sending the rejected token again.
- 3c2306a: Move focus to the API Keys heading when a later list refresh removes the focused Revoke button.
- e033ff5: After a confirmed snapshot deletion, the console moves the focus to the Snapshots heading when a list refresh removes the Delete button after the dialog has finished closing. A focus that moved to another control stays there.
- 418cd6f: Translate visible API key name errors and the billing account choice error again when the console language changes.
- 58ee636: Show "The last refresh failed" when the refresh that restarts a list after a repeated continuation token fails with a transient error.
- aa08a86: Stop **Show more** on the sandbox list when a successful page repeats a continuation token that the loaded chain already used. The list keeps each loaded row once, shows an error notice with **Try again** that reads the list again from the first page, and pauses polling and automatic refresh while the repeated token stays.
- 4bb3d11: Show the member role change, snapshot export and agent version policy save success toasts in the language that is active when the request completes, not the language of the submit.
- f8a8400: Show the billing link success toast and the sandbox Pause, Resume and Take snapshot toasts in the language that is active when the request completes, not the language of the click.
- f263e16: Reject an empty or malformed organization ID in the console mock API with `invalid_argument`, like the control plane, instead of `not_found`.
- 48f6e7c: The OwnSand mock now rejects an empty or malformed source sandbox ID filter when it lists snapshots. It returns `invalid_argument` for `sandbox_id`, like the control plane. Omission, either hex case of a valid ID, and a valid ID that matches no snapshot return the same results as before.
- 5b44c4c: Reject an empty or malformed `source.snapshot_id` or `source.template_id` in the mock `CreateSandbox` with `invalid_argument` before the idempotency replay lookup and the source lookup, like the control plane.
- Updated dependencies [803b324]
- Updated dependencies [8104671]
- Updated dependencies [b966cba]
- Updated dependencies [0fc7b05]
- Updated dependencies [8fb89e6]
- Updated dependencies [4a0e3ee]
- Updated dependencies [ef9f7e9]
- Updated dependencies [bbac424]
- Updated dependencies [1dc9c1f]
- Updated dependencies [eebcd71]
- Updated dependencies [8e291da]
- Updated dependencies [7b666b0]
- Updated dependencies [81a5af6]
- Updated dependencies [eccaed2]
- Updated dependencies [ef53dc7]
- Updated dependencies [2840c38]
- Updated dependencies [7d8c30c]
- Updated dependencies [dc4ffe7]
- Updated dependencies [ae1a0a4]
- Updated dependencies [eebcd71]
- Updated dependencies [bf3a385]
- Updated dependencies [3f99754]
- Updated dependencies [33b9567]
- Updated dependencies [1196e1b]
- Updated dependencies [ab1741b]
- Updated dependencies [0869d1c]
- Updated dependencies [a825667]
- Updated dependencies [93a660a]
- Updated dependencies [cbd412f]
- Updated dependencies [cbd412f]
- Updated dependencies [49558bf]
- Updated dependencies [a171b4f]
- Updated dependencies [497093e]
- Updated dependencies [5acaaed]
- Updated dependencies [d353370]
- Updated dependencies [8ea7e99]
- Updated dependencies [de2fdf7]
- Updated dependencies [0d1e364]
- Updated dependencies [ea7382b]
- Updated dependencies [967ce1f]
- Updated dependencies [4985a07]
- Updated dependencies [5c24a31]
- Updated dependencies [5c24a31]
- Updated dependencies [ae1a0a4]
- Updated dependencies [ed0cdf7]
- Updated dependencies [b97298f]
- Updated dependencies [760806a]
- Updated dependencies [1f28367]
- Updated dependencies [9ccfe1f]
- Updated dependencies [8260c0c]
- Updated dependencies [fa4e462]
- Updated dependencies [fbefee0]
  - delino-i18n@0.1.2
  - delino-ui@0.0.3
  - @delino/ownsand-protos@0.1.0

## 0.2.0

### Minor Changes

- c07e027: Redesign the OwnSand console with the unified Delino Suite shell, grouped navigation, structured resource views, meters, and tabbed settings.

### Patch Changes

- 1389c03: Start Logto sign-in automatically when someone opens the app without a session. Keep manual retry and stay signed out after explicit sign-out.

## 0.1.1

### Patch Changes

- bf7d9ed: Block a device removal confirmation that is clicked after the query cache reports the device as removed and before the page renders that state.
- 0e29de0: Say that an owner or admin can change the agent version policy, and label the device details row as the supported guest OSes, in all eight languages.
- ffa527b: Keep a newer cached agent version policy when a delayed save response arrives.
- 7f1037e: Keep a removed device read-only when a delayed device limits save response arrives after the removal and the refresh fails.
- 5c44ae3: Label the sandbox detail device link with the device ID when the device reports a blank name, so a removed device no longer renders an empty link.
- eee6d05: Keep the block start of an overridden nonpaying mock billing account fixed so the suspension deadline arrives and pauses running sandboxes.
- 5780471: Check the live device inventory when the Create a sandbox dialog submits a new request with an explicit device, so a terminal list error or a complete inventory without the device that lands in the same batch as the click sends no request.
- 6bea69e: Show the template ID in the row, Delete button name and delete confirmation of templates whose names look the same.
- 061a3b7: Explain in the device removal text that an offline agent deletes its local data only when it reconnects within 1 year of the removal, and that an operator must run `ownsand-agent reset --yes` afterwards.
- 28aa9de: Explain on the Snapshots page that a macOS snapshot needs a device that supports its hardware model and that saved memory state is restored only on the original device.
- 120776c: Focus the sign-in heading when the keyboard leaves a page for the sign-in screen, so the keyboard position does not fall back to the top of the document.
- d84283b: Include the visible "Show more" text in the accessible names of the snapshot and template list buttons in German and Japanese, so speech-input users can activate them by saying the visible label.
- 540fb89: Keep the page the user went Back to when a sandbox create reply arrives before the route change renders.
- 11d8cf3: Start the German, Japanese and Korean accessible names of the snapshot and template row actions with the visible button text.
- 5ad5d2f: Name the billing usage table for the same UTC month as the cost label, so a refresh that keeps the previous usage across a month boundary no longer names the table for the current month, and use a name without a month when the response has no usable month.
- 0f7dd08: Match the billing account ID case-insensitively when the mock API links an organization to a billing account.
- 8823414: Match invitation, enrollment token and API key IDs case-insensitively when the mock API revokes them.
- efd8df7: Disable the Snapshots and Templates **Show more** buttons while a refresh waits for the network, so a click no longer joins the paused refresh.
- 7a5b15a: Keep the missing-device notice in the sandbox Device filter when a later device inventory refresh is pending, partial or failed after a complete inventory confirmed the absence.
- b581864: Make the mock `CreateSandbox` return `FAILED_PRECONDITION` for a Windows guest with outbound or omitted networking when the only compatible device is offline, instead of the retryable `UNAVAILABLE` error.
- 7e77c6b: Refresh the billing status of an organization after a billing rejection even when the failing request and the status read spell the organization ID in a different letter case.
- cc67a9f: Refresh the first device list read after a device removal so an older response cannot show the removed device again.
- d403f39: Refresh the sandbox lists when a delete that timed out turns out to have ended the sandbox.
- 4562f56: Reject leading and trailing control characters in mock display names, like the server.
- 7aae068: Reject invalid sandbox labels in the mock API with the control plane's `invalid labels` error.
- 001719c: Make the mock `CreateSandbox` reject a create that would push the allocated memory of a device above the maximum 64-bit value, before it changes any state.
- 83b179b: Keep a typed integer that is too large to parse in the sandbox TTL fields on Enter and blur, and show a field error instead of sending the previous value.
- efafa35: Offer a Try again action that restarts a list from its first page after the server rejects a continuation token.
- b1dfa2b: Move the keyboard focus to the Snapshots heading when the list refresh after a confirmed template deletion removes the Delete button that the dialog had already returned the focus to.
- 514c5b4: Return the stored lowercase organization ID from the mock API when a request names the organization in uppercase while it creates invitations, enrollment tokens and API keys or updates the agent version policy.
- 7432dbe: Show the current billing reason in the suspended banner without claiming how long the payment has been missing or the account has been unlinked.
- 5977255: Show the saved device limits, and the effective vCPU limit derived from them, when the device limits form becomes read-only after a role change or a device removal.
- 618aeb4: Stop a sandbox create replay that outlasts its idempotency reservation while the access token is prepared, and show the expired notice instead of sending it.
- 7fdbe18: Make the mock API validate and store organization, API key and template names exactly as sent, like the control plane.
- 8039c06: Store the source sandbox network mode in snapshots created by the mock API.
- 540fb89: Show the validation errors of the Create a sandbox dialog in the language that is active when they are shown.
- b596396: Use one Simplified Chinese term for sandbox in the OwnSand console.
- deef55f: Reject an empty or NUL-containing target user ID in the mock ownership transfer, member role update and member removal before the member lookup.
- cd3c739: Recheck the cached state of the source snapshot when submitting the Make a template form, so a snapshot that is no longer ready sends no request.
- fc448a6: Start no second sign-in while one is pending, so two sign-in recovery controls on one page share one attempt and its failure.
- 45a5ee9: Show the sign-in error on the callback page when the browser blocks `sessionStorage`, instead of leaving for the post-sign-in page, and drop the pending invitation secret.
- b7e5749: The Device filter of the sandbox list and the Device picker of the Create a sandbox dialog now end the option text with the full device ID when two or more devices show the same text. Before, same-named devices gave options that looked the same. The option value stays the device ID, and a later inventory page or refresh never changes the selected ID.
- 52afb2c: The API key and template name fields no longer use a native `maxLength`, which counted UTF-16 units of the untrimmed text. The console now trims the name and checks its UTF-8 byte length on submit. A padded 100-byte name is sent in full, a valid multibyte name is accepted, and a name above 100 bytes shows a field error and sends no request instead of being cut off silently.
- Updated dependencies [7e04cad]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [9ed3d9e]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [ebd9b31]
- Updated dependencies [e46a358]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [6556ba0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [6556ba0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [3ad4e24]
- Updated dependencies [2eb03c0]
- Updated dependencies [77523f3]
- Updated dependencies [53dcda2]
- Updated dependencies [2eb03c0]
- Updated dependencies [0249ea3]
- Updated dependencies [1c21145]
- Updated dependencies [29abac1]
- Updated dependencies [4f6f13a]
- Updated dependencies [7236339]
- Updated dependencies [d09790e]
- Updated dependencies [b534472]
- Updated dependencies [4440972]
- Updated dependencies [e2c5ebf]
- Updated dependencies [940be27]
- Updated dependencies [add9552]
- Updated dependencies [83b179b]
- Updated dependencies [19692d9]
- Updated dependencies [4e6a66f]
- Updated dependencies [5c00b1b]
- Updated dependencies [fa73456]
- Updated dependencies [66db4c1]
- Updated dependencies [4f6f13a]
- Updated dependencies [47aee38]
- Updated dependencies [baf6122]
- Updated dependencies [956d5f7]
- Updated dependencies [de96a39]
- Updated dependencies [3291d2f]
  - delino-i18n@0.1.1
  - delino-ui@0.0.2

## 0.1.0

### Minor Changes

- c29c655: Show the billing banner of blocked and suspended organizations to every member, the linked billing account, balance and this month's usage to owners and admins, and let the owner link and unlink a billing account from the organization settings. The OwnSand CLI shows billing, the SDK stops retrying billing errors, and the sandrun API ships with them.
- 7e05aea: Show the apps in Korean, Japanese, Simplified Chinese, Spanish, French, German and Brazilian Portuguese in addition to English. Delino Site and Delino Docs serve each language under `/<lang>/` and keep English at the existing routes. Delino Accounts, the OwnSand console and the SandRun console select the stored language or the best match for the browser languages, and show a language menu on every page.

### Patch Changes

- c69c9fc: The global link rules (`a`, `a:hover`, `a:focus-visible`) now skip anchors that render a `delino-ui` Button (`a:where(:not(.dui-button))`, which keeps the specificity of the plain rules, so one-class link rules such as `.list-link` and `.button-link` still win). Before, the "Open billing" toast action in the OwnSand console took the link color on the accent background, so its text was unreadable (the same color in light mode). It now shows white text on the accent background in light and dark mode, and other links keep the link color and the hover underline. The `delino-accounts` stylesheet has the same fix, but it has no Button rendered as a link at this commit, so its effect there is covered by a stylesheet test only.
- abc65e1: Cap the Select popup at the viewport width minus 16px, even when the trigger is wider.
- 2c4f969: Clear the sign-in notice of a direct action when a later action on the same page succeeds. The newest completed action decides the notice, and a completion from an earlier visit has no effect.
- 199a696: Clear old sign-in session data after a successful Logto return so revisiting the callback takes users to the intended page.
- a4dd0bc: Clear the pending ownership transfer when a complete member refresh removes the selected candidate.
- 1389cb7: Close the Link dialog when billing status confirms that the organization has a linked account.
- 28ba7f0: Dismiss the invitation revoke confirmation when a complete refresh shows the invitation is no longer pending.
- 939897c: Close revoke, remove and transfer confirmations when their lists return a terminal refresh error. In Settings, hide the New owner picker until the member list recovers and require a new selection.
- 1f09585: Show a completion message only when the pause or resume response confirms the sandbox reached the requested state.
- 428a3c1: Revoking a pending enrollment token or a pending invitation now opens a confirmation dialog first, like revoking an API key. Cancel comes first and has the focus, and no request is sent until the user confirms. A failed revoke keeps the dialog open with its error notice, and a second confirmation retries it; the failure is no longer shown as a toast. The success toasts are unchanged.
- 8763f76: Show the sign-in configuration notice on the `/callback` route of a console build without a Logto registration, instead of a blank page.
- 8154b6c: Delete the pending invitation secret when the user leaves the invitation flow with browser Back or Forward, as already happens for in-console links.
- 6550e47: Disable the confirm button of a confirmation dialog while its request runs, so a double click sends the action once, and apply the result of a request only to the opening that sent it, so a late success no longer closes the next confirmation and a late failure no longer shows its error on it.
- bd903e6: Clear the error notice of a confirmation dialog when it opens again or when the action is retried, so a failed action no longer shows its error on the next target.
- 9a06461: The device limits form rejects a vCPU limit that is not a whole number from 0 to 2147483647 with a field error on the vCPU limit and a toast, and sends no request. Before, the request serializer failed and the form showed only the generic error.
- b6d9089: Drop the invitation secret that an earlier link left in `sessionStorage` when a new invitation link opens, so a later load without a fragment no longer accepts the earlier invitation.
- 44d03d9: Show the exact allocated vCPUs of a device, including totals above 2147483647, from the new 64-bit allocation field, and fall back to the 32-bit count when the server does not send it.
- 402b806: Show the exact effective vCPU limit of a device, including limits above 2147483647, from the new 64-bit field.
- b593a8e: Each opening of a form dialog now has its own submission state. After a dismissal, a new opening starts without a pending or error state, and a late result of an earlier request no longer shows an error in it, closes it, opens a secret, token or link dialog, navigates away, or clears the pending state of the new request. The lists still refresh after such a request succeeds.
- 78e2304: Clear the error notice of a form dialog when it opens again, so a request that fails after the dialog was closed no longer shows its error on the next opening.
- 3a1c473: Show the Page not found screen for an organization path whose section name matches an object property, such as `/orgs/<id>/constructor`, instead of an empty page.
- 4a9f51f: Show the sign-in configuration notice on the invitation page of a console build without a Logto registration, instead of a "Sign in to accept" button that cannot sign the user in and stores the invitation secret.
- d93a1b0: Keep the stored invitation secret of a newer link when the accept request of an earlier link settles: only the request of the invitation that the page still shows deletes the stored copy, so the sign-in return still accepts the newer invitation.
- 4a7efa5: Keep sandbox labels whose key is `__proto__` when creating a sandbox.
- b593a8e: A device removal, organization deletion or self-removal that succeeds after its confirmation dialog was dismissed no longer redirects the console or adds a history entry. The redirect now happens only while the confirmation that sent the request is still open, and the cache refresh still runs.
- d81400f: The API keys page now reads every page of the key list, so an administrator can reach and revoke a key that the control plane lists after the first 200. Before, the page showed only the first page.
- d81400f: The enrollment tokens page now reads every page of the token list, so an administrator can reach and revoke a token that the control plane lists after the first 200. Before, the page showed only the first page.
- 15a4a1e: Follow the continuation tokens of the organization list so that the organization list and the organization switcher show every organization of the user, not only the first page. A failed later page shows an incomplete-list notice with a retry.
- e06aa21: List every member of an organization on the Members page and in the New owner picker of the ownership transfer. The console now follows the next page token of `ListMembers` until a response has none, so a member after the first 200 is listed and can be chosen as the new owner. It shows a retry notice when a later page fails to load.
- 26410b7: Request the first 200 organizations on the organization list and in the organization switcher instead of the control plane default of 50, so the 51st and later organizations are visible.
- ba7279f: Stop the endless re-rendering of the console after sign-in with Logto: a page that requested an access token no longer unmounts itself and mounts again in a loop.
- 9d7e064: Show the Page not found screen for a console path with a malformed percent escape, such as `/orgs/%/sandboxes`, instead of crashing the app with a `URIError`.
- 4f98f60: Make the mock API treat a `CreateSandbox` request as one request when its organization, idempotency key, placement device or snapshot and template IDs differ only in hex case, so a replay returns the first sandbox instead of creating another one, and a replay with other parameters fails with `AlreadyExists`.
- 7454583: Make the mock API reject `AcceptInvitation` for an invitation at or after its expiry time with `NotFound`, like an unknown secret and before the already-a-member check, and leave the invitation pending and the memberships unchanged.
- dd48528: Hide expired, accepted, and revoked invitations from the mock console's pending invitation list.
- 7454583: Make the mock API reject `TransferOwnership` to the caller with `InvalidArgument`, after the owner check and before any change, so the billing link is no longer removed by a transfer that changes no owner.
- 7bdde0f: Stop organization pages from scrolling the document sideways on screens 760 px wide or narrower: the section list now scrolls inside itself.
- b593a8e: Creating an organization now closes the dialog and opens the new organization as soon as the create request succeeds. The console no longer waits for the organization list to refetch first, and the list and the switcher still refresh in the background.
- b593a8e: Creating a sandbox now closes the dialog and opens the new sandbox as soon as the create request succeeds. The console no longer waits for the sandbox list to refetch first, and the list still refreshes in the background.
- 31c40f3: Use one normalized decision for the mock mode, so a padded `PUBLIC_OWNSAND_MOCK_API` value such as `true` selects both the mock sign-in and the in-browser mock API instead of mock sign-in with the real API transport.
- f226b43: Keep every valid user label, including `mock-idempotency-key`, on sandboxes in the mock API, and fail a reused create idempotency key with other parameters like the real API.
- 4a9f51f: Refresh the organization and member lists after the user accepts an invitation, so the organization switcher of the new organization lists it even when the list was fetched less than 10 seconds before.
- c0ffee9: Reject an empty port in the API origin or Logto endpoint during console startup and builds. The error names the variable to correct.
- 2ab8e7b: Reject `PUBLIC_OWNSAND_MOCK_API=true` before compilation in every build whose resolved Rsbuild mode is production, also when the build inherits another `NODE_ENV`, so a production bundle no longer fails in the browser.
- b6c53c0: Reject a `PUBLIC_API_ORIGIN` or `PUBLIC_LOGTO_ENDPOINT` whose written form is not `scheme://host[:port][/]`, because the URL parser accepts other slash counts after the scheme and resolves dot segments, which hid a path (`https:///host/a/..`) behind a bare origin.
- b593a8e: The create sandbox form now shows a Labels field error when a label key or value contains a U+0000 character, and sends no request until it is removed. The control plane rejects such a label, so the form no longer sends it.
- 75c3fbb: The OwnSand API adds the strict `ReplaceDeviceLimits` RPC. It replaces all four limits together, requires all four fields, and preserves an explicit zero for vCPU, memory, or disk.

  The `ownsand device set-limits` command and the console's device settings use this RPC to save limits. The console reports missing limits before sending a request. The generated TypeScript bindings expose `ReplaceDeviceLimits` on `DeviceService`.

- 83bf068: Close the Delete confirmation of a sandbox when its page shows a full error, so a successful Retry no longer reopens the confirmation.
- 63685f4: After a transient **Show more** failure, the sandbox list keeps its loaded rows. When the inline **Try again** button is available, it requests the same page. A terminal error replaces the list and **Show more** with the full error notice.
- cc9a1af: Show the name of a template on the Source row of the sandbox page (`Template <name>`, with the template ID in its title) and a snapshot as its short ID instead of the full 36-character ID. While the template list loads or fails, or when it does not hold the template, the row shows the short template ID without a loading state, an error notice or a retry.
- 62dc982: Show a localized sign-in message and a retry button when the browser blocks local storage during startup.
- dbfeba9: Accept one save at a time in the agent version policy form and the device limits form. The save button and the fields stay disabled until the save and its refetch have settled, so a second submit cannot start and the refetch cannot erase an edit made after the submit. A failed save keeps the draft and re-enables the form.
- 819cf53: Show a positive sandbox TTL below one second, such as an idle TTL of 500 ms, as a duration in milliseconds (for example `500 ms`, or `<1 ms` below one millisecond) in the Idle TTL and Maximum TTL rows of the sandbox page, instead of `0 s`. A missing TTL still shows `—`, an exact zero shows `0 s`, and whole-second values are unchanged.
- fea0845: The organization owner can now unlink the billing account on the Billing settings page while the usage is loading or has failed to load. Before, the "Unlink billing account" button appeared only after the usage loaded. The confirmation then has the title "Unlink the billing account?", and the usage "Try again" button stays. Admins and owners without a linked billing account still have no unlink action.
- 2ab8e7b: Fail the build or development server when `PUBLIC_LOGTO_ENDPOINT` is set to a value that is not a valid origin, also when `PUBLIC_LOGTO_APP_ID` is missing or blank, instead of showing that sign-in is not configured.
- 9f5fbee: Wrap an unbroken name of up to 100 characters inside list rows and the organization name of the side navigation, so a long organization, template or API key name no longer covers the row actions or the role badge or widens the page at 761 to 800 px and wider.
- 28e90a9: The Device select of the Create sandbox dialog now shows the state of each device, for example `build-box-1 (Online)` and `studio-mac (Offline)`, in the list and in the trigger. When a create fails with `Unavailable` for a selected device that the loaded device list shows as offline, the dialog names that device and says that the sandbox cannot start on it, instead of the general "OwnSand is not available right now" text. Every other `Unavailable` error keeps the general text.
- 5c1bb3e: Keep fractional number input drafts entered with an alternate decimal dot so forms can validate them after Enter or blur.
- ea853de: Describe the prefilled idle and maximum sandbox time limits in the create dialog instead of claiming that no default TTL exists.
- dbe5e88: Discard open billing link and unlink dialogs when the caller loses ownership of the organization.
- d1dbf7e: Dismiss the Leave organization confirmation when an organization refresh makes the caller the owner.
- 246bc56: Show the key prefix in OwnSand revoke confirmations and show the full key ID when active keys share a name and prefix.
- dbe5e88: Show the billing account ID when link options have identical names and roles.
- 52732e0: Show full user IDs for members who share a label in the ownership transfer picker and confirmation.
- b40446e: Show full snapshot IDs in the Create a sandbox source picker when abbreviated labels match.
- 8532015: Focus the enabled autofocus field when a disabled field comes before it in a dialog. An autofocus field also receives focus when a form reveals it inside an open dialog.
- 395c190: Fix the French vCPU overcommit explanation spelling.
- 63d1a0c: Keep typed zero values in the OwnSand sandbox vCPU and disk fields so the form can show an error before sending a create request.
- 4ed935b: Start the Simplified Chinese accessible name of the snapshot "Create template" button with its visible text.
- 428a3c1: The one-time secret dialogs (enrollment token, API key and invitation link) now open with the focus on "Copy" and not on "Done". Pressing Enter or Space right after the dialog opens copies the secret and keeps the dialog open, so a keyboard user no longer closes it before the secret is copied. One Tab moves to "Done"; "Done", Escape and a click outside still close the dialog. The order of the buttons does not change.
- 0c49df1: Focus the first eligible `autoFocus` field when an AlertDialog, Drawer or Popover opens. An inert marked field no longer hides a later eligible field, and a close button that comes first no longer takes focus from a marked field in a Popover.
- 428a3c1: After a confirmed action removes the button that opened a dialog (removing a member, revoking an invitation or an API key, transferring ownership) or navigates to another page (deleting or creating an organization), the keyboard focus now moves to the page heading instead of falling back to the page body. A dialog that closes with Escape or Cancel still returns the focus to its button. Page headings are focus targets only and are not in the Tab order. The focus is never taken from an element that already holds it, and the first render does not move it.
- 0912ce9: Move the keyboard focus to the Settings heading after an ownership transfer removes the owner section, even when the role refresh finishes before the dialog closes. A control that you focused keeps the focus.
- a55bf7f: Disable Link when the billing account options are hidden. After a refresh, require a new selection if the chosen account is no longer available.
- 07abef3: Keep an OwnSand billing unlink confirmation tied to the linked account selected when the dialog opens. The OwnSand protocol bindings add the optional expected billing account ID on the unlink request and the billing account ID on the owner view.
- 55516fc: Hide Show more when a terminal sandbox page error replaces the list.
- 99f3a7e: Hide the billing banner when a status refresh reports that the organization is unavailable to the caller or the session has ended. Keep the last loaded banner during a temporary refresh failure.
- 780cf53: Show the user ID when members share a display name. Include the same ID in the Remove button's accessible name and the confirmation title.
- 9789b67: Stay on the current page when an earlier invitation acceptance succeeds after the user opened another invitation link or left the invitation page.
- e70dd20: Show the error and keep the "Accept invitation" button after a failed invitation acceptance, so that the user can try again with the same link instead of seeing the missing-link screen.
- 1cba492: Keep the latest language choice when a catalog is still loading.
- 8a867e4: Keep the page that the user returned to with Back when a sign-in callback completes late. Only a callback that is still the current visit navigates on.
- cf56eb5: Keep loaded sandbox rows and the continuation retry visible when a later page fails. Resume polling after a successful retry if a sandbox is still creating or deleting.
- e00e3db: Announce when an async button is still pending in the selected app language.
- ca4fdf5: Localize the toast landmark in OwnSand, SandRun, and SandCrew.
- d617818: Start the German, Japanese and Korean accessible names of the member, invitation, API key and enrollment token row actions with the visible action text.
- 308b0c6: Reject control characters in organization, API key and template names in the mock API, as the server does.
- 5c8e1d0: The in-browser mock API now lists an unused, unrevoked enrollment token as expired at and after its expiry time, as the control plane does. The Enrollment tokens page shows the row as Expired and no longer offers Revoke for it. Used and revoked tokens keep their state.
- 5c8e1d0: The in-browser mock API now returns an already revoked enrollment token unchanged when it is revoked again, as the control plane does, instead of failing with `failed_precondition`. A used token still fails with `failed_precondition`.
- 5c8e1d0: The in-browser mock API now rejects an omitted, unspecified, unknown or owner role in `UpdateMemberRole` with `invalid_argument` before it looks up the member, as the control plane does. A valid role for the current owner still fails with `permission_denied`.
- 0a0c060: Honor fractional enrollment token TTLs in the mock API. Store the exact expiry for valid TTLs up to 24 hours and reject invalid TTLs before creating a token.
- 428a3c1: The repeated row buttons of the snapshot, template, enrollment token, API key, member and invitation lists now have an accessible name that starts with the visible text and adds the row's visible identifier, for example `Delete snapshot 0193a000…00b1` and `Revoke API key ci-key (osk_1234)`. The snapshot delete confirmation title now names the snapshot (`Delete the snapshot 0193a000…00b1?`). Visible text, buttons, requests and focus are unchanged.
- e890ffc: Match sandbox and device filter UUIDs case-insensitively in the mock sandbox API.
- 0bd479b: Let users accept a different invitation in the same tab while an earlier acceptance request is pending.
- 60e2c04: Trim surrounding whitespace from the configured API origin and use the default when the setting contains only whitespace.
- ad6146d: Explain that blocked or suspended billing prevents device enrollment even with an existing enrollment token.
- 07d3b5d: Keep keyboard focus on the current control when the billing account list refreshes. If the focused account disappears, move focus to the selected or first remaining account.
- 7ed8843: Close billing link and unlink dialogs when the billing status refresh fails with a terminal error. Require a fresh opening after recovery.

  Refresh sandbox details and lists after an organization links a billing account.

- a015efd: Keep the sandbox create retry window within 24 hours when the browser clock moves backward. Once the window ends, the console blocks retries and directs users to check the sandbox list.
- 7c80c59: The sign-in callback route no longer renders an empty page when no Logto sign-in is in progress: it now replaces the address with the organization list, or with the invitation page when a pending invitation secret exists. A real sign-in redirect still completes first and navigates after the code exchange.
- 7c80c59: The console now deletes the pending invitation secret from `sessionStorage` when it loads at a route outside the invitation flow, when the Logto sign-in callback fails and when the user signs out. Before, only in-console navigation deleted it, so a later sign-in could return to an abandoned invitation.
- 1ff69d5: Check the vCPU, memory and disk ranges of the create sandbox dialog before the request. A vCPU count above 2147483647, or a memory or disk value above 9007199254740991, now shows a field error and sends nothing, instead of a generic error notice or a rounded value.
- fed5ba8: Close the device removal confirmation when a refresh removes permission to submit it.
- c7d4f75: Keep the stored memory and disk limits of a device exact when another limit is saved. The device page now edits the memory and disk limits as whole numbers of the full `int64` range and rejects a negative, decimal or out-of-range value with a field error.
- 18cbeab: Preserve exact whole-number memory values when creating an OwnSand sandbox. Show a field error for oversized input before sending the create request.
- 3831c8b: Wait for an explicit retry after a later page of the organization list fails: a window focus, a reconnect or a new view of the list no longer requests the failed page again, and the loaded organizations and the incomplete-list notice stay until the user retries.
- 515427b: Fix the console byte sizes that showed as `1024.0 KiB`, `1024.0 MiB` or `1024.0 GiB`. A size that rounds to 1024.0 at one decimal now shows in the next unit, for example `1.0 MiB` for 1,048,575 bytes.
- 71403a1: Prevent repeat submissions from a member's role selector while the update or roster refresh is pending.
- 2de8f0b: Keep an unparseable vCPU or disk draft in the sandbox create form and the device vCPU limit field, show the field error and send no request until the value is corrected.
- b860acb: Removing a device now also refreshes the sandbox and snapshot lists, so the console no longer shows the device's sandboxes as running or lists the snapshots and templates that were deleted with it. Creating or deleting a sandbox now also refreshes the device queries, so the device list shows the current allocation.
- 04bf121: Keep loaded organizations visible when a refresh fails temporarily. Show a retry above the list and clear the notice after a successful refresh.
- 8279f08: A failed background refetch of loaded data no longer replaces the page, the organization navigation, open dialogs and typed values with a full-page error. The console keeps the loaded content and shows a "The last refresh failed" notice with "Try again" for transient errors, and the next successful fetch clears it. A failed first load and the terminal errors `not_found`, `permission_denied` and `unauthenticated` still show the full-page error.
- b860acb: Leaving an organization or deleting one no longer shows the "It was not found, or you no longer have access to it." notice before the console returns to the organization list. The console now navigates first and refreshes its cache afterwards.
- c7d4f75: Keep a typed Memory value in the create sandbox form: a value such as 1000 is no longer snapped to the next multiple of 256 on Enter or blur. The arrow keys and the buttons move by 1, and Shift moves by 256.
- 01d844a: Make the mock control plane treat an explicit sandbox device as an exclusive selection: an unknown device fails with `not_found` and an offline device with `unavailable`, instead of the sandbox running on another device.
- 2a94100: Make the mock control plane of the console place a new sandbox only on a device that advertises the guest OS of the source and has built the requested base image, and keep the guest OS of a base image, a snapshot or a template on the sandbox and its snapshot instead of always using Linux.
- 9f00f98: Make the mock API page `ListSandboxes` and `ListSnapshots` like the control plane and filter `ListSnapshots` by `device_id`. The mock now lists in ascending ID order with 50 rows by default and at most 200, returns a token after every full page, and fails with `invalid_argument` for a negative page size or a malformed page token. Its page tokens now use the opaque control plane form, so a token that names a deleted row keeps working. The Sandboxes page "Show more" works against the mock, and a created sandbox is listed last.
- 51e40e5: The console no longer offers "Try again" for a `not_found` or `invalid_argument` error, for example on an unknown device, sandbox or organization. The organization failure notice now always has a "Go to your organizations" link, beside "Try again" when the error is retryable. When the route organization is not in a complete organization list, the top bar switcher shows "Choose an organization" instead of the raw organization ID.
- fbaebc7: Load every page of devices in the Devices table and the sandbox device pickers.
- 577dfdf: Reject a backslash in `PUBLIC_API_ORIGIN` and `PUBLIC_LOGTO_ENDPOINT`, because the URL parser reads a backslash as a path separator and would otherwise accept a hidden path as a bare origin.
- 2a053c3: Show an error when memory is zero in the sandbox create form. Keep the dialog open and block creation until the user corrects the value.
- 7b31d1c: Show a field error when a sandbox disk exceeds 8589934591 GiB.
- b9ab0aa: The console now shows an alert when sign-in fails before the redirect starts, for example when the Logto tenant is unreachable. It appears on the signed-out screen, next to "Sign in to accept" and next to the "Sign in with Delino" button of an ended-session notice. Before, these showed nothing. The button stays usable, the pending invitation secret is kept for the retry, and the next attempt clears the alert.
- 0989c66: Offer "Sign in with Delino" instead of "Try again" in the error notice when a request fails with `unauthenticated`, for example after the Logto session ended and the token request fails. On the invitation page the sign-in keeps the pending invitation secret.
- 1b57987: Offer sign-in when a direct action fails because the session ended. Prevent repeated sign-in attempts while a recovery button is pending.
- 1ff69d5: Show the last characters of the snapshot id and its creation time in the snapshot options of the create sandbox dialog, so that snapshots created within the same minute no longer have the same label.
- e577530: The sandbox and device tables now sit in a named scroll region ("Sandbox list" and "Device list", `role="region"` with `tabindex="0"`). A keyboard user can focus the region with `Tab` and scroll a table that is wider than its column with the arrow keys; the region shows the same 2 px focus ring as a link for keyboard focus and no ring for a mouse click. The columns and the billing usage table are unchanged, and the loading, empty and error states render no region.
- b9ab0aa: The callback page now shows the sign-in error notice when the stored Logto sign-in session cannot be read (text that is not JSON, or an object without a string `redirectUri`, `codeVerifier` and `state`). It stays on `/callback` and removes the pending invitation secret. Before, the page stayed blank, kept the secret and raised an unhandled rejection from the Logto SDK.
- f4fcac4: Return the control plane's errors for empty and unknown member IDs in the console mock's member removal API.
- 8f9e747: Show newly created API keys, enrollment tokens and invitation links while their lists refresh. Restart a pending first invitation request after creation so the new invitation can be revoked from the list.
- 3648b08: Return to the Devices list after a successful removal while the device detail refresh runs in the background.
- 1912de3: Keep the device vCPU limit formatted in the selected language when the language changes.
- 5de21c8: Keep the current page and browser history when a device removal finishes after its confirmation unmounts.
- 189c2be: Dismiss a member removal confirmation when the organization roster shows that the member can no longer be removed.
- 5d50914: Show a field error when a new organization name exceeds 100 UTF-8 bytes. Apply the same limit to organization, API key and template creation in the mock API.
- e6583bf: Show full snapshot IDs in rows, action names, and delete confirmations when their abbreviated IDs match.
- 3150fa7: Keep typed fractions in sandbox resource fields and the device vCPU limit so the console can show the whole-number error before sending a request.
- 324110f: Hide the previous billing account's usage after a relink. Show the current account's usage when it loads.
- 449660e: Hide the organization switcher when a refresh reports that the list was not found, access was denied, or the session expired. Restore the switcher after a successful refresh.
- 6766c3c: Update visible validation messages in the invitation, agent version policy and device limits forms when the console language changes. Keep the entered values.
- 29bd2fc: Show a link to Organizations when an invitation acceptance succeeds without an organization ID.
- 5cbb350: Keep the invitation when "Try again" follows a blocked local storage read, so the reloaded page continues the same invitation.
- 9ff51b3: Keep the role picker and Remove button visible when a member has a long name.
- 7e0db82: Keep invitation acceptance pending when the user opens another invitation and then returns to the first link.
- 1a09524: Keep language selection order when switching organizations so an earlier catalog failure cannot show a stale retry notification.
- 37ea5d0: Wait for the signed-in user's ID before allowing admins and members to leave an organization.
- d97f49d: Fix member removal in browsers without `Array.prototype.toReversed`. Include the user ID in the accessible name of each role selector for members who share a display name.
- dde62e6: Show when the selected sandbox filter refers to a device no longer in the inventory. Keep the device filter available for ended sandbox history.
- 0259ee8: Show the selected organization name when the URL uses uppercase or mixed-case UUIDs.
- 37d9be7: Keep the latest invitation when you open another invitation link in the same tab while sign-in is preparing. After sign-in, select **Accept invitation** to accept the latest invitation.
- 438f95c: Recover the original sandbox when a create response is lost. The console keeps the submitted values read-only and limits retries to the original request's 24-hour window.
- 92bef7f: Reject malformed API origins and Logto endpoints during console builds and development server startup. The error identifies the configuration variable and omits its value.
- 06a9bc3: Refresh the organization list and switcher after joining or creating an organization, even if the first page is still loading.
- 7d1099d: Show a retryable error when a sandbox or device reply omits its detail. Keep the last loaded detail visible if a refresh returns an empty reply.
- 6828a9b: Show the full record ID when pending enrollment tokens or invitations share a prefix so each Revoke action identifies its target.
- 6ae34fb: Refresh sandbox status after a delete deadline. Refresh device allocation when the sandbox detail or list confirms that deletion has finished.
- cfdad43: Load the next sandbox page when Show more or Try again is clicked during a background refresh.
- c96a7fa: Show the sign-in failure message only when sign-in fails.
- 932a480: Keep snapshot IDs, statuses, and source links readable on narrow screens by moving the actions below the details and letting the buttons wrap.
- 988f8ff: Show snapshots and templates beyond the first page in management and sandbox creation.
- 4ae44a7: Block sandbox creation when the selected device disappears from the picker. Keep the form values and let the user choose placement again.
- 383f63a: Stop automatic list pagination when a refresh returns a terminal error. When a refresh succeeds, resume paging with the token from the new response.
- 49d526f: Suppress language load failure toasts for choices that the user has replaced. If the latest choice fails, show retry guidance and keep the active language.
- af4acfb: Show the short template ID in sandbox details when the template lookup fails. Restore the template name when a later lookup succeeds.
- 9f79f75: Block template creation when the snapshot list confirms that the source is unavailable. Keep the draft name while the list refreshes.
- ffc1c66: Keep unreachable sandboxes visible when the console does not recognize their last-known state.
- 83b6223: Keep member rows read-only until the console knows the signed-in user's ID.
- 3674979: Wrap long device names on the detail page so the full name fits on narrow screens.
- 8fd3623: Wrap long labels on the sandbox detail page so the full label stays readable on narrow screens.
- 625af51: Load every page of pending invitations so owners and admins can revoke invitations beyond the first 200.
- 6b08016: Pause running mock sandboxes when a non-paying organization passes the billing suspension deadline.
- 4413369: Keep unsaved agent version policy edits when Settings refreshes the policy.
- 808254d: Preserve repeated leading slashes when clearing invitation fragments and SandRun GitHub setup queries.
- d2e406c: Keep a newer invitation link available when an earlier acceptance finishes before the browser processes the new link.
- c0e133b: Restore focus to the button that opened an alert dialog or drawer containing an autofocus field. Autofocus also works for fields beside a closed dialog.
- a5cbd99: The device page now keeps the device limits that you edited but did not save when the device is refreshed. A refresh that returns changed limits updates only the fields that you did not edit, and the next save sends all four values as shown. A saved edit is cleared, and a failed save keeps the draft for a retry.
- 1652081: Hide loaded rows and choices when a later page reports an ended session, lost access, or a missing resource. Keep the option to retry transient page failures.
- c60ce69: The API key revoke, enrollment token revoke and ownership transfer confirmations now read the current list cache when the user confirms. A list error or roster change that reaches the cache before React renders the open dialog no longer lets a stale confirmation send its request. A terminal list error, or a transfer target that the roster no longer lists as an eligible member, closes the confirmation without a request and discards the selection. A transient error still lets the confirmation submit.
- 920b85a: Offer a retry when a `GetOrganization` reply omits the organization instead of crashing the organization shell. A refresh of a loaded organization keeps the shell and shows the refresh notice.
- 6137313: Show the selected sandbox state in the "Show ended sandboxes" checkbox. A Deleted or Failed filter shows it checked, and any explicit state locks it. All states restores the saved preference.
- a3df080: Refresh the billing banner when billing rejects a request while the first billing status read is still pending.
- 29ae182: Update the selected option label when its text changes while the Select list is closed.
- 55def55: Refresh API keys and enrollment tokens immediately after creation, even when the first list request is still pending.
- 062a8e2: Refresh billing usage when billing status reports a different linked account.
- 3af8ec7: Complete snapshot and template actions while the lists refresh. Refresh an open Source picker after template creation so the new template appears.
- 4f0b5b0: Refresh the Templates list after creation even if its first request is still loading.
- b2b3dd6: Refresh the sandbox list with a new request when a sandbox is created during the first load.
- 391912a: Cancel uncached snapshot and template list reads before refreshing them after a template deletion, snapshot deletion or snapshot export, so an older response cannot replace the result of the write.
- 80c868a: Reject sandbox creation with missing or invalid resources in the mock API, as the real API does.
- 5403c60: Keep typed negative vCPU limits through blur and Enter so the device form can show the range error before saving. An explicit zero remains valid.
- 7df2911: Show a field error when a typed sandbox TTL is outside the allowed range. Keep the create dialog open so the user can correct the value.
- d340948: Use the number field's locale fallback when validating drafts under a page language tag that Intl cannot use. Fractional text stays available for validation on Enter, blur, and form submission.
- da0d8d3: Resolve the device name on the sandbox detail page by device id, so a device beyond the first device list page shows its name.
- fa3cc17: Keep saved device limits visible if the console cannot refresh the device after a save. A subsequent save uses the confirmed limits for fields the user did not edit.
- 21efea9: Keep a typed or pasted negative memory value in the create sandbox dialog so submitting it shows a validation error instead of sending a raised value.
- dec338f: Keep the sandbox list continuation retry available when the window regains focus or the network reconnects.
- 7b11603: Show a failed shared sign-out on the signed-out screen with a retry action, and report a transient access token refresh failure as unavailable so that the console keeps loaded data and retries instead of asking the user to sign in again.
- 767c9fb: Return focus to the opener when a dialog with an autofocused input closes.
- 1202cd0: Keep the sandbox creation dialog open when the response lacks a usable sandbox ID. Retry with the original request to recover a sandbox that was already created.
- 04b1981: Keep late invitation acceptance results from changing the page after the user leaves the invitation route.
- 5f88a90: `SelectOption` now shows the text of interpolated children (for example `{os} base image`) in the trigger and in the option list instead of the raw option value, and accepts an explicit `label` that overrides the children text. An option without text still shows its value. The OwnSand Create sandbox Source select shows the readable names on every open.
- d0a3339: Show a nonempty `SelectOption` label in both the list and the selected trigger. When the label is omitted and the child text is blank, show the option value in both places.
- dcaf135: Show a retry in ownership settings when the member roster fails to load or refresh. Keep cached eligible choices available after a transient refresh failure.
- 00ecac4: Offer sign-in, and no retry, when the replay of an unconfirmed sandbox create is unauthenticated.
- b7c7d75: Skip inert autofocus fields when a dialog opens so the first eligible marked field receives focus.
- 13ffe6f: Skip the `LinkBillingAccount` request when the cached billing status already reports the organization as linked at submit time.
- e341345: Stack the agent update modes on narrow Settings screens so long localized labels fit at 320 px.
- 4cd089b: Stop list paging when a continuation token repeats. Keep loaded rows visible and let users retry from the first page.
- 45093e7: Stop polling a settling sandbox on the list and detail pages after a not-found, permission-denied or unauthenticated refresh error. A retry that restores the sandbox resumes polling.
- 524e7bd: Use English plural rules when a translated plural group falls back to English.
- fb0725e: Keep the organization creation form open when the response lacks a valid organization ID. Check the refreshed organization list before trying again.
- cfaa094: Wrap a dialog title that has a word without spaces (for example a 100-character organization, template or API key name) inside the dialog panel instead of widening the panel, and keep the select option list inside the viewport by capping its width at the viewport minus 16px and wrapping long option names.
- 5bdb3d9: Keep toast messages and controls visible on narrow screens. Long labels wrap within the toast, and controls move to later rows when they need more room.
- Updated dependencies [b6a690e]
- Updated dependencies [fcf4ad0]
- Updated dependencies [cd8c04d]
- Updated dependencies [abc65e1]
- Updated dependencies [44d03d9]
- Updated dependencies [75c3fbb]
- Updated dependencies [db22787]
- Updated dependencies [37202d5]
- Updated dependencies [86e0e4d]
- Updated dependencies [d3ee340]
- Updated dependencies [848d701]
- Updated dependencies [75df024]
- Updated dependencies [d49a1b2]
- Updated dependencies [5d0a37d]
- Updated dependencies [17ccc0f]
- Updated dependencies [5c1bb3e]
- Updated dependencies [f044103]
- Updated dependencies [04632d9]
- Updated dependencies [037d54c]
- Updated dependencies [e2f9c30]
- Updated dependencies [afdc7d5]
- Updated dependencies [ce02d58]
- Updated dependencies [226eb29]
- Updated dependencies [8532015]
- Updated dependencies [63d1a0c]
- Updated dependencies [0c49df1]
- Updated dependencies [816fa92]
- Updated dependencies [07abef3]
- Updated dependencies [b07cb6b]
- Updated dependencies [a4463aa]
- Updated dependencies [4b762f0]
- Updated dependencies [f07b249]
- Updated dependencies [1cba492]
- Updated dependencies [e4cab82]
- Updated dependencies [2b5afb0]
- Updated dependencies [cc28a9a]
- Updated dependencies [cc28a9a]
- Updated dependencies [0781d1f]
- Updated dependencies [7e05aea]
- Updated dependencies [a50482d]
- Updated dependencies [5d29abd]
- Updated dependencies [142a930]
- Updated dependencies [18cbeab]
- Updated dependencies [c42fe18]
- Updated dependencies [3150fa7]
- Updated dependencies [52008fa]
- Updated dependencies [68d3d02]
- Updated dependencies [bb2fa89]
- Updated dependencies [c6d1bb6]
- Updated dependencies [24b35f9]
- Updated dependencies [1995dfe]
- Updated dependencies [c0e133b]
- Updated dependencies [e351466]
- Updated dependencies [37b154b]
- Updated dependencies [29ae182]
- Updated dependencies [d02ecd8]
- Updated dependencies [d559fd3]
- Updated dependencies [5403c60]
- Updated dependencies [2b92665]
- Updated dependencies [7df2911]
- Updated dependencies [190e47e]
- Updated dependencies [238bcb3]
- Updated dependencies [d340948]
- Updated dependencies [9c5d293]
- Updated dependencies [21efea9]
- Updated dependencies [767c9fb]
- Updated dependencies [5f7de2d]
- Updated dependencies [bbe6397]
- Updated dependencies [507a5c6]
- Updated dependencies [5f88a90]
- Updated dependencies [d0a3339]
- Updated dependencies [9bbafe7]
- Updated dependencies [b7c7d75]
- Updated dependencies [0f44eeb]
- Updated dependencies [a21ee78]
- Updated dependencies [75027d4]
- Updated dependencies [d86d255]
- Updated dependencies [524e7bd]
- Updated dependencies [bd8c142]
- Updated dependencies [ce6371f]
- Updated dependencies [cfaa094]
- Updated dependencies [5bdb3d9]
  - delino-ui@0.0.1
  - @delino/ownsand-protos@0.0.1
  - delino-i18n@0.1.0
