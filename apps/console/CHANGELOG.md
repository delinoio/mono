# @apps/console

## 0.3.4

### Patch Changes

- 9c0df0e: Share one media query hook across the Console host and product modules.
- 84567c8: Show live host load and let callers queue sandbox creation by priority when capacity is temporarily unavailable. Allow configured SandCrew and SandFlow services to act for users on ordinary organization resources.
- fcce8d3: Remove style rules that the move to the shared `delino-ui` components left unused.
- 1b51adc: Submit and watch durable TypeScript programs with membership-bound personal keys. Manage OwnSand sandboxes, start or attach SandCrew sessions, send follow-up messages and deliver named events to waiting runs. The console identifies the new operations in run history.
- Updated dependencies [f2f39fe]
  - delino-ui@0.0.12
  - @apps/gateway@0.6.4

## 0.3.3

### Patch Changes

- 66aa327: Keep the latest SandCrew reply visible above a tall draft on short landscape screens.
- 6c88eac: Adopt shared `delino-ui` components (`AppSidebarContextHeader`, `AppMainSkeleton`, `ListSkeleton`, `EmptyState`, `DataTableRegion`, `DetailItem`, `ShortId`, `SecretDialog`, `CopyValue`, `LanguageSelect`, `DialogContent wide`, `useDialogOpening`, `Button`, and `delino-ui/icons`) across the Console host and product modules.
- ddbb9dd: Share the request helpers of the Console product modules.
- 0bfdb59: Tell OwnSand users to link a billing account in Delino Accounts, not in the organization settings.
- 7cba3d5: Show how to approve a remote device from a phone or computer on the OwnSand Enrollment tokens page. Link to agent installation instructions and explain when to use a token.
- 01a3031: Add shared platform tabs for shell commands. On the OwnSand Add a device page, select the operating system and architecture to see the setup guide and copy the installation and enrollment commands separately.
- aaaf751: Show the session owner ID in the SandCrew session list for sessions owned by another member.
- e06121a: Remove unused Console page header and product loading styles.
- fd7526d: Show the member count on the Permissions page without a wrong plural, and fix the Japanese and Korean wording about ownership transfer.
- ec5717e: Show a localized, permission-kind label when a SandCrew permission choice has no display name.
- bc8a523: Explain the session secret limit and prevent Add secret from opening at capacity.
- 6ee2c2e: Keep Gateway Cloud installation details usable when reported dates exceed the browser's supported range.
- ab9b0b4: Replace the separate SandRun and Gateway MCP servers with `delino mcp`. Register one client entry and use `search` and `execute` to discover and combine operations in JavaScript. Remove old manual entries when upgrading.
- 621c3b3: Expand the desktop `AppShell` and Gateway console layout containers to full viewport width while keeping narrow focused views bounded.
- Updated dependencies [4579124]
- Updated dependencies [eaee1cd]
- Updated dependencies [59dc25b]
- Updated dependencies [01a3031]
- Updated dependencies [621c3b3]
  - delino-ui@0.0.11
  - @apps/gateway@0.6.3

## 0.3.2

### Patch Changes

- f88226d: Keep the idle TTL comparison warning until the edited TTLs satisfy their limit.
- df09ff3: Show allocated device resources as over limit when their effective limit is zero.
- 47fa4d5: Dismiss the OwnSand snapshot deletion confirmation when a complete refresh shows that the snapshot is gone.
- 52c2e6e: Show remaining seconds in OwnSand sandbox TTL details.
- f0a256d: Distinguish unresolved sandbox create requests by their labels and request IDs.
- e1af4dc: Keep SandCrew chat controls unavailable while transcript history is incomplete.
- 0174833: Match sandbox search against the device ID shown in the device filter.
- 67bd7c9: Keep focus inside the billing account link dialog when account options disappear, and restore radio focus after the options return.
- 1b3eaf0: Distinguish a device named All devices from the unrestricted sandbox filter option.
- 520f436: Scroll the first invalid field into view after a failed SandCrew session start.
- 922aacf: Escape label separators in sandbox rows and details so keys and values remain distinguishable.
- 53712cd: Label sandbox summary statistics as partial while additional pages may remain.
- 12a1191: Close the OwnSand API key revoke confirmation when a list refresh shows that the key was revoked in another session.
- 43fd249: Close the OwnSand enrollment token revoke confirmation when the list shows the token is already revoked, and block a stale confirmation click.
- 3c6be55: Align Gateway Cloud's embedded grid, sidebar context header, mobile drawer, and translation failure banner with Delino Console, pass organization context to embedded products, and use the two-column `AppShellSkeleton` during product bundle loads.
- f1cc866: Open Console deep links, return to the catalog and follow the link from SandRun Integrations to OwnSand devices without reloading the page.
- 730e15f: Adopt the shared Delino UI console product layout primitives (`AppSidebarContextHeader`, `HostLanguageBanner`, `AppShellSkeleton`, and `PageHeader`) and align sidebar navigation icons and active states across OwnSand, SandRun, and SandCrew.
- e30e742: Keep the selected provider key and its upstream account binding when you rotate or reconnect it.
- 7d78e04: Clear stale sandbox creation errors when the dialog switches between a draft and a saved request.
- 15bd2d0: Name vendor credential and session secret read failures in the SandCrew new-session form.
- 38d772a: Run `ownsand-agent enroll` in a terminal and approve the device in Delino Console from another computer or phone. Use `--browser` over SSH without a terminal. For unattended installations, pipe a token to the command or use `--token-file`.
- 79e993b: Dismiss the OwnSand unlink confirmation when a billing status refresh reports that the organization is already unlinked.
- 749be86: Show the full sandbox ID in the OwnSand delete confirmation so you can verify which sandbox and disk will be deleted.
- 41fd6bf: Show an unavailable notice in OwnSand Settings when the agent version policy response omits the policy.
- 1ad7734: Show whether a sandbox created from a snapshot restored its memory state.
- 621d445: Keep labels with the other sandbox draft fields when users cancel before submission.
- 6fde70d: Keep the selected device state and ID suffix visible for long names.
- 55f724c: Show full snapshot IDs on template rows when loaded snapshots share an abbreviation.
- 32b4fab: Keep the last known permission mode when a SandCrew mode snapshot omits it.
- e0d7a6d: Wrap long SandCrew permission choices within the chat card on narrow screens.
- b3146fc: Show the full sandbox ID when copying it fails.
- ae5f95a: Keep sandbox list filters when returning from a sandbox detail page.
- f1915d6: Reject duplicate sandbox label keys before submission.
- 7f2ed85: Show device IDs in sandbox rows when device names repeat.
- 5dbb05f: Align SandFlow to the shared Delino Console canvas-first layout (`AppSidebarContextHeader`, floating workflow sidebar, canvas `PageHeader` with badges, underline tabs, elevated `Card` panels, and `HostLanguageBanner` with retry).
- 347b538: Show who will own an API key in the OwnSand creation dialog.
- e5e4f89: Reject template names that contain control characters before sending the request.
- 6244350: Reject control characters in SandCrew session labels before creating a session.
- 7fe829c: Preserve the organization rename confirmation when a member roster refresh fails.
- e6f837a: Ship all five product modules from the Console workspace package. Keep existing product URLs and load each workspace on demand.
- Updated dependencies [00667fb]
- Updated dependencies [3c6be55]
- Updated dependencies [8142a9b]
- Updated dependencies [e30e742]
- Updated dependencies [1d94d29]
  - @apps/gateway@0.6.2
  - delino-ui@0.0.10
  - @delino/ownsand-protos@0.5.2

## 0.3.1

### Patch Changes

- 18a6c15: Pause sharing an invitation link while its revocation is pending.
- e79c506: Clear the previous replacement error and request ID in the Gateway policy form when the operator selects a different target.
- cefd54f: Let pool owners reorder selected accounts when the pool uses the Listed order strategy.
- f7271fb: Show the first-page limit in the OwnSand billing account picker when more eligible accounts exist.
- c2b47f0: Link OwnSand, SandRun, SandFlow and Gateway Cloud together in Delino Accounts. Existing links keep their payer. To add a missing service, link the organization again. If different accounts pay for the services, unlink the other account first. Directory organizations can no longer change billing through the OwnSand link RPCs. OwnSand checks active approvals in batches so a slow scan of individual organizations does not interrupt paid work.
- 36def97: Keep Console language load failures visible after the compact account drawer closes.
- Updated dependencies [951bc28]
- Updated dependencies [f7271fb]
- Updated dependencies [c2b47f0]
- Updated dependencies [7950b29]
- Updated dependencies [626b135]
- Updated dependencies [f02ebeb]
- Updated dependencies [67d134c]
  - @console/sandflow@0.2.1
  - @console/ownsand@0.4.1
  - @delino/accounts-protos@0.1.1
  - @console/sandrun@0.5.1
  - @console/gateway-cloud@0.4.1

## 0.3.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- 7611b3f: Open settings and switch products in the same organization without reloading Console or repeating the initial organization requests. Remove each product's styles when leaving it.
- 52c7a56: Reuse cached Console scripts and styles when their content has not changed.
- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.
- Updated dependencies [6b32813]
- Updated dependencies [8851cc1]
- Updated dependencies [7611b3f]
- Updated dependencies [832bdf5]
- Updated dependencies [55307f2]
  - delino-i18n@0.2.0
  - @console/gateway-cloud@0.4.0
  - @console/ownsand@0.4.0
  - @console/sandcrew@0.2.0
  - @console/sandflow@0.2.0
  - @console/sandrun@0.5.0
  - @delino/accounts-protos@0.1.0

## 0.2.0

### Minor Changes

- 904a034: Move Console organization pages to `/orgs/{slug}/`. Update bookmarks and shared links to include `/orgs`. Top-level slug links no longer open an organization.

### Patch Changes

- 13dd76b: Restore focus to the relevant error after organization creation fails.
- a77f075: Reject malformed invitation IDs before showing the acceptance flow.
- c91dd5f: Clear the optional plan, fee and renewal date when switching subscriptions in Connect account.
- 697fe0c: Close the account drawer when the viewport leaves the compact breakpoint.
- 5ec6f70: OwnSand no longer accepts `UpdateDeviceLimits`. Use `ReplaceDeviceLimits` with explicit capacities, including zeros. In Go, use `DeviceService.ReplaceLimits`. In TypeScript, use `client.devices.replaceDeviceLimits`.

  Read `effective_vcpu_limit_count` and `allocation.vcpu_total_count` in device responses and CLI output. The server no longer fills the 32-bit fields. The console uses revisions to order limits and agent policy changes.

- 8d66ab4: Start a new session for any bridge older than protocol 1.3. Every permission mode now requires authenticated approval inputs. Use the unsigned exit status for agent exits and specify the type of each agent configuration option.
- eda127f: Require a tab to claim a SandCrew notification before it opens a chat. Ignore stored push languages without a generation.
- cc3e1b9: SandCrew excludes organization Codex sign-in files from credential lists and bridge starts. Save a personal sign-in file or set a shared API key before starting a new session.
- ef82335: Use a lowercase UUID v7 for each SandFlow delivery. Update custom clients that send random UUIDs. Select the organization in Console to list its Linux profiles. Console shows the complete JSON for results that do not match the command or agent format.

  Finish active runs before you update the worker. The worker now sends manager evidence as an array and limits each result to 16 KiB. A command or agent attempt fails if the executor returns no result. The archive meter counts only verified archives with a stored organization ID.

- 21ebf72: Use `base_image` or `ownsand_template_id` in runner profile update masks. SandRun rejects the oneof name `source`.
- Updated dependencies [904a034]
- Updated dependencies [53d055a]
- Updated dependencies [fbc6d36]
- Updated dependencies [5ec6f70]
- Updated dependencies [8d66ab4]
- Updated dependencies [eda127f]
- Updated dependencies [cc3e1b9]
- Updated dependencies [ef82335]
- Updated dependencies [21ebf72]
  - @console/ownsand@0.3.10
  - @console/sandrun@0.4.6
  - @console/sandcrew@0.1.13
  - delino-i18n@0.1.10
  - delino-ui@0.0.9
  - @console/sandflow@0.1.7
  - @console/gateway-cloud@0.3.10

## 0.1.8

### Patch Changes

- 6f4f27e: Explain how to retry an organization invitation when the primary email address needs verification.
- 00189a0: Show complete organization slugs in the organization switcher menu.
- ad5ee1c: Include the affected member in organization action control names.
- 8cabb2a: Reject organization creation when the name contains only whitespace.
- 32e6b7e: Include the member and product in each permission grant editor's accessible name.
- 857bce0: Include known zero-dollar subscription fees in the Gateway Accounts totals. Show the ratio only when the total paid is positive.
- 742f3ab: Disable token rate fields when an alias route is marked free and omit those rates when saving the route.
- ab5d3a5: Name both reporting periods when the Gateway Accounts card combines current billing cycles with usage from the last 30 days.
- 8cf9de3: Mark partial list-price amounts and ratios on Accounts and show how many requests have no list price.
- 30f0e60: Keep the Playground draft in the current workspace when an operator selects Requests again.
- c364505: Show Rotate in Provider keys only for shared keys and accounts that the key manager owns.
- a6d0518: Require a new ownership and terms acknowledgment when the selected subscription changes in the Gateway account connection form.
- 30459f3: Preserve the full precision of token prices in the Gateway console so small positive prices stay distinguishable from zero.
- dda8897: Explain when the Usage breakdown is empty because no records match the applied filters.
- 51ae404: Show the year on every Usage ledger timestamp so charges from different years are distinguishable.
- 2bdca0e: Restore focus to the Members heading after a successful roster retry.
- 9b2ab36: Name the model's provider when confirming a pricing decision.
- 9f754c0: Show organization rename confirmations in the language active when the request completes.
- 4c4b8c8: Reload open model price reviews when a proposal has already been resolved elsewhere.
- c51c685: Restore the links and revoke actions for pending Console invitations after a reload.
- 3f459d4: Return to Members after creating an organization from that page.
- fcb3488: Say that Delino Accounts manages subscriptions and credit, not payment methods, on the organization billing page.
- fcb3488: Reword unclear account and console text, such as the descriptions of authorized applications and connected accounts and the message for a build without sign-in.
- d7339db: Correct Gateway console text: the Overview health card reports real requests, not probes, an unknown key quota is not tied to probes, and the alert rules description names every rule kind.
- d73d7e0: Clarify OwnSand console text about billing restrictions, memory state restore, device limits, device enrollment and the number of online devices.
- f32c032: Name the Go SDK on the SandRun Dev sessions page, because it is the only public SandRun SDK.
- 6a13dc8: Render the full Gateway Cloud warm wave in the hosted console and Gateway favicon.
- Updated dependencies [15c5c6c]
- Updated dependencies [2453a60]
- Updated dependencies [68b2ed1]
- Updated dependencies [0c89286]
- Updated dependencies [cde39a9]
- Updated dependencies [70d978a]
- Updated dependencies [8cf9de3]
- Updated dependencies [2bdca0e]
- Updated dependencies [794579f]
- Updated dependencies [28b8bb8]
- Updated dependencies [fb6229a]
- Updated dependencies [955978f]
- Updated dependencies [b02c834]
- Updated dependencies [c51c685]
- Updated dependencies [66696fa]
- Updated dependencies [d73d7e0]
- Updated dependencies [f32c032]
- Updated dependencies [490c771]
- Updated dependencies [6a13dc8]
  - @console/gateway-cloud@0.3.9
  - delino-ui@0.0.8
  - delino-i18n@0.1.9
  - @console/sandflow@0.1.6
  - @console/sandrun@0.4.5
  - @delino/accounts-protos@0.0.6
  - @console/ownsand@0.3.9
  - @console/sandcrew@0.1.12

## 0.1.7

### Patch Changes

- 899ae58: Clear the invitation email field's validation error after a successful invitation.
- 11f7b6d: Clear a field error in the Create a sandbox dialog as soon as the corrected value satisfies the field's rules, without another submission.
- 97e732f: Close the mobile navigation menu when you use browser Back or Forward, so that you can see and use the restored page.
- 1712358: Close an open member or organization confirmation, and explain why, when a refresh removes its target or the viewer's role no longer allows the action.
- f826d02: Show the error inside the open confirmation when deleting an organization, transferring ownership, removing a member or leaving fails.
- ec9f0f2: Wrap long organization names inside the Console Overview, Members and Billing pages and their confirmation dialogs, so that phone screens no longer scroll sideways.
- dc2de24: Keep horizontal scrolling inside the organization permissions table so the Console page and its controls stay within the viewport.
- 588eac4: Use the glossary term "Administrator" for the admin role in the German Console catalog, and keep long role names readable in the role selects.
- 7b39b20: Keep the language menu in the top bar of the invitation page on phones, so you can switch language without opening the account menu first.
- e824326: Keep a product page, its drafts and its pending request IDs when one request fails with a transient `unavailable` error. Only a denied request or a failed organization access check shows the access-denied notice.
- e01e178: Keep the Console session and the open workspace when the translation of OwnSand, SandRun, SandCrew or Gateway Cloud fails to load. The product keeps its current language and shows a message with a retry action.
- 0b9527f: Open `/orgs/{id}/...` links whose organization UUID uses uppercase letters, as the API accepts both cases.
- 4813213: Keep unsaved work in Console when the same signed-in user opens a product in another tab.
- 3175858: Show the copied state and announcement of an invitation link only for the invitation that was copied, not for a newer invitation when a slow copy finishes late.
- 02ed7ee: Reject an API or sign-in origin setting that has a control character in its authority, as the SandRun console already does. Before, a trailing control character could hide an empty port.
- e28f41c: Warn in the ownership transfer confirmation that the former owner loses all product access until it is granted again.
- 3ba80e8: End the session when a token refresh fails with an HTTP status other than 429 or 5xx, even if the error body names a rate limit or a server error.
- ae92256: Reject number field text with misplaced digit group separators, such as "1,2,3" or "12,5" in English, instead of reading it as 123 or 125. The field keeps the text and shows its error.
- 0dd6661: Explain at the Organization name field that the name cannot be blank, instead of ignoring Save in Console.
- cd244ca: Explain the reserved `personal-` prefix at the URL field of Create organization instead of sending a URL that is rejected.
- cd244ca: Explain at the URL field that an organization URL is already taken when Create organization is rejected for that reason.
- d8a15e1: Keep the auto-filled team slug valid for long team names.
- 85454a4: When the Create a sandbox dialog rejects a submission, move the focus to the first invalid field and scroll the dialog to it, so the error is visible on small screens.
- 9387c00: Prefill the Advanced Usage query with the displayed report's date range and provider so operators can refine its filters.
- fd50dda: Label the routes of the Gateway alias form in the order the gateway tries them, and show the Priority and Key priority settings that decide that order, so that Edit no longer marks a different route as primary than the route chain does.
- 49d605f: When a Gateway alias route switches to an account pool, hide validation messages for its provider-only fields so the form can report the current issue with the route.
- fa95f0b: Show the year and UTC time on each Gateway Cloud installation usage row so repeated local hours and matching hours in different years are distinguishable.
- 0be452d: Explain the 128 UTF-8 byte limit of a Gateway installation name in the registration dialog instead of failing with a generic error.
- 3c66f44: Show the newest known Gateway installation report in Details during loading, after a failed refresh, and when a detail response contains an older report.
- f1a428e: Keep large Gateway installation policies publishable as loaded when editor formatting would exceed the 2 MiB limit.
- 8205e74: Disable editing and confirmation during Hybrid policy publication. Keep the draft available for editing and retry when publication fails or the policy service is unavailable.
- 13a6037: Reload the installation policy whenever Publish policy opens and use the loaded revision for publication. Keep a rejected draft available in the current editor.
- 08f490e: Ask for confirmation in the Gateway alias form before binding an alias under the name of another existing alias, because that replaces the other alias.
- 301420b: Reword the Korean placeholder for the workspace default policy, the Korean queue time limit label and the Korean Gateway description in Delino Console, and capitalize the French team count in the Gateway console.
- f2da867: State and check the length of a new password as 12 to 1024 bytes in the console's invitation and password recovery forms, so that they accept every password that the Gateway accepts.
- a502e64: Keep the provider and upstream model ID read-only when you edit a catalog model, and say that the form changes that model. Before, a changed ID added a second model without the context length that the form showed.
- 7867c74: Show the saved retirement date when you edit a model, so that you can review or clear it.
- 335da64: Offer request-specific settlement in Requests and Usage only when the gateway can reconcile the request.
- aea1965: Refresh opened Budget alerts and Audit log tabs when Gateway Health data refreshes. Keep the current rows and the audit filter while loading, and show failures on the affected tab.
- ab4da7f: Cancel a pending model comparison in the Gateway console when the operator leaves Models, so that its result no longer opens over another page.
- b89ff73: Update model sync status as each provider responds, and distinguish lookup errors, failed syncs, and providers that have never synced.
- c937aea: Show when Gateway Cloud is refreshing the installation list. Keep the last successful update time until the list arrives, and mark retained results stale when the refresh fails.
- 1737f70: Keep a stored alias route feature that contains a comma when an edit leaves the Features field untouched, instead of splitting it into two features.
- e98ad1a: Keep the selected workspace when a Gateway page reloads, and ask for a selection instead of switching workspaces when the selected one is no longer available.
- 122f2e7: Keep Delino Gateway and any open form visible during a temporary management failure. Show the request ID and ask the user to check the current state before retrying.
- 0e0ce20: Name the provider in the accessible names of the comparison checkbox, Edit and Inspect controls of each model on Models, so that the same model ID on two providers can be told apart.
- 0df4b6f: Remove a selected model from the Models comparison when a catalog refresh no longer lists it, so the comparison does not fail on a model that no longer exists.
- 82f4439: Count only the usable provider keys in the Overview setup checklist, so a key whose last verification failed no longer completes the Provider keys step.
- f7bd1f5: Show a loading state on Overview while a setup or health request is pending, instead of reporting incomplete setup or no probe data.
- 2b8f26d: Count configured workspace policies toward Gateway Overview setup readiness.
- 347a575: Run each Gateway Overview setup check once per refresh and show loading until its latest result arrives.
- 019a110: Keep the known setup status on Overview when a request fails, and show that the status was not refreshed or is unknown instead of reporting incomplete setup.
- 7867c74: Leave past retirement dates out of the upcoming retirements count, warning and list on Models.
- 6995b93: Clear the charge authorization in the Gateway Playground when the operator changes the model aliases, so that each new set of calls needs its own consent.
- 694cf16: Keep the edits of the guided and advanced JSON policy editors when you switch modes, and apply both in Replace policy.
- d1ca707: Show field-specific guidance for invalid policy JSON and reject empty entries in comma-separated model and provider lists before saving.
- 694cf16: Show the text of the selected language for invalid JSON in Replace policy, not the English message of the browser.
- e5db1ce: Show virtual key list failures on Policies, mark retained choices as potentially stale, and let users retry the list while keeping the policy visible.
- 21c7c3f: Clear the "Replace the selected policy" confirmation of the Gateway policy form when the target key changes, so that a different policy needs its own confirmation.
- a0a3543: Keep guard rule patterns out of the result dialogs of Look up by ID and Replace policy.
- ab4456a: Reject unsafe numbers in Advanced JSON policy limits, including budget windows, before saving.
- be9a91b: Clear earlier preset matches and their setup buttons after a failed search. Update the visible search error when the console language changes, keeping the original request ID without repeating the search.
- 0e0ce20: Limit Models and Provider keys to a provider that is named `all` when the provider filter selects it, instead of showing every provider.
- 7867c74: Reload the open Upcoming retirements list when Models refreshes.
- f777c73: Read the policy of the selected virtual key again when Policies refreshes, so that the effective policy shows its current limits.
- 3de8a85: Keep the request trace and its actions in sync with the filtered request log, and offer to reset filters when no requests match.
- d59f073: Keep a request that you select in the Requests log while the list is still settling.
- 881232a: Reset the Models filter to All providers when the selected provider leaves the catalog, and refresh Upcoming retirements without the removed provider filter.
- fcad646: Show the end time of each session on the My sessions tab of the Access page.
- a00a9ce: Clear Gateway shadow comparison results when the date range changes, including results from comparisons that finish after an edit.
- 019a110: Show the token cap and the request cap separately, with their units, in the effective limits on Policies.
- 75eb004: Show a blocking daily, weekly or monthly budget in the Budget tile of the Effective limits on Policies, instead of reporting an unlimited budget while a calendar cap applies.
- 12d16f2: Show exact cache and tier price changes in Models reviews, including small rates that previously looked unchanged after rounding.
- b148f9e: Remove the earlier routing decision from the Gateway simulator when its key, alias or input changes, or when a new submission is rejected, so that it never appears beside inputs it does not belong to.
- e98ad1a: Show one navigation button for Gateway in the Console on compact screens, so that Escape returns focus to it.
- b824595: Hide the earlier shadow comparison when a new comparison fails, for example after an invalid date range.
- b824595: Move between page tabs with the arrow, Home and End keys, and leave the tab list with the Tab key.
- 8483053: Keep the From and Until date fields on Usage apart on a desktop viewport, so that each date picker stays clickable.
- b79918a: Validate incomplete or reversed Gateway Usage dates before loading the report. Apply corrected filters with Enter and clear either time bound by emptying its field.
- 7d3fc61: Label missing Gateway Usage breakdown values before and after applying filters, and keep their totals separate from recorded values such as a customer named `unknown`.
- 5b0b9c5: Keep Gateway Usage totals and records in sync when refreshing a filtered report. Mark unapplied filter edits and retry the submitted query on refresh after a failure.
- e98ad1a: Name the team of each workspace in the workspace picker when names repeat, and in the Workspaces list on Access.
- f61d39e: Keep the language that you chose last. A product translation that finishes loading late no longer overwrites a newer language choice that you made in another tab.
- 3a923d6: Install Delino Console from the browser and open it from the home screen in a standalone window.
- 8444c54: Keep the top bar and navigation when a product cannot load, and offer a retry.
- 0dd6661: Keep the previous invitation link and its Revoke action in Console when the next invitation fails.
- 0dd6661: Keep the Organization name field current in Console, so that Save on an unedited profile cannot revert a rename made elsewhere.
- 78599d9: Keep the current page and its drafts when organization creation finishes after its dialog was dismissed.
- 3109a82: Keep the selected tab when the Console opens a link that names an organization by ID or a personal product.
- ce621f0: The Create a sandbox dialog no longer rounds a fractional idle or maximum TTL. It keeps the typed value and asks for a whole number of minutes or hours when you submit.
- 5b25099: Keep the loading state of Budget alerts and Audit log until their own load settles.
- 0fe1b95: Keep the Gateway operation dialog open while a change is pending so users can see the outcome and copy one-time tokens.
- 5b25099: Keep the applied usage filter on the Records tab after a page refresh.
- 84d497c: Keep the mobile navigation menu closed after you widen the window to the desktop layout and return to the compact width. Before, the menu opened again and took focus.
- 4d81a5c: Keep an integer draft that is too large to parse when no-break spaces separate its digit groups, so forms show their range error instead of using the previous value.
- ce14318: Use the active Console language for the compact navigation drawer’s close button in OwnSand, SandRun, SandCrew and SandFlow.
- 42ed55c: Name each product shortcut in the Console catalog for the product that it opens.
- 17e67cb: Show the account ID next to billing accounts in the link dialog when their names look the same, also when they differ only in repeated spaces.
- 07ac18c: Keep the billing association unknown and offer no link action when the billing status response has no billing data, instead of showing that no billing account is linked.
- f08bdeb: Keep the unsaved agent version policy of the OwnSand console when you open another settings section and return.
- f08bdeb: Bring the OwnSand billing section into view and focus it when you follow a billing link, including on small phone screens.
- f08bdeb: Move the keyboard focus to the OwnSand Settings heading when browser Back or Forward closes a settings dialog.
- 50c44e1: Select No network in the Create sandbox dialog for a Windows source and explain why, instead of sending Outbound access that the scheduler rejects.
- a3d97a8: Disable Create in the sandbox dialog until the source picker has loaded, so that a quick click no longer creates a sandbox from the default Linux image without showing the source.
- b290ba2: Returning to the sandbox list now restores its search text and filters.
- 921956e: OwnSand suspends an organization immediately when it removes another billing link less than 30 days after the last removal. The first unlink still gives a paying organization 72 hours to link a paying account, and an ownership transfer follows the same rule.
- 3b50391: Show the vCPUs, memory, disk and network that restore a memory snapshot in the Create a sandbox dialog, and warn when the form settings would boot the snapshot cold without its memory state.
- b290ba2: The sandbox list now says that a search is partial while not every sandbox is loaded, instead of saying that no sandbox matches.
- 8506424: Start the Create an enrollment token dialog with the 1-hour lifetime, also after a canceled dialog had another one.
- 527176d: Show the disk size that a snapshot or template needs in the create sandbox dialog and block a smaller disk before the request.
- 4ae37c3: Show the device ID for devices that share a name: in the Devices list, on the device page and in the removal confirmation.
- de1dd0f: Show a newly taken snapshot in the Snapshots list even when the first list read was still loading, instead of keeping the older empty result until a reload.
- 8506424: Show the invitation revoke, enrollment token revoke and changed billing account toasts in the language that is active when the request completes.
- d8a15e1: Reselect the current product in the product switcher to leave a missing page.
- 899ae58: Refuse an organization invitation to your own email address and explain that you are already a member.
- 3a721e9: Remove unused SandCrew and SandRun style rules that changed the spacing of filters, actions and labels on pages of other products.
- 899ae58: Explain how to copy the invitation link yourself when the browser refuses to copy it.
- fb9069c: Reject a two-character team URL that Create organization fills from the name.
- 78599d9: Reopen Create organization without the error of an earlier attempt.
- f9393d5: Keep the keyboard focus on the restored SandCrew page after browser Back or Forward, so that Enter no longer leaves it again.
- 8ae6e6e: Say in the SandCrew vendor credential dialog title whether it changes your own credential or the organization credential.
- 8ae6e6e: Mark the SandCrew Codex `auth.json` file input as invalid and tie it to the displayed file error.
- ae92256: Read and format the pause delay and retention fields of the SandCrew organization settings in the selected language, also after a language switch. A German "1.200" is now 1200 minutes, not 1.
- 53f011a: Keep your new SandCrew session draft, including the agent and other choices, when you leave the form to add a credential or a session secret and then return.
- b57baef: Keep the browser history and scroll position when you click a SandCrew notification for the chat that the Console tab already shows.
- 6b4076f: Return to the organization picker from the SandCrew New session page when you lost access to the organization, also when no runner profile can be selected or the runner profiles do not load.
- 3c88231: The "Add one in your settings" link under Session secrets on the SandCrew New session page now opens the Session secrets category of Settings.
- 3463a8d: Translate the SandCrew settings, notification and paused-session option descriptions from their current English text in Japanese, Simplified Chinese, Spanish, French, German and Brazilian Portuguese.
- 8ac92f7: Show the selected settings category when a SandCrew settings link opens on a narrow screen.
- c556fd6: Skip automatic text-field focus in SandCrew dialogs on compact viewports and coarse pointers, so opening the credential and session secret forms does not raise the soft keyboard.
- c2b0b23: Underline links in running text at rest so they do not rely on color alone.
- 3463a8d: Say in the SandFlow workflow editor to allow the runner profile in SandCrew, which is the word that the SandCrew settings use.
- ba8eacb: Discard the cached search results of a SandFlow memory document when the owner deletes it, so a repeated search no longer shows the deleted revisions.
- d30f80c: Close the compact navigation drawer when New opens the SandFlow workflow editor.
- ba8eacb: Cancel the SandFlow memory deletion prompt for good when its document disappears, so a recreated document no longer reopens it.
- 4783910: Keep long SandFlow workflow names inside their own selection buttons in the workflow list.
- 55eb02a: Disable New in SandFlow while the editor of a new workflow is showing, so that another New does not silently keep the unsaved draft.
- 5483903: Clear the error of a rejected SandFlow memory edit when you discard the draft.
- 4783910: Tell a SandFlow event delivery apart from a manual start in the run trigger selector, even when the event is named like the manual option.
- 066336f: Say in the SandFlow workflow editor that a Linux runner profile is required while Save is disabled without one.
- 5483903: Report a SandFlow memory search over 512 bytes, and do not show a failed search as an empty result.
- 55eb02a: Report a SandFlow editor draft that a newer workflow revision made stale and disable Save before a save that the server would reject.
- 55eb02a: Flag a SandFlow workflow whose saved runner profile is no longer listed, and keep Save disabled until the owner selects a listed profile.
- dffdcfa: Keep the run that the SandFlow service acknowledged for a cancel, approval or retry visible when the following read fails, so a cancelled run no longer offers approval or cancel actions.
- 5483903: Keep a confirmed SandFlow memory edit visible when the following history refresh fails, and offer to retry the refresh.
- fafef5e: Keep the SandFlow goal delegation choice when switching the authoring mode to TypeScript and back.
- 55eb02a: Keep an unsaved SandFlow draft typed into the editor of an empty workflow library when a refresh finds a workflow.
- 55eb02a: Keep the retry action of a failed SandFlow workflow list read in the sidebar while the editor of a new workflow is showing.
- dffdcfa: Show the numbers in SandFlow run payloads, results and outputs exactly as the service stored them, so an integer above 2^53 no longer rounds.
- 3ecb460: Keep unsaved SandFlow workflow edits, run input, selected trigger and memory draft while switching between Edit, Memory and Runs.
- dffdcfa: Report SandFlow event data over 65,536 UTF-8 bytes at the input field and keep Send disabled, instead of sending a request that the server rejects.
- 55eb02a: Limit a SandFlow event name to 200 UTF-8 bytes in the editor and report a longer one at the event name field instead of sending a request that the server rejects.
- ba8eacb: Report a SandFlow memory document over 65,536 UTF-8 bytes at the editor and keep Save disabled, instead of sending a request that the server rejects.
- 4783910: Translate the format and size hint in the label of the SandFlow manual result field.
- fafef5e: Explain the 200 UTF-8 byte limit of a SandFlow workflow name at the name field instead of failing the save with a generic error.
- 3ecb460: Load the current SandFlow workflow after a save conflict, so that reopening Edit starts from the newer revision.
- dffdcfa: Reset the SandFlow run trigger to Manual when the workflow changes or removes its event, so a chosen event no longer applies silently to a different event name.
- 5483903: Show the newer SandFlow memory revision after a conflicting edit, so discarding the draft restores the current document.
- c74b22b: Bring a newly saved SandFlow workflow into view in the workflow list.
- fafef5e: Report a blank SandFlow workflow name at the name field, and bring the invalid field or a failed save into view after submitting.
- c74b22b: Report SandFlow run input above 64 KiB and keep Start run disabled for it.
- 066336f: Show both the schedule and the event trigger in the SandFlow workflow list when a workflow has both.
- dffdcfa: Show every field of a SandFlow step result. A result with extra keys next to the command or agent fields now shows its complete JSON instead of only the compact view.
- 55eb02a: Show a failed first SandFlow workflow list read and its retry action in the content area, so that a compact viewport with the navigation drawer closed does not show a blank page.
- 3ecb460: Warn that a SandFlow workflow may already exist when a create gets no definite answer, and ask for confirmation before sending another one.
- 1713937: Show the full target ID with a Copy button on SandRun audit events, so reading or copying it needs no hover.
- 8718a62: Exclude paused sessions and sessions waiting to resume from the running request count on SandRun Overview.
- ee5fbd8: Use the Spanish word for device pool in the SandRun overview description.
- 68a9fdb: Honor Integrations category links in SandRun and let users switch between All, Device pool, and GitHub.
- 92e7900: Restore the Requests, Runners and Runner profiles filters on browser Back.
- ff7d111: Format and validate the SandRun per-user dev session limit in the selected language, including when the language changes while Settings stays open.
- ddaea0c: Reset the cached Requests, Runners and Dev Sessions lists when the live Overview changes, so that opening one of them no longer shows Cancel or Delete for work that has ended.
- a55334e: Show runner profile changes in the audit events as soon as you return to them.
- a55334e: Show the current runner profile name in the delete confirmation after the list refreshes.
- 9f522d8: Reject runner profile durations that are not numbers instead of creating dev sessions without a maximum lifetime, and read a decimal comma as a decimal separator in languages that use it.
- 92e7900: Remove the duplicate runner profile name error as soon as the name changes.
- 3ef5fae: Move to the first invalid field when a runner profile cannot be saved, so the error is visible on small screens.
- 3ef5fae: Remove the lifetime error of a GitHub job when a new runner profile switches to a dev session.
- ee5fbd8: Use the Brazilian Portuguese word for secret in the SandRun invitation messages.
- ae92984: Expose the CLI & MCP quick start's expanded state and controlled content to assistive technology on the SandRun Dev sessions page.
- ddaea0c: Show a canceled request as canceled and hide its Cancel button right after the cancellation succeeds, even when the next Requests refresh fails.
- ddaea0c: Show a deleted runner as deleting and hide its Delete button right after the deletion succeeds, even when the next Runners refresh fails.
- 2531dcd: Ask for a whole number when the warm count in a runner profile has a fraction, and show the allowed range for integers outside it.
- 5b25099: Show failed Budget alerts, Audit log and Provider presets loads as errors, not as empty results.
- ac26e4d: When no device can run a new sandbox now, the Create a sandbox dialog says that no sandbox was created, shows the reason and keeps the form editable.
- e8a98d8: Show ephemeral key issuance, limit changes and rotation actions in the virtual key inspector only while the selected key is an active primary key.
- 60639a7: Keep Virtual keys and Overview in sync with key expiry, revoked versions and unavailable parent keys. Keep previous versions active and revocable during their rotation grace period.
- Updated dependencies [5524ccd]
- Updated dependencies [11f7b6d]
- Updated dependencies [97e732f]
- Updated dependencies [e01e178]
- Updated dependencies [1ecd5e5]
- Updated dependencies [02ed7ee]
- Updated dependencies [3ba80e8]
- Updated dependencies [74a9514]
- Updated dependencies [ae92256]
- Updated dependencies [85454a4]
- Updated dependencies [fa95f0b]
- Updated dependencies [0be452d]
- Updated dependencies [3c66f44]
- Updated dependencies [f1a428e]
- Updated dependencies [8205e74]
- Updated dependencies [13a6037]
- Updated dependencies [c937aea]
- Updated dependencies [f61d39e]
- Updated dependencies [273cbba]
- Updated dependencies [ce621f0]
- Updated dependencies [4d1c0fb]
- Updated dependencies [0fe1b95]
- Updated dependencies [84d497c]
- Updated dependencies [4d81a5c]
- Updated dependencies [4382c28]
- Updated dependencies [517888d]
- Updated dependencies [ff922a1]
- Updated dependencies [ce14318]
- Updated dependencies [0c3b161]
- Updated dependencies [0c3b161]
- Updated dependencies [ac9bb15]
- Updated dependencies [ac9bb15]
- Updated dependencies [17e67cb]
- Updated dependencies [07ac18c]
- Updated dependencies [f08bdeb]
- Updated dependencies [f08bdeb]
- Updated dependencies [f08bdeb]
- Updated dependencies [50c44e1]
- Updated dependencies [a3d97a8]
- Updated dependencies [c5b3c92]
- Updated dependencies [b290ba2]
- Updated dependencies [921956e]
- Updated dependencies [3b50391]
- Updated dependencies [b290ba2]
- Updated dependencies [8506424]
- Updated dependencies [527176d]
- Updated dependencies [c5b3c92]
- Updated dependencies [4ae37c3]
- Updated dependencies [de1dd0f]
- Updated dependencies [8506424]
- Updated dependencies [c5b3c92]
- Updated dependencies [3a721e9]
- Updated dependencies [f9393d5]
- Updated dependencies [69ec971]
- Updated dependencies [69ec971]
- Updated dependencies [3c3b996]
- Updated dependencies [8ae6e6e]
- Updated dependencies [8ae6e6e]
- Updated dependencies [ae92256]
- Updated dependencies [926999f]
- Updated dependencies [1625cd4]
- Updated dependencies [53f011a]
- Updated dependencies [a442591]
- Updated dependencies [8e10fdb]
- Updated dependencies [0ae33e4]
- Updated dependencies [98f6404]
- Updated dependencies [b57baef]
- Updated dependencies [6b4076f]
- Updated dependencies [806ef52]
- Updated dependencies [3c88231]
- Updated dependencies [fb7c298]
- Updated dependencies [5ddec56]
- Updated dependencies [3463a8d]
- Updated dependencies [8ac92f7]
- Updated dependencies [926999f]
- Updated dependencies [c556fd6]
- Updated dependencies [69b4c69]
- Updated dependencies [c2b0b23]
- Updated dependencies [3463a8d]
- Updated dependencies [1580708]
- Updated dependencies [ba8eacb]
- Updated dependencies [d30f80c]
- Updated dependencies [ba8eacb]
- Updated dependencies [4783910]
- Updated dependencies [55eb02a]
- Updated dependencies [5483903]
- Updated dependencies [4783910]
- Updated dependencies [066336f]
- Updated dependencies [5483903]
- Updated dependencies [ee8e391]
- Updated dependencies [55eb02a]
- Updated dependencies [55eb02a]
- Updated dependencies [dffdcfa]
- Updated dependencies [5483903]
- Updated dependencies [fafef5e]
- Updated dependencies [55eb02a]
- Updated dependencies [55eb02a]
- Updated dependencies [dffdcfa]
- Updated dependencies [3ecb460]
- Updated dependencies [dffdcfa]
- Updated dependencies [55eb02a]
- Updated dependencies [ba8eacb]
- Updated dependencies [4783910]
- Updated dependencies [fafef5e]
- Updated dependencies [3ecb460]
- Updated dependencies [dffdcfa]
- Updated dependencies [5483903]
- Updated dependencies [c74b22b]
- Updated dependencies [fafef5e]
- Updated dependencies [c74b22b]
- Updated dependencies [066336f]
- Updated dependencies [dffdcfa]
- Updated dependencies [55eb02a]
- Updated dependencies [3ecb460]
- Updated dependencies [02d2657]
- Updated dependencies [02d2657]
- Updated dependencies [ce5be06]
- Updated dependencies [1713937]
- Updated dependencies [33bac5f]
- Updated dependencies [2947150]
- Updated dependencies [2947150]
- Updated dependencies [8718a62]
- Updated dependencies [ee5fbd8]
- Updated dependencies [3f35f45]
- Updated dependencies [68a9fdb]
- Updated dependencies [6eafd7e]
- Updated dependencies [92e7900]
- Updated dependencies [ff7d111]
- Updated dependencies [ddaea0c]
- Updated dependencies [a55334e]
- Updated dependencies [a55334e]
- Updated dependencies [9f522d8]
- Updated dependencies [92e7900]
- Updated dependencies [3ef5fae]
- Updated dependencies [3ef5fae]
- Updated dependencies [ee5fbd8]
- Updated dependencies [ae92984]
- Updated dependencies [ddaea0c]
- Updated dependencies [b738630]
- Updated dependencies [ddaea0c]
- Updated dependencies [6a8c6ef]
- Updated dependencies [6a8c6ef]
- Updated dependencies [6a8c6ef]
- Updated dependencies [2531dcd]
- Updated dependencies [4f1de35]
- Updated dependencies [ac26e4d]
  - @delino/accounts-protos@0.0.5
  - @console/ownsand@0.3.8
  - @console/sandcrew@0.1.11
  - @console/sandflow@0.1.5
  - @console/sandrun@0.4.4
  - delino-ui@0.0.7
  - delino-i18n@0.1.8
  - @console/gateway-cloud@0.3.8
  - delino-auth@0.0.5

## 0.1.6

### Patch Changes

- 45bafc8: Focus the invitation field when the SandRun Organizations page shows its form.
- 32b9a8a: Hide the workspace policy on Policies while the policy of a selected virtual key loads or fails to load.
- @console/gateway-cloud@0.3.7

## 0.1.5

### Patch Changes

- 77048ea: End the cached SandRun dev session when deleting a runner that the control plane returns as failed.
- fd9af7c: Keep the console session when the browser restores the page from its history cache while tab storage is unavailable, instead of returning to the sign-in form.
- c177188: Keep the Connect GitHub response of the SandRun Integrations page when the selected tab changes before it arrives.
- 97d642e: Fix mobile and tablet layouts for Gateway and embedded Gateway Cloud: remove the duplicate sticky top bar when embedded in Delino Console, bridge the grouped slide-in mobile navigation drawer with the host top bar, scope `console.css` rules to Gateway shells, and adapt installation tables, secrets, and forms for narrow viewports.
- 90ad9a6: Improve mobile and tablet responsive layout in the OwnSand console: render sandbox and device tables as stacked cards on narrow viewports, align compact breakpoints and filter grids, fix API keys heading order above the scope switcher, wrap the billing usage table in a focusable scroll region, and pad callback error notices.
- e512024: Improve the mobile layout and chat experience in SandCrew: isolate link styles from `.dui-button`, remove nested `100vh` shell height when embedded, wrap list rows up to 900 px, guard grid columns and settings tabs on narrow screens, collapse the mobile chat header into a single-line context bar with an actions menu, suppress mobile `autoFocus`, follow `visualViewport` height in transcripts, cap mobile code and diff block heights, and enlarge permission button touch targets.
- b9d49e9: Improve mobile layout across the SandRun console: isolate link styles from button controls, fix narrow dialog/grid/filter/topbar layouts, add pagination spacing, wrap callback errors in a padded container, and render wide tables as mobile cards at 760 px and below.
- d92ebac: Make Delino Console mobile-first with a single-row sticky top bar, slide-in navigation drawer across Console and embedded products, compact account and language drawer, and mobile permission cards.
- b5c8378: Replace the cramped mobile sidebar strip with a slide-in left navigation Drawer at 900px and below, add compact 2-column mobile StatGrid layout, 100dvh Dialog bounds, and touch-friendly mobile controls.
- 7b410c9: Return to the sign-in form when any console request finds that the session ended, such as a Health sub-tab, Access or Provider presets, and not only the page loader or a dialog.
- 6a23d44: Add `useLatestTranslate` to `delino-i18n/react` and use it in the OwnSand, SandCrew and SandRun console modules instead of three local copies. The pages behave as before.
- Updated dependencies [a1601d9]
- Updated dependencies [5b1ea98]
- Updated dependencies [4b0908c]
- Updated dependencies [97d642e]
- Updated dependencies [90ad9a6]
- Updated dependencies [e512024]
- Updated dependencies [b9d49e9]
- Updated dependencies [b5c8378]
- Updated dependencies [59d0cd6]
- Updated dependencies [605bf9a]
- Updated dependencies [6a23d44]
- Updated dependencies [81fd9c9]
- Updated dependencies [6d1e2a8]
  - delino-i18n@0.1.7
  - @console/gateway-cloud@0.3.6
  - @console/ownsand@0.3.7
  - @console/sandcrew@0.1.10
  - @console/sandrun@0.4.3
  - delino-ui@0.0.6
  - @console/sandflow@0.1.4

## 0.1.4

### Patch Changes

- ddba003: Correct the product descriptions and billing text: OwnSand sandboxes are not only Linux, SandRun runs on your own devices rather than cloud runners, and SandCrew chats are private to their owner. Reword the invitation, sign-in and organization deletion text.
- ddba003: Correct OwnSand, SandRun and SandCrew text that still described the former standalone consoles: ownership controls in OwnSand settings, linked OwnSand organizations in SandRun, and members managed in the SandRun console. Reword some SandCrew settings text.
- 1c03f5e: Use singular and plural forms for the counts in the Gateway console, so that one item no longer reads as "1 credentials" or "All 1 models healthy".
- 1c03f5e: Correct Gateway console texts that did not match the forms (simulator, statement comparison, sync status, service account and Playground help) and make several English and Korean texts read more naturally.
- 568bac1: Scope SandFlow console CSS under `.sandflow-root`, move the workflow library into `AppSidebar` inside `AppShell`, replace mobile run carousels with a run selector `<select>` at `<= 900px`, replace native confirm dialogs with `AlertDialog`, suppress mobile/touch `autoFocus`, and improve code block horizontal scrolling, step summary alignment, and inline validation layouts.
- 24f81aa: Show the Delino Console logo in the top bar and on the sign-in, loading and authentication error cards.
- Updated dependencies [568bac1]
  - @console/sandflow@0.1.3
  - @console/sandcrew@0.1.9
  - @console/gateway-cloud@0.3.5

## 0.1.3

### Patch Changes

- ed1babf: Add the pure-vector Delino Console interlocking-shell logo to `delino-ui` (`DelinoProduct.Console`) and configure `apps/console/public/icon.svg` as the `@apps/console` favicon.
- b4fedd4: Redesign Delino Console layout with a single-row breadcrumb top bar and update shared organization overview, settings, invitation, and authentication pages using `delino-ui`.

## 0.1.2

### Patch Changes

- d0b744a: Label the button that invites a member "Invite", and ask for confirmation in full sentences before transferring ownership, removing a member or deleting an organization.
- 6ece4f8: Let OwnSand members manage personal API keys separately from organization keys in Console.
- 2e2f9c4: Fix the Korean title of the new invitation link in the console.
- e7f8c84: Use one Korean term for the maximum lifetime of a runner profile in SandCrew.
- e7f8c84: Stop saying that a paused SandCrew session always frees its vCPUs and memory: on some devices it keeps them.
- e7f8c84: Use the usual Korean words for memory and paused in SandFlow.

## 0.1.1

### Patch Changes

- a996709: Add Delino Console for personal and team organizations. Let owners manage product access separately from organization roles. Allow the Console origin on the Accounts API.
- 237b8c5: Open OwnSand, SandRun, SandCrew, SandFlow and Gateway Cloud in Delino Console. Switch products without leaving the selected organization. Retire the separate web apps and their individual sign-in and deployment settings.
- 617e370: Open SandCrew sessions, agent setup and personal settings from the selected organization in Console.
- f208a36: Fix awkward wording in the English, Korean and Chinese text of the console.
- f208a36: Use the same words for runners, runner profiles and sandboxes as the SandRun console, and fix a sentence on the settings page.
- f208a36: Fix the Korean and Japanese names of the manager and the runner profile, and simplify one button label.
- f208a36: Say that runners are not starting instead of "dispatch", and use one term for runners and warm runners in each language.
- 63d390b: Limit the Hybrid installations of each Gateway Cloud account and reject a repeated registration of a name that is in use.
- 6caa80f: Open Gateway Cloud in Console and authorize management and inference against the selected Delino organization. Support organization selection in the Cloud command. Self-hosted installations keep local identities.
- bd4edd2: Use one term for each concept in the Spanish and Brazilian Portuguese translations.
- bd4edd2: Use the glossary terms in the French and German translations.
- bd4edd2: Use one term for each concept in the Korean and Japanese translations, as the shared glossary defines, and ask Korean confirmation questions in the formal register.
- bd4edd2: Use one Simplified Chinese term for each concept, as the translation glossary defines it.
- bafa26b: Keep the Upcoming retirements list on the selected window when replies for earlier windows arrive late.
- d91e9e7: Keep the Catalog selections that a filter hides when the "Select all visible models" checkbox changes.
- d91e9e7: List and label the routes of an alias by `Priority` and `KeyPriority` on the Aliases page, so that the primary route is the one the gateway tries first.
- bafa26b: Load the sync status of providers that are added after the Sync status tab first loaded, and show the loading caption only while a status request is pending.
- a7bd3d5: Show the workspace path byte limit in the profile form in the number format of the selected language.
- 21afe4c: Reword the top-up dispute, macOS guest limit and request requeue messages, and the guides that quote them.
- 3c2ddfa: The API keys page no longer says that there are no API keys when the Active filter hides only revoked keys.
- 3c2ddfa: The enrollment tokens page no longer says that there are no enrollment tokens when the Active filter hides only used, revoked or expired tokens.
- 515df87: Do not send a rejected list continuation token again after the restart from the first page fails.
- 42d517e: Polish the wording of the Gateway consoles. Korean text now uses the formal `합니다` style, Korean and Japanese name an installation consistently with the guides, and several labels in English, Japanese, Chinese, Spanish and Portuguese read more naturally.
- 6781317: Replace policy now starts from the stored policy and changes only the settings that you edit. Before, it reset settings that the form does not show, and filled limits with default values.
- bafa26b: Reload Upcoming retirements on each visit, so that the list follows the Catalog provider filter, and name the filtered provider on the tab.
- 1add82a: Replace all service logos with a unified Delino folded-ribbon vector logo system grounded in the finalized Delino brand mark across web favicons, desktop and mobile Tauri icons, Lino share PWA icons, Gateway console, and shared `delino-ui` brand and app-switcher components.
- d91e9e7: Return the Provider keys filter to All providers when the selected provider loses its last key, so that the table does not stay empty under that label.
- 56e5947: Load the SandFlow editor in Console with the selected organization. Support Accounts authorization for private workflows and background execution. Report first use after a workflow save commits.
- c7eaf19: Show a failed Budget alerts or Audit log load on the Health page only on its own sub-tab.
- 0ec5868: Share the Connect interceptor that sends the access token to the API in `delino-auth`. The web apps behave as before.
- 9cf58c2: The web apps now share the check for a denied Logto session store.
- 91b12a8: Run browser tests for Accounts, OwnSand, SandCrew and SandRun against each console's API and an isolated Postgres database. Share the test runner and reuse the Accounts and SandRun fixtures outside Go tests.
- d91e9e7: Show an exhausted token counter of a provider key as `0 tok left` instead of `— tok left` on the Provider keys page.
- 6781317: Show an empty effective model or provider list on the Policies page as granting nothing, instead of as unrestricted.
- c7eaf19: Report a failed monitoring load on the Health page instead of showing empty alert rules and webhook deliveries.
- bafa26b: Show a failed Upcoming retirements load as an error without also reporting that no model retires.
- 721a5fd: Show `BytesPerToken` and entries with names that end in `token` in the console's raw JSON views.
- 68be05d: Show prepaid balances, usage and alerts in credits. One USD buys 1,000 credits before tax. Enter top-ups and thresholds in multiples of 10 credits. Payments and invoices stay in USD.
- 25d77c4: Move the create sandbox dialog out of the sandbox list page file. The behavior does not change.
- c7eaf19: Keep the Usage breakdown rows in step with the selected Group by after Apply.
- Updated dependencies [bd4edd2]
- Updated dependencies [2fca572]
- Updated dependencies [6e624e5]
- Updated dependencies [624f3d9]
- Updated dependencies [471acbf]
- Updated dependencies [0ec5868]
- Updated dependencies [9cf58c2]
- Updated dependencies [f76691d]
  - delino-i18n@0.1.6
  - delino-ui@0.0.5
  - @delino/accounts-protos@0.0.4
  - delino-auth@0.0.4
  - @console/sandcrew@0.1.8
  - @console/ownsand@0.3.6
  - @console/sandrun@0.4.2
  - @console/gateway-cloud@0.3.4
  - @console/sandflow@0.1.2
