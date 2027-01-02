# @apps/accounts

## 0.3.6

### Patch Changes

- da72ded: Announce subscription activation and the late balance update on the billing Overview without moving focus.
- 13508c9: Keep the focused page heading visible after browser Back or Forward to another page.
- f7952c8: Keep the billing account name read-only during creation and restore editing if creation fails.
- 0df9308: Tell billing viewers to ask an owner or admin to continue a pending checkout instead of instructing them to continue it themselves.
- 525f64a: Keep the billing account retry button pending until the refresh settles. Repeated presses reuse the active request.
- f71296b: Block product billing changes while offline and explain that services can be linked or unlinked after reconnecting.
- 7094cf5: Clear a settled checkout failure from the subscription card once a successful subscription read removes the action that can retry it, except an `AlreadyExists` failure that explains the stored subscription.
- 1ba7858: Clear the visible photo upload error when the profile photo is removed.
- 677f871: Move focus to the provider label and announce the new state when a background refresh reverses a connected account action.
- 46537f6: Show the Account ID copy confirmation and failure notice in the language that is active when the copy completes.
- 792102a: Keep the credit grant progress bar track and remaining fill distinguishable in forced-colors mode.
- 3db2850: Describe the current deletion blocker on the disabled Delete account action, so assistive technology identifies why account deletion is unavailable.
- c420a25: Disable new top-ups after a scheduled subscription cancellation reaches its paid period end.
- 4a8bea3: Show the local date and short time for session activity and application authorization rows so rows with the same labels and metadata stay distinct.
- 70d48da: Explain that an offline top-up is queued and that closing the dialog keeps it queued.
- 5ed89d9: Announce the restored Security, Sessions and Connected accounts views in a live region that stays mounted during the fallback notice, and move focus to the section heading when the account API fallback notice clears.
- 9b73605: Follow empty linked organization pages with a continuation token on the billing Overview preview before hiding the section, show the retry when that continuation read fails, and keep the loaded preview visible during a refresh until it returns organizations or an empty list.
- 5174e26: Format the billing account ownership blocker count in the selected language.
- 7cfe6a6: Label desktop Opera sessions as Opera on the Sessions page instead of Chrome.
- a5721d9: Keep a single browser history entry when an invitation link opens on the billing invitation page, so browser Back from the joined account returns to the previous page.
- 0790746: Keep a pending automatic top-up save tracked for its billing account across section navigation so **Save** stays disabled until that save settles.
- 90f8d4e: Keep the confirmed automatic top-up settings and read-only counters after a save when the follow-up settings read fails.
- 6887ebf: Keep the confirmed low-balance alert threshold in the account's cached settings after switching accounts when a later settings read fails.
- c9dd95b: Keep invoice dates and ledger times on the same calendar day and minute just before midnight.
- 380cccc: Keep another billing account's active invoice continuation when an accepted top-up refreshes the paying account.
- 48880dd: Keep a language selected while the Preferences page is loading when the earlier preferences response arrives.
- b231a76: Keep the language load notice visible across in-app navigation until the next language selection starts.
- eb83bb2: Keep the language menu open and preserve keyboard focus when billing account details finish loading.
- 5e50857: Keep the missing billing account recovery view and its billing accounts link when a retry fails, until a successful read returns the account.
- 903c475: Keep a pending profile save tracked across section navigation so **Save changes** stays disabled until that save settles.
- 2a5f070: Keep the saved time zone selectable on account preferences while another option is previewed.
- 99e1937: Keep the current section visible when the sidebar collapses into a horizontal navigation strip or the strip narrows.
- 94b301b: Keep the loaded automatic top-up and alert settings, including unsaved edits, when a settings refresh omits the settings record and show a retryable notice instead of replacing the forms with defaults.
- 91794c5: Keep an unset account language and time zone empty when Preferences saves other fields.
- ecb8eac: Show the browser time zone on billing ledger times so repeated local times during a daylight saving change stay distinct.
- 3e09033: Show available identity details for linked accounts instead of repeating the connected status.
- 7611e9c: Show session device labels in the selected language on the sessions page and in the sign-out confirmation.
- 1d9ad8b: Disable the email and role fields while a billing invitation is sending so the dialog keeps showing the submitted recipient and role.
- f542795: Explain in the low-balance alert description on billing Settings that owners and admins get the email only while their Billing and account notices switch is on in Preferences.
- 41c5195: Match the billing ownership deletion hint to the number of blocking accounts.
- 96f390c: Include each linked organization's ID in its OwnSand settings link name so organizations with identical names remain distinguishable.
- 15444ed: Name the affected device, application or provider in each Sessions and Connected accounts list action.
- 9be6fe3: Name the billing account in the delayed result of a name save, and report a failed name save after leaving its settings.
- dc524ee: Name the affected automatic top-up or low-balance alert settings in settings refresh failure notices and name the read that each retry repeats.
- c7409d1: Clarify that leaving the pending invitation page does not cancel acceptance, relabel the navigation link as returning to billing accounts, and explain that the request continues.
- 37cdf9b: State the 383 KiB profile photo file limit in the upload guidance, leaving room for the data URI prefix and base64 encoding under the 512 KiB encoded data URI limit.
- c6cb581: Trim the Profile username with the same white space as the API server (the set of Go's `strings.TrimSpace`), so surrounding U+0085 is accepted and U+FEFF is rejected before sending the update.
- a174f3f: Use the billing account ID as the visible label when an account name contains only invisible characters.
- d55c025: Label mobile Opera Mini sessions as Opera Mini on the sessions page instead of the generic mobile browser label.
- 1d6dd20: Show an inline Email error when a pasted billing invitation address is wrapped in double guillemets, curly double quotes or fullwidth angle brackets.
- f7db543: Remove the always-on Security alerts setting from the Preferences page because no part of the product sends security alert emails, keeping the Billing and account notices and Product updates switches and their saved values.
- 8ca76b6: Report a saved language whose catalog cannot load when Preferences opens, and keep the working language.
- 4b5d67c: Disable Resume subscription after the paid period ends and explain that linked organizations can no longer use paid features.
- 8489124: Reveal the full label of a keyboard-focused sidebar link in the horizontal navigation strip before the user activates it.
- 22ebd02: Keep unresolved top-ups available for review while entering a new top-up amount.
- 861b66b: Say that session and application grant revocation stops new access while existing access can continue until the current access token expires.
- 7b7c20c: Keep keyboard focus in the Sessions device list when a refresh removes the focused row, and announce the update.
- b10f9d5: Keep sidebar link colors readable in hovered and selected states, including forced-colors mode.
- 6b1cc3d: Stop offering acceptance for an invitation that is no longer valid, explain how to request a new invitation, and offer the billing account list. Keep retry for transient failures and restore acceptance for a fresh link.
- 739efe1: Identify the billing account that the top-up dialog charges, including the account ID when loaded account names match.
- 4a95dc5: Preserve the exact spaces of organization IDs in the usage summary table and ledger so IDs that differ only by repeated spaces stay distinguishable.
- 58ec2c3: Resolve linked organization names in the Usage table by service and exact organization ID, so services that share an organization ID and organization IDs that differ only by letter case each show their own organization name.
- 71ab2c7: Explain the directory slug syntax before product billing changes and reject malformed slugs before sending a link or unlink request.
- a201eb4: Wrap a long service organization ID in Usage ledger details so the full identifier stays visible inside the list on compact and desktop screens.
- 10199c6: Wrap session addresses, authorized application scopes and connected account identities inside their list rows so the full values stay readable on compact screens.
- 7e86195: Keep keyboard focus inside the Usage month picker when the user activates Current month.
- 81edada: Ignore Unicode NEXT LINE characters at the edges of billing account searches.
- a27908d: Keep fractional percentages in the credit grant progress bars.
- 1c93b87: Replace a pending billing invitation list read after a member change so invitations revoked by a demotion or removal disappear when the update finishes.
- 9af4551: Keep the current billing account marker visible in forced-colors mode.
- 8580812: Keep a deleted billing account's settings unavailable when the user goes Back and the account read fails.
- 334216c: Keep wide Usage ledger amounts on one line with horizontal scrolling at phone widths.
- 98d0439: Keep the latest monthly usage total and the previously loaded rows when a later page fails during a refresh.
- 23c0a8b: Refresh linked organizations after linking or unlinking services even when the first list request is still pending.
- c379bf9: Keep a cached billing account list with a failed later page when the account switcher opens for the first time. Retrying or reopening reads only the failed page.
- 84917b2: Keep the previous billing account rows when moving between Home and Billing during recovery from a repeated page token. Show the replacement rows together when the new page chain completes.
- 7485070: Show billing account IDs in the Home preview when account names look the same.
- Updated dependencies [e61e86e]
- Updated dependencies [cdc13e8]
- Updated dependencies [7e24c2d]
- Updated dependencies [26f0930]
- Updated dependencies [86e8c4c]
- Updated dependencies [98dae2e]
- Updated dependencies [94e8349]
- Updated dependencies [8771090]
- Updated dependencies [3c3e621]
  - delino-ui@0.0.14
  - delino-i18n@0.2.1

## 0.3.5

### Patch Changes

- 37e81d5: Restore the billing account search query and filtered list when browser Back returns to `/billing`.
- 43c627a: Keep a dismissed confirmation pending when it is reopened for the same action and target, so pressing its action again cannot send a second request.
- bb66854: Keep a confirmed member role change, ownership transfer or invitation revocation visible in the loaded Members page when the background refresh fails, with its retry notice.
- 332ebea: Focus the billing account heading after switching to a billing account that is not loaded.
- f4f1a39: Keep the keyboard focus where it is when an unavailable Invoices address falls back to Overview.
- 89aa1d4: Keep keyboard focus on the loaded invoice actions after Show older invoices loads another page, so the next Tab reaches the newly loaded invoices in order.
- c304386: Report an explicit selection of the current language from the shared language menu, so the next selection clears a failed catalog notice in Accounts, Console and DeliDev.
- e97e257: Keep the latest invoice selection in the billing tab when pop-ups are blocked.
- 6713af8: Show the user ID for roster members whose names are canonically equivalent, so their rows, role fields, actions and confirmations are distinguishable.
- 5a519ba: Show the product billing success notice in the language active when the request finishes, also when the language changes while the request is pending.
- eb4be5e: Restore keyboard focus after a member role change, a confirmed member removal or an invitation revocation removes or disables the focused control.
- 8fe29af: Return to the page before Accounts in one Back after the sign-in redirect, including the first Console billing handoff.
- 387282a: Skip duplicate history entries when reselecting the current sidebar page and move focus to the page heading like other in-app navigation.
- a492dd4: Clear the invitation email error when the user changes the address.
- a580e1a: Show the active section in the Delino Accounts browser tab title.
- 393a384: Discard a pending billing account list response after a rename so the switcher and list show the saved name.
- ae82684: Keep the loaded billing accounts in an open account switcher and show the localized error with a retry when its refresh fails.
- c1d6c68: Keep a member's role selector disabled while its update and refresh are pending, including after navigating away from Members and back.
- f6a4553: Match billing account search prefixes for Greek names regardless of letter case or the context-sensitive final sigma form.
- 7ace35c: Distinguish same-amount top-up review buttons by a short reference from each attempt's idempotency key.
- fbaf16f: Keep keyboard focus in the top-up dialog when a submission or Review selection replaces the focused control.
- afe478d: Confirm in the billing overview that resuming a past-due subscription only removes its scheduled cancellation and leaves the subscription inactive while a payment is overdue.
- e371e63: Explain in the open top-up dialog that top-ups need an active subscription when a subscription refresh removes active standing, while keeping new charges blocked.
- c6f6a6e: Show an unconfirmed billing account creation as a dialog alert without marking the account name field invalid.
- ae59edb: Refresh the pending invitation list when an open invitation expires while Members stays open, with bounded recovery reads for an expired row that a reply still returns, so expired invitations leave the page without repeated requests.
- 58a6e19: Fix Korean politeness and wording in Accounts, Lino, and Gateway UI copy.
- 0dcb2f3: Share the browser auth context helper between Accounts, OwnSand, SandRun, SandCrew and Gateway Cloud without changing behavior.
- Updated dependencies [f3484e4]
- Updated dependencies [c304386]
- Updated dependencies [b252e72]
- Updated dependencies [fce5045]
- Updated dependencies [424bbed]
- Updated dependencies [2ce3358]
- Updated dependencies [0dcb2f3]
- Updated dependencies [b442c5e]
  - delino-ui@0.0.13
  - delino-auth@0.0.6

## 0.3.4

### Patch Changes

- Updated dependencies [f2f39fe]
  - delino-ui@0.0.12

## 0.3.3

### Patch Changes

- dd4d815: Adopt shared `delino-ui` components (`PageHeader`, `EmptyState`, `ListSkeleton`, `DetailItem`, `DataTableRegion`, `DataTable`, `LanguageSelect`, `CopyButton`, `DialogContent wide`, `delino-ui/icons`) and remove duplicated `[data-theme]` token overrides.
- fd7526d: Correct the Korean particles that follow the product name Paddle.
- fd7526d: Use natural Korean wording for the top-up amount range.
- Updated dependencies [4579124]
- Updated dependencies [eaee1cd]
- Updated dependencies [01a3031]
- Updated dependencies [621c3b3]
  - delino-ui@0.0.11

## 0.3.2

### Patch Changes

- Updated dependencies [8142a9b]
  - delino-ui@0.0.10

## 0.3.1

### Patch Changes

- 232ff9e: Include each member's name in the accessible names of roster actions.
- c2b47f0: Link OwnSand, SandRun, SandFlow and Gateway Cloud together in Delino Accounts. Existing links keep their payer. To add a missing service, link the organization again. If different accounts pay for the services, unlink the other account first. Directory organizations can no longer change billing through the OwnSand link RPCs. OwnSand checks active approvals in batches so a slow scan of individual organizations does not interrupt paid work.
- 716cfff: Apply saved account language and appearance on authenticated pages.
- b560341: Include each pending invitation recipient in its revoke button's accessible name.
- Updated dependencies [c2b47f0]
  - @delino/accounts-protos@0.1.1

## 0.3.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- 6452308: Wait for all billing account pages before showing that a search has no matches.
- 55983c5: Keep a saved Preferences update successful when its language catalog cannot load, and report the catalog failure separately.
- Updated dependencies [6b32813]
- Updated dependencies [832bdf5]
  - delino-i18n@0.2.0
  - @delino/accounts-protos@0.1.0

## 0.2.14

### Patch Changes

- 09b6460: Use the saved subscription payment method for manual top-ups. Remove the extra confirmation link.
- f22328b: Usage summaries now require a recognized meter for the specified service. Restart pagination with an empty page token if a saved token contains an invalid meter. A page with a malformed stored key fails until the data is corrected. The usage table identifies each row by service, organization and meter.
- 7bedfb0: Clarify which account details could not load and where to manage them.
- a0bfa94: Include the current billing account name in the switcher's accessible name.
- d77069a: Continue signing out other devices after an individual failure unless verification is required, and refresh the session list after the operation.
- 6f0e91b: Reload signed-in Accounts tabs when another tab signs in as a different user so each tab loads the current user's account data.
  Keep pending token refreshes from replacing a newer sign-in or restoring a signed-out session.
- 0d3103f: Reject profile photo files that cannot be decoded as images, keeping the current photo preview and saved value.
- Updated dependencies [53d055a]
- Updated dependencies [fbc6d36]
  - delino-i18n@0.1.10
  - delino-ui@0.0.9

## 0.2.13

### Patch Changes

- 7fb3a75: Show when the paid period ended for a past-due subscription on the billing Overview.
- 374f20a: Tell users to copy the account ID manually when clipboard access fails.
- e67c69d: Keep billing usage visible and offer a retry when linked organization names cannot be loaded.
- cf11e42: Focus and reveal the first invalid field after submitting Settings.
- fb79ca6: Show linked organization IDs so organizations with identical names remain distinguishable.
- 7676ee8: Keep large Usage ledger amounts readable on narrow screens.
- 71d0329: Keep the latest profile photo selection when earlier photo reads finish later.
- 31ea646: Open subscription checkout with Paddle.js on Delino Accounts and allow Paddle invoice PDFs in DeliDev. Set the public DELINO_ACCOUNTS_PADDLE_CLIENT_TOKEN repository variable before deployment and use the same Paddle environment as Accounts API.
- ab3c27b: Normalize Unicode and repeated whitespace in billing account search.
- 79a8270: Wrap long billing account names inside the account switcher menu.
- f96970d: Add a localized reload action when browser storage blocks Accounts sign-in at startup.
- fcb3488: Reword unclear account and console text, such as the descriptions of authorized applications and connected accounts and the message for a build without sign-in.
- Updated dependencies [2453a60]
- Updated dependencies [68b2ed1]
- Updated dependencies [2bdca0e]
- Updated dependencies [794579f]
- Updated dependencies [fb6229a]
- Updated dependencies [c51c685]
  - delino-ui@0.0.8
  - delino-i18n@0.1.9
  - @delino/accounts-protos@0.0.6

## 0.2.12

### Patch Changes

- 61fb5a5: Keep supplementary Unicode characters whole in the avatar initials of the profile and the billing account members.
- 60aea67: Open hosted subscription checkout in supported browsers that lack `URL.parse`.
- 6218d56: Clear automatic top-up and new billing account name errors as soon as the values become valid.
- 22e5a39: Show the "Account ID copied." toast only after the clipboard write succeeds.
- cc4594f: Explain on the Danger zone page that team ownership blocks account deletion, instead of showing every check as ready.
- 092c912: Discard an unsaved appearance preview when you leave the Preferences page, so the saved appearance shows again on other pages and after a reload.
- f752d2f: Show instructions for sessions and connected accounts, instead of the security instructions, on those pages when account details cannot be loaded.
- 3200ec4: Move the keyboard focus to the billing account heading after the account loads.
- 0b2d8fb: Show which email address was submitted when an invitation send cannot be confirmed, so the user can identify the pending invitation to revoke even after editing the draft.
- f871656: Keep the confirmed profile and preference values on screen when the read after a successful save fails.
- 8c5dcb7: Show the user ID for roster members whose names differ only by whitespace, so their removal confirmations are distinguishable.
- dab7506: Name the browser of a mobile session on the sessions page. Chrome, Edge, Firefox, Opera and Samsung Internet sessions no longer appear as Safari.
- cc4594f: Give the linked organizations preview list on the billing account Overview page an accessible name.
- 3200ec4: Show the selected item of the phone navigation strip after a page load or a deep link.
- 00772c5: Keyboard focus on the profile page no longer stops on the invisible file input next to Upload photo.
- 9afed86: Keep preference changes made while a save is pending instead of discarding them when the save succeeds.
- f04ee49: Keep profile edits made while a save is pending instead of discarding them when the save succeeds.
- 63aa386: Refresh the billing Overview's linked organization preview when returning from a newer full list, so unlinked organizations disappear and reactivated organizations show as Active.
- 3200ec4: Read the billing account list again when the switcher is reopened after 30 seconds, so renamed accounts show their new names.
- 5524ccd: A top-up retry no longer starts a second charge when it reaches Accounts after the replay window. **Retry top-up** now only returns the outcome of the first request, and says so when there is nothing left to retry. Use **Make another top-up** to buy credits again.
- 6218d56: Find billing accounts whose accented names are typed with a different Unicode spelling.
- 748af22: Show the security alert label once on the Preferences page, so it no longer overlaps the description and the disabled switch aligns with the other switches.
- 84a40b8: Name the sidebar navigation landmark "Account sections" outside a loaded billing account instead of "Billing account sections".
- cc4594f: Mark the current billing account in the account switcher, and show the account ID for accounts that share a name in the switcher and the billing account list.
- 00772c5: Visible profile validation errors now change language together with the rest of the page.
- 748af22: Wrap a long billing account name in the billing account breadcrumb instead of scrolling the page horizontally.
- 748af22: Keep a long billing account name and its Open link inside the deletion checklist on the Danger zone page.
- 2d4127a: Wrap linked organization status badges so the full localized suspension reason stays visible on narrow screens.
- ff7b541: Keep keyboard focus in the billing account switcher when loading finishes, so you can select an account without reopening the menu.
- 4f1de35: Let organization owners connect a billing account for CI jobs, workflow steps, hosted inference and SandFlow run history storage. Show the quantities in usage and ledger entries.
- Updated dependencies [5524ccd]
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
- Updated dependencies [4f1de35]
  - @delino/accounts-protos@0.0.5
  - delino-ui@0.0.7
  - delino-i18n@0.1.8
  - delino-auth@0.0.5

## 0.2.11

### Patch Changes

- 0c81ad5: Show the ended-session notice of a failed subscription resume above the loaded subscription data, like the notices of the other billing sections.
- d5e85d6: Allow the owner to delete a billing account that owes less than $0.01.
- Updated dependencies [a1601d9]
- Updated dependencies [4b0908c]
- Updated dependencies [b5c8378]
- Updated dependencies [605bf9a]
- Updated dependencies [6a23d44]
- Updated dependencies [81fd9c9]
- Updated dependencies [6d1e2a8]
  - delino-i18n@0.1.7
  - delino-ui@0.0.6

## 0.2.10

### Patch Changes

- ddba003: Say that passkeys and account deletion apply to all Delino services, simplify the profile photo limit text, and reword a few account and billing strings.

## 0.2.9

### Patch Changes

- d0b744a: Correct the descriptions on the account pages: which emails the billing notice setting turns off, what a data export contains, where preferences apply, and what the home page service cards do.

## 0.2.8

### Patch Changes

- f721bd5: Show a saved invitation on the Members page after an invitation request fails, so that you can revoke it. When the send could not be confirmed, the invitation form now says so.
- 52b43c9: Add Delino Account management pages (`Profile`, `Security` with passkey management, `Sessions`, `Connected accounts`, `Preferences`, and `Danger zone`) backed by `AccountService` and Logto Account API / Account Center deep links.
- 237b8c5: Open OwnSand, SandRun, SandCrew, SandFlow and Gateway Cloud in Delino Console. Switch products without leaving the selected organization. Retire the separate web apps and their individual sign-in and deployment settings.
- f208a36: Show a suspended organization as suspended, not paused, in Korean and Japanese.
- bd4edd2: Use one term for each concept in the Spanish and Brazilian Portuguese translations.
- bd4edd2: Use the glossary terms in the French and German translations.
- bd4edd2: Use one term for each concept in the Korean and Japanese translations, as the shared glossary defines, and ask Korean confirmation questions in the formal register.
- bd4edd2: Use one Simplified Chinese term for each concept, as the translation glossary defines it.
- 1add82a: Replace all service logos with a unified Delino folded-ribbon vector logo system grounded in the finalized Delino brand mark across web favicons, desktop and mobile Tauri icons, Lino share PWA icons, Gateway console, and shared `delino-ui` brand and app-switcher components.
- 0ec5868: Share the Connect interceptor that sends the access token to the API in `delino-auth`. The web apps behave as before.
- 9cf58c2: The web apps now share the check for a denied Logto session store.
- 91b12a8: Run browser tests for Accounts, OwnSand, SandCrew and SandRun against each console's API and an isolated Postgres database. Share the test runner and reuse the Accounts and SandRun fixtures outside Go tests.
- 68be05d: Show prepaid balances, usage and alerts in credits. One USD buys 1,000 credits before tax. Enter top-ups and thresholds in multiples of 10 credits. Payments and invoices stay in USD.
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

## 0.2.7

### Patch Changes

- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.
- Updated dependencies [81eca3a]
- Updated dependencies [d94298e]
  - delino-ui@0.0.4
  - delino-auth@0.0.3

## 0.2.6

### Patch Changes

- b9e374e: Address users formally ("您") in the Simplified Chinese consoles and app.
- 570a6bb: Address users formally ("usted") in the Spanish consoles, app and website.
- c2a81b3: Share the access token refresh failure handling of the web consoles through `delino-auth`. No behavior changes.
- Updated dependencies [c2a81b3]
  - delino-auth@0.0.2

## 0.2.5

### Patch Changes

- 5bb9349: Show the plural unit name for very large usage quantities in French and Portuguese.
- 3a4556c: Open the hosted Polar checkout page for the subscription instead of the Paddle overlay, and link to the payment page when the bank wants the customer to confirm a manual top-up.
- 12d5c19: Improve the wording of messages and descriptions in Delino Accounts and its translations.
- Updated dependencies [f146801]
- Updated dependencies [52f0aab]
- Updated dependencies [a5d347b]
- Updated dependencies [8b0d814]
- Updated dependencies [1743a24]
- Updated dependencies [20ff96b]
- Updated dependencies [0954341]
- Updated dependencies [e6885d5]
- Updated dependencies [f28f1a9]
  - delino-i18n@0.1.5

## 0.2.4

### Patch Changes

- 1b197c5: Tell users when a selected language cannot load. The language menu now shows a notice in the current language and keeps the current language until another selection succeeds.

## 0.2.3

### Patch Changes

- 4f81c62: Make the billing test fake reject a new top-up with `failed_precondition` when the subscription is not active, like the Accounts API.
- 19bed55: Refresh the balance and credit grants of the mounted Overview every 10 seconds after a manual top-up is accepted, so a credit that posts after the payment is confirmed appears without a reload.
- 19148b9: Explain the whole-cent rule, not the six-decimal limit, when a top-up or alert amount has more than six decimal places.
- Updated dependencies [0b61a62]
  - delino-i18n@0.1.4

## 0.2.2

### Patch Changes

- Updated dependencies [340de9e]
- Updated dependencies [a1e9348]
  - delino-i18n@0.1.3

## 0.2.1

### Patch Changes

- 6515c3c: Do not send a top-up retry whose access-token refresh ends after the retry window, so a late retry cannot start a second charge.
- 4d04393: Show an error notice with a retry on the billing account Overview when the linked organization preview fails to load.
- 9aabf83: Read the subscription again when starting it reports that one already exists, so the stale Start subscription and Continue checkout actions disappear.
- 956accc: Assert that the Overview tab is selected before the held removal response is released in the Accounts removal e2e tests, so the tests fail when the tab transition does not happen.
- af28a0f: Show subscription credit that the payment posts after the subscription becomes active. The overview reads the balance for two minutes after the activation.
- c0419d0: Keep a billing list readable when a page has no rows but the list continues.
- d70407b: Keep the session and offer a retry when the identity provider answers a token
  refresh with a JSON 429 or 5xx response. Before, the console asked the user to
  sign in again.
- 13f87b3: Show the sign-in recovery on `/callback` when the stored Logto sign-in session is an empty string, and clear the pending invitation token. The callback previously treated it as no sign-in in progress and continued to billing.
- 4be814c: Translate the visible validation errors of the Create billing account, Invite member and Top up dialogs again when the selected language catalog finishes loading.
- 7123c92: Keep the session and offer a retry when the identity provider answers a token
  refresh with HTTP 408. Before, Accounts asked the user to sign in again.
- ca13a5d: Show the saved name, alert threshold and automatic top-up settings, not an unsaved draft, when a live refresh changes the caller to a viewer. The draft stays in state, so it returns if the caller regains the owner or admin role.
- ec8ce8d: Validate the Paddle client-side token format during the build: `PUBLIC_PADDLE_CLIENT_TOKEN` must be `test_` (sandbox) or `live_` (production) followed by 27 ASCII letters or digits.
- Updated dependencies [803b324]
- Updated dependencies [4295825]
- Updated dependencies [ff36b53]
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
  - @delino/accounts-protos@0.0.3
  - delino-ui@0.0.3

## 0.2.0

### Minor Changes

- 2048d37: Redesign the Delino Accounts console with the unified Delino Suite shell, lazy billing switcher, URL-synced billing sections, and refreshed page layouts.

### Patch Changes

- 1389c03: Start Logto sign-in automatically when someone opens the app without a session. Keep manual retry and stay signed out after explicit sign-out.

## 0.1.1

### Patch Changes

- 25fb88a: Show the accepted amount input syntax in the billing amount hints and errors in every language.
- 65c3fc6: Correct the billing copy: past-due subscription cancellations no longer promise that the subscription stays active, credit grants show "Credit added" instead of a purchase date, and the billing account deletion requirements mention a top-up payment that awaits confirmation.
- 384ad14: Show the sign-in recovery on the callback when session storage cannot be read.
- 4869187: Keep an explicit list role on the populated billing lists so Safari still announces them as lists, and let the localized credit grant amount wrap inside its row on narrow screens.
- 83f0adb: Describe an inactive subscription as paused or overdue in the billing overview badge and notice, in every language.
- 7023cba: Ignore the result of an invitation acceptance that belongs to an earlier route visit, so it no longer navigates or clears the stored token after the user left and returned to the invitation page.
- bd0f157: Keep the sign-in notice of a newer failed invoice open when an older invoice open succeeds later, so the notice no longer disappears while the session has ended.
- 0c1f87b: Keep the rows of a billing list on screen while its retry after a repeated page token reads the replacement pages, and show the replacement together when the whole chain has loaded.
- d320702: Keep a slow failure of an older invoice click from showing the sign-in notice after a newer click succeeded. The reserved tab of the older click still closes.
- 1219a66: Keep the loaded rows and the retry notice of a billing list that ended with a repeated page token when the window regains focus, the network reconnects or the list remounts, until the user chooses Try again.
- a41fb64: Keep transient access token refresh failures (network errors, timeouts, server errors and rate limits of the token endpoint) as retryable "unavailable" errors that keep the loaded data and offer "Try again", and ask for sign-in only when the session ended.
- 0cae0c5: Show the success text of a billing action in the language that is selected when its request finishes, also after the user left the page that started the action.
- 5766adc: Resume automatic paging of the billing lists after a refresh that replaces an active continuation request with identical data. The usage summary, ledger and invoices show-more buttons also stop requesting a cursor that the list already used and keep the loaded rows with a retry that restarts from the first page.
- fc1e705: Describe that automatic top-up runs when a usage charge leaves the balance below the threshold, whether or not the balance was already below it.
- c93e484: Keep the close callback of each Paddle checkout until its own closed or completed event, so a later checkout does not drop the billing refresh of an earlier one.
- Updated dependencies [938b2d1]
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
  - @delino/accounts-protos@0.0.2
  - delino-i18n@0.1.1
  - delino-ui@0.0.2

## 0.1.0

### Minor Changes

- 9bed02d: Add the billing account management pages: sign in with Logto, create, rename and delete billing accounts, manage members and email invitations, accept an invitation, start the $10/month subscription with the Paddle checkout, cancel or resume it, see the balance, credit grants, ledger and monthly usage, top up credit, set automatic top-up and the low-balance alert, see linked organizations and open invoices.
- 7e05aea: Show the apps in Korean, Japanese, Simplified Chinese, Spanish, French, German and Brazilian Portuguese in addition to English. Delino Site and Delino Docs serve each language under `/<lang>/` and keep English at the existing routes. Delino Accounts, the OwnSand console and the SandRun console select the stored language or the best match for the browser languages, and show a language menu on every page.

### Patch Changes

- 9eb7652: Let users accept a replacement invitation link that opens while the acceptance of an earlier link is still pending. The new link now gets a usable "Accept invitation" button that sends only the new token once.
- ab154ce: Keep the loaded rows of the invoices, usage summary and ledger lists and show an error notice when a request for a later page fails. "Try again" requests the failed page again and appends its rows once, and an ended session offers "Sign in with Delino" instead.
- 0301c74: The "Show more usage", "Show older entries" and "Show older invoices" buttons no longer cancel a refresh of the list that is in flight or read on with the continuation token of the cached last page. The button stays disabled while the list refreshes, and after a failed refresh it stays disabled until "Try again" succeeds.
- a2d4263: Opening `/callback` without a sign-in redirect in progress (a typed address, a bookmark or a reload after the sign-in finished) now leaves the route for `billing`, or for the pending invitation page, and replaces the history entry. Before, the page stayed on an empty `/callback`.
- 868fdb4: Keep the manual top-up dialog closed when payment access returns.
- 939c8c1: Close the create billing account dialog and open the new account as soon as the create request succeeds, instead of waiting for the refresh of the billing account list. The list refreshes in the background, and a failed create still keeps the dialog and the entered name.
- e2da0d3: Close the Leave billing account confirmation when a role refresh shows that the caller is the owner. If the caller later becomes an admin or viewer, they can open a new confirmation.
- 3011e49: Start each invoice button’s accessible name with its visible label and include the transaction ID so users can distinguish invoices that share a date and amount.
- 60ba220: A subscription start whose response arrives after the user left that billing account no longer opens the Paddle checkout. The page still reads its own account data again, and the checkout adapter returns without installing the Paddle event callback or opening the overlay when the request is stale, including while Paddle.js loads. A response for the account the user still views opens its checkout once.
- ed9d4f5: Opening a billing account invitation link now deletes any invitation token that an earlier link left in `sessionStorage`, both on the first load and while the page is shown. Before, a later load without a fragment could accept the earlier invitation. A sign-in return and an address without a token keep the stored token.
- ab154ce: Stop showing "Loading more" for the billing accounts, members, invitations and linked organizations lists after a refresh of a partly loaded list failed. The list keeps its rows and the "Try again" notice, sends no further page request until the retry, and shows "Loading more" again while a page loads after a successful retry.
- 2529262: Keep the selected billing page when a blocked invoice pop-up receives its link after the user leaves Invoices.
- 93ba45f: Keep separate legacy usage rows with the same displayed meter across pages and refreshes.
- 8b72450: Keep a replacement billing invitation link through its sign-in redirect when the acceptance of an earlier link settles meanwhile. The late result of the earlier request no longer deletes the stored token of the new link, so the sign-in return opens the invitation page and the next acceptance sends the new token.
- d5e0c19: Keep one retry in progress when a later page of billing accounts, members, invitations, or linked organizations fails to load. The loaded rows stay visible, and the retry continues from the failed page.
- 99dd5cb: Share session recovery across sign-in controls. Show a retry when shared sign-out fails to start.
- eb10246: Refresh monthly cap usage in open billing settings when a new UTC month starts.
- 58a5ad8: Show the automatic top-up total as monthly cap usage in billing settings. Clarify in the UI and API documentation that automatic top-ups in progress count toward the monthly cap.
- e1cf6be: Keep Billing, the language menu, and Sign out within the screen on narrow layouts.
- 1ec97e8: Open the subscription checkout without waiting for credit reads to refresh, and open it in the language that is selected when the overlay opens. A slow balance read no longer holds Start subscription and Continue checkout pending, and a language switch while the request or Paddle.js load is pending now reaches the checkout.
- 24f90dc: Reject empty credentials in Accounts API and Logto origins. Reject backslashes in the Logto endpoint scheme separator.
- e94c348: Preserve the current page when a billing account deletion or leave completes in the background.
- 1c57683: Keep billing list refreshes active during automatic pagination. Load the next page after the refresh succeeds.
- b23ff79: Show the current billing account name after a successful refresh, including when another member renames the account while you save.
- 429878d: Show the new pending invitation when an invite is sent while the invitation list is still loading.
- 8ec1122: Offer a new sign-in when the sign-in callback fails.
- bcbace0: Show a retryable error when a billing account reply omits the account details. If the page has loaded, keep its selected tab and open dialog during the failed refresh.
- b9ab0aa: The billing sign-in view now shows an alert when sign-in fails before the redirect starts, for example when the Logto tenant is unreachable. Before, "Sign in with Delino" showed nothing. The button stays usable and the next attempt clears the alert. A build without a Logto registration still shows that sign-in is not configured.
- e146e34: The invitation form now shows the server message `too many invitations; try again later` when `CreateInvitation` fails with `resource_exhausted` because the inviter or the address reached its 24-hour invitation limit. The dialog stays open with the entered address. Other `resource_exhausted` errors still show "Too many requests. Wait a moment and try again."
- b9ab0aa: The invitation page now shows an alert when sign-in fails before the redirect starts, for example when the Logto tenant is unreachable. Before, "Sign in to accept" and the sign-in button of an ended session showed nothing. The buttons stay usable, the pending invitation is kept for the retry, and the next attempt clears the alert.
- ab154ce: Offer "Sign in with Delino" instead of "Try again" when a later page of the billing accounts, members, invitations or linked organizations list fails because the session ended. The loaded rows stay, and any other page failure still offers "Try again" for the failed page.
- 7742a96: Keep the Accounts home usable when the browser blocks local storage. Explain why sign-in is unavailable on billing and invitation routes.
- 9241b0a: Show localized Unknown labels for unrecognized billing enum values.
- 1c7b0e2: Show a sign-in failure with a way to sign in again on the callback route when the stored Logto sign-in session is malformed or has an invalid shape, and delete the pending invitation token, instead of rendering nothing.
- 135fe41: Refresh the Usage month picker within one minute of a forward clock correction across a UTC month boundary while the tab is visible.
- 8995768: Make the billing Usage table focusable with Tab so keyboard users can scroll to the Cost column.
- de48f39: Keep billing member names and roles visible while Delino Accounts identifies the signed-in user. Role changes, removal, ownership transfer and Leave become available according to the user's role once Accounts knows their ID.
- 42c637b: A complete list (billing accounts, members, invitations and linked organizations) whose later page failed now waits for "Try again" when the tab regains focus. Before, the focus refetch cleared the failure and requested the failed page again without the user's retry. A list without a failed later page still refetches on focus.
- 1130e5d: The billing account name check now removes the same leading and trailing white space as the API server (the set of Go's `strings.TrimSpace`). Before, it used `String.prototype.trim`, which keeps U+0085 and removes U+FEFF. A name with a leading U+0085 is now trimmed and accepted like the server does, and a leading or trailing U+FEFF is kept and counted in the 100-character limit.
- 1130e5d: The billing settings now reject an amount above $9,223,372,036,854.77 (the largest whole-cent value of the signed 64-bit API field) with the inline message `Enter at most $9,223,372,036,854.77.` before they send a request. This covers the alert threshold and the automatic top-up threshold, amount and monthly cap, also when automatic top-up is off. Before, such a value reached the server and showed a generic error. The $10,000 maximum of a top-up amount still applies.
- 98d2751: Delete a pending billing account invitation token from `sessionStorage` when the app loads outside the invitation flow (an abandoned sign-in redirect or the reload after sign-out) and when the sign-in callback fails, so a later sign-in no longer lands on an old invitation.
- 5ad9e12: Fix the confirmation and form dialogs of the web app. A confirmation dialog disables its confirm button while the action runs, so a double click runs a destructive action once. A form dialog that closes during a submission and opens again starts with an enabled submit button and without the failure of the earlier submission. A failure that arrives after the dialog closed or opened again no longer shows.
- 09db6d8: A failed background refetch (a window-focus refetch, a poll, or the refetch after a change) no longer replaces the billing account page or one of its sections with an error. The loaded data, the selected tab, the open dialogs and the typed input stay, and a retryable error notice shows above them. A refetch of the account that fails with `NotFound` or `PermissionDenied` still replaces the page.
- eb11472: Refresh a pending subscription on the billing Overview without a reload. While the subscription is `PENDING` and the tab is in the foreground, the page reads it every 2 seconds. When it leaves `PENDING`, the page reads the balance and the credit grants again, so the Top up action and the new credit appear as soon as Paddle confirms the payment.
- 664fe80: Read every page of the billing account, member, invitation and linked organization lists, so that an item after the first 200 shows and works. A failed later page keeps the loaded rows and offers a retry that resumes at the failed page.
- 11e39e5: A billing request that fails with `Unauthenticated`, for example after the Logto access token could not be refreshed, now shows a "Sign in with Delino" button in place of "Try again". Before, the user could only retry a request that could not succeed. On the invitation page, the button also saves the invitation token again so that the sign-in redirect returns to it.
- 2c4ea8a: Select the Overview tab of a billing account page when a role change hides the selected tab.
- a9a8f19: Distinguish billing members who share a name and keep member role controls usable while a change is pending. Refresh stale invitation lists, show send confirmation promptly, and use the current language for billing success notices and Settings validation.
- dcc3c85: Show a valid USD amount example in French, German, Spanish, and Brazilian Portuguese billing forms.
- 14bb2d4: Preserve replacement billing invitation links, show recovery when a successful response omits the account ID, and refresh billing accounts after acceptance.
- da4d36f: Prevent overlapping sign-in attempts from billing session and callback recovery.
- c69c9fc: The global link rules (`a`, `a:hover`, `a:focus-visible`) now skip anchors that render a `delino-ui` Button (`a:where(:not(.dui-button))`, which keeps the specificity of the plain rules, so one-class link rules such as `.list-link` and `.button-link` still win). Before, the "Open billing" toast action in the OwnSand console took the link color on the accent background, so its text was unreadable (the same color in light mode). It now shows white text on the accent background in light and dark mode, and other links keep the link color and the hover underline. The `delino-accounts` stylesheet has the same fix, but it has no Button rendered as a link at this commit, so its effect there is covered by a stylesheet test only.
- abc65e1: Cap the Select popup at the viewport width minus 16px, even when the trigger is wider.
- 8997df6: Explain the limits for automatic top-up when it is on and how blank fields are saved when it is off.
- 199a696: Clear old sign-in session data after a successful Logto return so revisiting the callback takes users to the intended page.
- 2e54d82: Clear a settled subscription checkout error when the view loses payment access or changes billing account. The error does not return when access returns, and a new checkout can still show its own failure.
- 681f6f3: Close open subscription cancellation, member removal, and ownership transfer confirmations when a refresh shows the action is no longer available.
- 90c6f79: Update the pristine low-balance alert field after a successful confirming read, even when it returns the previous threshold in the same clock tick.
- 40c06a9: Keep loading billing list pages when a fast response arrives before the app renders the loading state.
- 157d5c4: Reject an enabled automatic top-up amount above $10,000 in the settings form with "Enter at most $10,000.00." before it sends a request, like the API server does. A disabled setting still keeps any whole-cent amount.
- 88c4c06: Stop an invoice link from navigating the billing page when the user closes the blank invoice tab before the link arrives. The link is now discarded in that case, while a blocked pop-up still opens the invoice in the billing tab and an open tab still receives it.
- ed7af49: Keep the unsaved inputs of the automatic top-up settings form when a refresh changes only the read-only counters (charged this month and failed top-ups in a row). The counters still update, and a change to a saved value or a save still resets the form to the server values.
- e93a6f1: Open the billing account list before refreshing the cached queries when a viewer or admin leaves a billing account, so the page no longer flashes the not-found notice and the left account is not listed.
- 34ae599: Show the saved values in the automatic top-up settings form after a successful save, so that an equivalent entry such as `50` becomes `50.00`. A rejected save keeps the draft and shows the error.
- 3e754fa: Keep the upper limit of the usage month picker current while the billing page stays open. When the UTC month changes, or the tab becomes visible again after a rollover whose timers were delayed, "Next month" becomes available without a reload and the selected month stays. Selecting the new current month requests that month and disables "Next month" again.
- bc62556: Wrap long billing account names in the billing account list and the account heading instead of overflowing the page, keep the role badge visible and scroll the account section tabs on narrow screens instead of the whole page.
- cffa867: Keep the usage, ledger and invoices "show more" buttons disabled while a refresh of the list is paused offline, so the next page uses the token that the refresh returns.
- 876c5ee: Close the subscription cancellation confirmation when a refresh shows that cancellation is already scheduled or complete.
- ace34f3: Stop offering a manual top-up retry once 24 hours of monotonic time have passed since the first submission, even if the browser wall clock moved backward.
- ca8f6d6: Clarify that each subscription payment adds up to $10.00 in credit based on the amount paid after discounts and before tax.
- 8532015: Focus the enabled autofocus field when a disabled field comes before it in a dialog. An autofocus field also receives focus when a form reveals it inside an open dialog.
- 0c49df1: Focus the first eligible `autoFocus` field when an AlertDialog, Drawer or Popover opens. An inert marked field no longer hides a later eligible field, and a close button that comes first no longer takes focus from a marked field in a Popover.
- 0b41d4e: Show the subscription price in the create-account dialog formatted for the selected language, from the same default price as the billing overview.
- 8fb917f: Show a notice instead of navigating to an invalid route when a create billing account response has no account ID.
- cc6b3ac: Keep loaded billing rows and the continuation notice when the connection returns or the user reopens the cached list. Retry resumes at the failed page.
- 5e7f4a2: Keep billing list refresh retries active until the request settles, even if the user presses Try again repeatedly.
- bc0cd40: Keep Overview selected when invoice access returns on an open billing account. Users can select Invoices again when it becomes available.
- d749491: Stop pending subscription checkout when the billing view loses payment access.
- 1cba492: Keep the latest language choice when a catalog is still loading.
- 3823fe8: Keep billing invitation acceptance pending when the same link reopens. Open the joined billing account when the original request succeeds.
- 0a40407: A top-up, invitation or billing account creation request that succeeds after its dialog was closed no longer closes or resets the dialog that the user opened again, clears the new draft, opens the new billing account or shows its success toast. The billing data still refreshes, and a success in the current dialog behaves as before.
- ca5213a: Keep the route the user selected when a sign-in exchange finishes after they left the callback page.
- e00e3db: Announce when an async button is still pending in the selected app language.
- 4e60650: Show billing action failure toasts in the current language when a request fails after a language switch.
- 347b8dc: Offer the sign-in button when opening an invoice, resuming the subscription, changing a member role or revoking an invitation fails because the session ended.
- cd0f355: Preserve newer automatic top-up edits when a settings refresh confirms a save before its response arrives.
- 46e90fc: Keep edits made during an automatic top-up save and its confirming refresh so they remain available for the next save.
- 3dbb778: Keep newer billing account name edits when a save finishes.
- 68f6ab6: Keep the selected page when billing account creation succeeds after the user leaves the billing page. The new account appears on the next billing list visit.
- 808254d: Preserve repeated leading slashes when clearing invitation fragments and SandRun GitHub setup queries.
- ba83763: Preserve new low-balance alert edits while a previous save and its refresh finish.
- 4ba33d5: Keep unresolved manual top-ups available after closing the dialog. Retry with the original amount and payment key, or explicitly start a separate payment.
- c0e133b: Restore focus to the button that opened an alert dialog or drawer containing an autofocus field. Autofocus also works for fields beside a closed dialog.
- f74c6ff: Keep the latest billing invitation when another invitation link opens in the same tab during sign-in.
- 5250de6: Keep the subscription checkout action disabled while a checkout opens, even if a status refresh hides and shows the action again.
- 91b8798: Show the saved automatic top-up settings when the confirming refresh follows an independent refresh during the save. Preserve edits made after the independent refresh.
- 87c10cf: Retry the Paddle.js script load on the next checkout attempt after a transient script error.
- 63e42e7: Return to the billing list after a billing account is deleted or left from a URL that spells the account ID in a different letter case.
- e7a42e0: Refresh automatic top-up cap usage when Billing Settings reopens in a new UTC month.
- 192ebd3: Show the new balance after a manual top-up when the first balance read was still loading. The accepted top-up now cancels that read, so a response from before the payment can no longer count as fresh.
- b982d17: Refresh the billing list after a user deletes or leaves an account, even when the first list request is still in progress.
- 29ae182: Update the selected option label when its text changes while the Select list is closed.
- 4e18f3d: Refresh the open billing account list after creating an account or accepting an invitation, even while the first list request is still pending.
- 5a07f86: Refresh the pending invitation list when a revoke fails because the invitation is no longer pending.
- 512cfb3: Refresh an uncached balance after a subscription leaves pending. The Overview cancels a first balance read that predates the payment before it refreshes the credit reads.
- 4fe719d: Update the monthly usage total when the next page of usage loads.
- e01c686: Reject a `PUBLIC_LOGTO_ENDPOINT` whose path the URL parser collapses to `/`, such as `/tenant/..`, `/%2e` or a backslash path, so the build fails instead of silently using the origin of a value that was not a bare origin.
- 99360ce: Remove the failed Paddle.js script when it loads without the Paddle global. Continue checkout can then load a fresh script and open the pending transaction.
- edb64f6: Keep a billing invitation pending when users open another invitation and then return to the first one.
- 767c9fb: Return focus to the opener when a dialog with an autofocused input closes.
- 5f88a90: `SelectOption` now shows the text of interpolated children (for example `{os} base image`) in the trigger and in the option list instead of the raw option value, and accepts an explicit `label` that overrides the children text. An option without text still shows its value. The OwnSand Create sandbox Source select shows the readable names on every open.
- d0a3339: Show a nonempty `SelectOption` label in both the list and the selected trigger. When the label is omitted and the child text is blank, show the option value in both places.
- b7c7d75: Skip inert autofocus fields when a dialog opens so the first eligible marked field receives focus.
- 62b5481: Stop reading a list when the server returns a continuation token that the list already used. The loaded rows stay with the retryable "Some items did not load" notice, and "Try again" reads the list again from the first page instead of looping forever.
- 34c91ca: Make the billing account name field follow the refetched account name until the user edits it.
- 524e7bd: Use English plural rules when a translated plural group falls back to English.
- b90967c: Show an inline Email error for malformed billing invitation addresses before sending an invitation request.
- de7871f: Show an error when Paddle cannot open subscription checkout and let users retry with Continue checkout.
- 6bb56a1: Wrap large billing balances on narrow screens so the full amount fits inside the Balance card.
- cfaa094: Wrap a dialog title that has a word without spaces (for example a 100-character organization, template or API key name) inside the dialog panel instead of widening the panel, and keep the select option list inside the viewport by capping its width at the viewport minus 16px and wrapping long option names.
- 5bdb3d9: Keep toast messages and controls visible on narrow screens. Long labels wrap within the toast, and controls move to later rows when they need more room.
- Updated dependencies [ec0f296]
- Updated dependencies [58a5ad8]
- Updated dependencies [b6a690e]
- Updated dependencies [fcf4ad0]
- Updated dependencies [cd8c04d]
- Updated dependencies [abc65e1]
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
- Updated dependencies [18cbeab]
- Updated dependencies [3150fa7]
- Updated dependencies [68d3d02]
- Updated dependencies [bb2fa89]
- Updated dependencies [c6d1bb6]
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
- Updated dependencies [37f8eab]
- Updated dependencies [21efea9]
- Updated dependencies [767c9fb]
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
  - @delino/accounts-protos@0.0.1
  - delino-ui@0.0.1
  - delino-i18n@0.1.0
