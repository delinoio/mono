# @apps/gateway

## 0.6.6

### Patch Changes

- f5c3918: Keep the workspace picker unselected while it refreshes after the selected workspace is no longer available.
- ec09ca3: Return focus to the navigation trigger when the mobile navigation drawer closes after selecting the already active Gateway page.
- 73407b3: Show the gateway explanation and field for a provider name conflict in Gateway Cloud.
- 318f976: Keep keyboard focus inside the open Gateway Cloud key inspector when a focused version action disappears as its deadline passes.
- fafb76d: Move keyboard focus to the **Route to** control of the new route when adding an alias fallback route, so focus stays visible and the new route stays in tab order before Cancel.
- 5773d2e: Reveal alias validation errors next to the failing control or alert when a keyboard submission is rejected.
- 7e94667: Block the Gateway Cloud alias editor from saving its earlier snapshot after a refresh changes or removes the edited alias.
- 8a8094d: Identify each Playground result card by its requested alias alongside the resolved model, so two aliases that resolve to the same model remain distinguishable.
- 480171f: Show the Shadow comparison report as a side-by-side table with the request count, error rate, latency, tokens, unsettled count and formatted cost of both groups, and keep the raw reply under **Raw JSON**. Mark a cost as partial when the group has unsettled requests.
- b7aad18: Show the chosen provider with the model in the Gateway console **Route** column so requests with the same alias and model remain distinguishable.
- 0437de6: Name each Sync status row sync action after its provider in the accessible name.
- d590175: Localize the model alias comment on the Overview endpoint card in the selected console language.
- 9f6d888: Keep workspace picker labels distinct when a workspace or team name matches a label with an appended workspace ID.
- e6d034d: Scroll a dialog with its long title on short screens so its action buttons and focus indicator stay visible.
- f33386e: Add the team ID to Access workspace labels when two teams in one organization share a name.
- 87ba57e: Disable an open workspace or team creation form and warn when a directory refresh removes its team or organization, or removes `manage` access, while keeping the typed name.
- be680b8: Keep keyboard focus inside an operation dialog while its submission is pending and restore focus after a failure.
- bbd492d: Show a provider whose name matches the All providers label as `Provider: <name>` in the Provider keys filter, so the collapsed filter distinguishes it from the choice that shows every provider.
- e4c1f33: Format the Provider keys cooldown and failed counts with the selected console language's number format.
- ec43b3b: Name the provider key in each Rotate and Revoke row action accessible name.
- 3854efe: Keep the keyboard-focused Provider keys action visible when the table's scroll viewport narrows.
- 70fec34: Refresh an open Provider keys inspector with the current row after the page data reloads, and mark the shown details as an earlier snapshot when the refreshed list no longer contains the key.
- a3fde49: Disable an open provider key revoke form and warn when a list refresh removes its key.
- 675b8ad: Refresh the untouched Aliases simulator sample input when the Console language changes.
- e0dcf6a: Format numbers and dates in the record inspector with the selected console language while keeping identifiers and raw JSON values exact.
- 84b1f33: Accept the subscription fee in the decimal separator displayed by the selected Gateway console language and send it as a decimal USD string.
- c47e512: Name the alias in each alias card action and article accessible name.
- 71a7eec: Apply the pool member order from `pool.list` on Gateway Accounts without waiting for the service catalog, and show **Listed order** only after the order is known.
- 211cd3f: Advance the Accounts next reset when a displayed deadline passes and mark expired usage windows stale until a refresh.
- e5f7ede: Clear the Accounts missing-pool notice when a refresh lists the owned pool again.
- 15c12fb: Focus and bring the Accounts Edit pool failure notice into view when the pool read fails or the pool is missing, so the reason no editor opened is visible from a pool far down the page.
- edb5c16: Keep keyboard focus on the Edit pool button while the pool loads, and return focus to that button when the editor closes.
- cf89df5: Stop an open workspace page dialog from submitting a request after a directory refresh removes the selected workspace, and show a warning until the person selects a workspace again.
- 0a7d0e1: Disable an open model Edit form and warn when a Models Catalog refresh reports that its model is missing, so the submission cannot add a model.
- 79aebc2: Distinguish unpriced usage from confirmed free usage in the Usage spend breakdown. Mark a group with only `unknown` basis requests as **Unpriced**, mark a group that mixes unpriced and priced requests as partial, and mark **Total spend** partial with an unpriced request count.
- 13328c2: Show the hosted organization name with its identifier once in the Access organization list.
- fb4b682: Preserve stored 64-bit policy limits exactly when the Gateway Cloud console replaces an unrelated policy field.
- b2f9423: Keep a policy list entry that contains a comma intact by opening Advanced JSON instead of a Guided comma-separated input that would split it.
- f78d08d: Disable an open virtual key action form and explain the new key status when its primary key becomes inactive, so Rotate and Change key limits send no request for an expired or revoked key.
- b243cce: Include the calendar year in long-range virtual key expiration dates so deadlines in different years remain distinguishable.
- c77c3b4: Show price review confirmations and errors in the selected console language, including when a refresh or model comparison leaves them visible.
- bff3ff5: Count routing limits from the returned policy layers in the Overview setup readiness, so the Policies step matches the limits that Policies displays.
- 43d2774: Preserve the failure reason and request ID of each failed Overview setup check in the setup warning while keeping the other results visible.
- 73501b3: Keep the Overview setup checks available and mark the Requests step unknown when the workspace usage totals fail to load.
- 349ea68: Keep the provider deletion dialog bound to the provider selected on the Providers page.
- 20a04d8: Count each policy layer that contributes to the effective policy, including the direct policy, in the Policies Inheritance breakdown and Raw JSON summary.
- 607fc1d: Keep the request ID in the verification error of a failed Gateway console management request when its response has no JSON body.
- 200de2f: Prefill the Advanced Usage query with the displayed breakdown grouping, and prefill the Usage records Filter dialog with the displayed Usage report's date range and provider, so adding another filter does not widen the report.
- 38258d9: Show a successful Realtime upgrade attempt in the Gateway request trace with success styling.
- 4eb49a9: Reject Usage filter times that do not exist in the browser time zone, such as a time skipped by a forward clock change, and show a localized error instead of sending a shifted bound.
- 7229a34: Show **Unsettled** in the Gateway request trace until the charge is settled. Keep the zero amount visible for settled requests with no charge.
- a4d06d0: Show the field explanation and request IDs of both Usage read failures when both reads fail, in an order that does not depend on which reply arrives first.
- 7bcb02a: Show the Requests total, estimated or unsettled request count, and Usage records tab count in the console's selected number format.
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

## 0.6.5

### Patch Changes

- 2d5ecd9: Keep reconnect guidance neutral until the gateway reports its reason.
- 008bad7: Preserve stored zero-valued tiers when editing an alias route that is already free.
- d949a89: Clear the earlier Playground comparison when a new comparison starts, so the earlier cards do not remain while the new comparison runs or beside its failure.
- d303a7c: Keep the empty Request log guidance to the available actions when the viewer cannot open Playground.
- 5280919: Refresh the Request log after a successful Playground comparison so the completed request appears without a manual refresh.
- 2d810b2: Keep Usage totals and group sums exact and independent of record order when large valid ledger amounts are combined.
- 22784f0: Keep a stored model feature name that contains a comma unchanged when the person edits another field of the model in the Gateway console.
- 58a6e19: Fix Korean politeness and wording in Accounts, Lino, and Gateway UI copy.
- 4498eb1: Cancel an in-progress virtual key policy read when returning to the workspace scope on Policies, so its loading state and error stay out of the workspace policy.
- 4a388ee: Remove the failure feedback and request ID of a failed model comparison when the operator dismisses its selection in the Gateway console.
- 48f37f3: Keep the JSON editor open with a localized error when a limit value cannot appear in its Guided number field.
- f0fe9e7: Keep Guided open with a whole-number error for incomplete or fractional policy limits, so only an intentionally empty input removes a limit.
- 03dec26: Keep a model edit and its unsaved input open when an older model comparison settles in the Gateway console.
- 793636f: Mark virtual key rotation as a destructive action in the dialog.
- 3c1a71c: Explain the local-only restriction in the Gateway alias editor and prevent account pool routes on local-only aliases.
- 6c373f6: Expose the request error as an alert when a provider model status read fails on Models.
- c54bc53: Count every route in an alias in the Overview setup readiness, so an alias with a primary and fallback route counts as two model routes.
- 16c1909: Clear the charge authorization in the Gateway Playground when the operator changes the prompt or virtual API key token, so that each changed set of calls needs its own consent.
- f3518bc: Keep a virtual key with every version revoked in the Revoked badge, count and filter after its expiry.
- 6369ce8: Expose the selected Request log row and its Inspect button to assistive technology, and announce the updated request trace in a named region.
- Updated dependencies [f3484e4]
- Updated dependencies [c304386]
- Updated dependencies [b252e72]
- Updated dependencies [fce5045]
- Updated dependencies [424bbed]
- Updated dependencies [2ce3358]
- Updated dependencies [b442c5e]
  - delino-ui@0.0.13

## 0.6.4

### Patch Changes

- Updated dependencies [f2f39fe]
  - delino-ui@0.0.12

## 0.6.3

### Patch Changes

- 59dc25b: Replace the duplicated Gateway brand mark SVG with `DelinoLogoMark` from `delino-ui/brand-logos`.
- 621c3b3: Expand the desktop `AppShell` and Gateway console layout containers to full viewport width while keeping narrow focused views bounded.
- Updated dependencies [4579124]
- Updated dependencies [eaee1cd]
- Updated dependencies [01a3031]
- Updated dependencies [621c3b3]
  - delino-ui@0.0.11

## 0.6.2

### Patch Changes

- 00667fb: Limit team and workspace creation to manageable parents.
- 3c6be55: Align Gateway Cloud's embedded grid, sidebar context header, mobile drawer, and translation failure banner with Delino Console, pass organization context to embedded products, and use the two-column `AppShellSkeleton` during product bundle loads.
- e30e742: Keep the selected provider key and its upstream account binding when you rotate or reconnect it.
- Updated dependencies [8142a9b]
  - delino-ui@0.0.10

## 0.6.1

### Patch Changes

- e79c506: Clear the previous replacement error and request ID in the Gateway policy form when the operator selects a different target.
- cefd54f: Let pool owners reorder selected accounts when the pool uses the Listed order strategy.

## 0.6.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- Updated dependencies [6b32813]
  - delino-i18n@0.2.0

## 0.5.0

### Minor Changes

- 504c205: Read credential cooldowns from `Block.Until` in `credential.list`. The shared console now uses the current quota, revision, import, usage and retirement fields.

### Patch Changes

- c91dd5f: Clear the optional plan, fee and renewal date when switching subscriptions in Connect account.
- Updated dependencies [53d055a]
- Updated dependencies [fbc6d36]
  - delino-i18n@0.1.10
  - delino-ui@0.0.9

## 0.4.8

### Patch Changes

- cb9e15b: Update provider key cooldown state when its deadline passes while the page is open.
- 941927b: Restore keyboard focus to a remaining alias route after removing a route.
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
- 9b2ab36: Name the model's provider when confirming a pricing decision.
- 4c4b8c8: Reload open model price reviews when a proposal has already been resolved elsewhere.
- d7339db: Correct Gateway console text: the Overview health card reports real requests, not probes, an unknown key quota is not tied to probes, and the alert rules description names every rule kind.
- 6a13dc8: Render the full Gateway Cloud warm wave in the hosted console and Gateway favicon.
- 29e95df: Show effective weights for every candidate in a weighted alias route tier.
- Updated dependencies [2453a60]
- Updated dependencies [68b2ed1]
- Updated dependencies [2bdca0e]
- Updated dependencies [fb6229a]
  - delino-ui@0.0.8
  - delino-i18n@0.1.9

## 0.4.7

### Patch Changes

- 9387c00: Prefill the Advanced Usage query with the displayed report's date range and provider so operators can refine its filters.
- fd50dda: Label the routes of the Gateway alias form in the order the gateway tries them, and show the Priority and Key priority settings that decide that order, so that Edit no longer marks a different route as primary than the route chain does.
- 49d605f: When a Gateway alias route switches to an account pool, hide validation messages for its provider-only fields so the form can report the current issue with the route.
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
- 5b25099: Keep the loading state of Budget alerts and Audit log until their own load settles.
- 0fe1b95: Keep the Gateway operation dialog open while a change is pending so users can see the outcome and copy one-time tokens.
- 5b25099: Keep the applied usage filter on the Records tab after a page refresh.
- 5b25099: Show failed Budget alerts, Audit log and Provider presets loads as errors, not as empty results.
- e8a98d8: Show ephemeral key issuance, limit changes and rotation actions in the virtual key inspector only while the selected key is an active primary key.
- 60639a7: Keep Virtual keys and Overview in sync with key expiry, revoked versions and unavailable parent keys. Keep previous versions active and revocable during their rotation grace period.
- Updated dependencies [97e732f]
- Updated dependencies [e01e178]
- Updated dependencies [74a9514]
- Updated dependencies [ae92256]
- Updated dependencies [f61d39e]
- Updated dependencies [273cbba]
- Updated dependencies [4d1c0fb]
- Updated dependencies [84d497c]
- Updated dependencies [4d81a5c]
- Updated dependencies [ce14318]
  - delino-ui@0.0.7
  - delino-i18n@0.1.8

## 0.4.6

### Patch Changes

- 32b9a8a: Hide the workspace policy on Policies while the policy of a selected virtual key loads or fails to load.

## 0.4.5

### Patch Changes

- fd9af7c: Keep the console session when the browser restores the page from its history cache while tab storage is unavailable, instead of returning to the sign-in form.
- 97d642e: Fix mobile and tablet layouts for Gateway and embedded Gateway Cloud: remove the duplicate sticky top bar when embedded in Delino Console, bridge the grouped slide-in mobile navigation drawer with the host top bar, scope `console.css` rules to Gateway shells, and adapt installation tables, secrets, and forms for narrow viewports.
- 7b410c9: Return to the sign-in form when any console request finds that the session ended, such as a Health sub-tab, Access or Provider presets, and not only the page loader or a dialog.
- Updated dependencies [a1601d9]
- Updated dependencies [4b0908c]
- Updated dependencies [b5c8378]
- Updated dependencies [605bf9a]
- Updated dependencies [6a23d44]
- Updated dependencies [81fd9c9]
- Updated dependencies [6d1e2a8]
  - delino-i18n@0.1.7
  - delino-ui@0.0.6

## 0.4.4

### Patch Changes

- 1c03f5e: Use singular and plural forms for the counts in the Gateway console, so that one item no longer reads as "1 credentials" or "All 1 models healthy".
- 1c03f5e: Correct Gateway console texts that did not match the forms (simulator, statement comparison, sync status, service account and Playground help) and make several English and Korean texts read more naturally.

## 0.4.3

### Patch Changes

- 237b8c5: Open OwnSand, SandRun, SandCrew, SandFlow and Gateway Cloud in Delino Console. Switch products without leaving the selected organization. Retire the separate web apps and their individual sign-in and deployment settings.
- 6caa80f: Open Gateway Cloud in Console and authorize management and inference against the selected Delino organization. Support organization selection in the Cloud command. Self-hosted installations keep local identities.
- bd4edd2: Use one term for each concept in the Spanish and Brazilian Portuguese translations.
- bd4edd2: Use the glossary terms in the French and German translations.
- bd4edd2: Use one term for each concept in the Korean and Japanese translations, as the shared glossary defines, and ask Korean confirmation questions in the formal register.
- bd4edd2: Use one Simplified Chinese term for each concept, as the translation glossary defines it.
- bafa26b: Keep the Upcoming retirements list on the selected window when replies for earlier windows arrive late.
- d91e9e7: Keep the Catalog selections that a filter hides when the "Select all visible models" checkbox changes.
- d91e9e7: List and label the routes of an alias by `Priority` and `KeyPriority` on the Aliases page, so that the primary route is the one the gateway tries first.
- bafa26b: Load the sync status of providers that are added after the Sync status tab first loaded, and show the loading caption only while a status request is pending.
- 42d517e: Polish the wording of the Gateway consoles. Korean text now uses the formal `합니다` style, Korean and Japanese name an installation consistently with the guides, and several labels in English, Japanese, Chinese, Spanish and Portuguese read more naturally.
- 6781317: Replace policy now starts from the stored policy and changes only the settings that you edit. Before, it reset settings that the form does not show, and filled limits with default values.
- bafa26b: Reload Upcoming retirements on each visit, so that the list follows the Catalog provider filter, and name the filtered provider on the tab.
- d91e9e7: Return the Provider keys filter to All providers when the selected provider loses its last key, so that the table does not stay empty under that label.
- c7eaf19: Show a failed Budget alerts or Audit log load on the Health page only on its own sub-tab.
- d91e9e7: Show an exhausted token counter of a provider key as `0 tok left` instead of `— tok left` on the Provider keys page.
- 6781317: Show an empty effective model or provider list on the Policies page as granting nothing, instead of as unrestricted.
- c7eaf19: Report a failed monitoring load on the Health page instead of showing empty alert rules and webhook deliveries.
- bafa26b: Show a failed Upcoming retirements load as an error without also reporting that no model retires.
- 721a5fd: Show `BytesPerToken` and entries with names that end in `token` in the console's raw JSON views.
- c7eaf19: Keep the Usage breakdown rows in step with the selected Group by after Apply.
- Updated dependencies [bd4edd2]
- Updated dependencies [2fca572]
- Updated dependencies [6e624e5]
  - delino-i18n@0.1.6
  - delino-ui@0.0.5

## 0.4.2

### Patch Changes

- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.
- Updated dependencies [81eca3a]
  - delino-ui@0.0.4

## 0.4.1

### Patch Changes

- 8f9ada9: Keep the console text in one catalog and show the names of the usage dimensions consistently.
- 350f74d: Count usage records with an unknown basis as unsettled in the console Usage Requests caption instead of showing "All settled".
- 50078e8: On the Policies page, show only the policy of the selected virtual key when you change the selection quickly.
- cc8825f: List held Hybrid deliveries on the Access page of the console, each with its own **Retry delivery** button.
- c42fb87: Make the console text easier to read in every language.
- 88e03b8: Refresh the revision history on the Configuration page after you apply a configuration or roll back.
- 6e38963: Remove a revoked session from the Active sessions list on the console Access page without a manual refresh.
- 43f3814: Show the earliest scheduled key rotation as the next one on the console Virtual keys page, also when the times have different UTC offsets or fraction widths.
- e534c57: Show only the error when the console cannot load the revision history or your sessions, not a message that none exist.
- f323b2f: Show the console in Korean, Japanese, Simplified Chinese, Spanish, French, German or Brazilian Portuguese. The console starts in the language of the browser. Select another language in the top bar.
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

## 0.4.0

### Minor Changes

- 9d441a2: Review large price changes on the Models page of the console. **Price changes to review** compares the current and the new price. Accept the new price or keep the current one.
- 9d441a2: Add the Accounts page to the console. It shows what is left in each plan window of your own subscriptions, the next reset and the value of your use compared with the fee. Connect a subscription, replace a rejected key and edit a pool on the same page. An alias route can name an account pool instead of a provider.

### Patch Changes

- 9d441a2: Show `Error` on Provider keys for a key whose latest attempt failed, and do not count it as active. A key in cooldown also shows the cause: too many requests, a rejected key or a used-up quota.

## 0.3.1

### Patch Changes

- 11de8f5: Name the field that a management action rejects. The error details contain a message, the path of the field and a hint, for example for an unknown field or a route to a provider that does not exist. The CLI, the console and the Gateway Cloud console show them. The error codes do not change.
- b85f59b: Pool several of your own upstream accounts. `account.connect` registers a service, its key and the pool membership in one step, and an alias route with `Pool` uses every account of the pool that offers the model. An owned account serves only the virtual keys of its owner. `pool.set`, `pool.delete` and `pool.list` manage the pools, with tiers and the strategies `reset_soonest`, `balanced` and `ordered`.
- 5b3445b: Show the usage windows, renewal date, fee and list value of your own subscriptions with `account.usage`. The gateway reads the documented usage APIs of OpenCode Go and MiniMax M Plan and estimates other plans from the recorded use. The `reset_soonest` strategy uses the windows, and the alert kinds `pool`, `credential` and `renewal` watch accounts and pools.

## 0.3.0

### Minor Changes

- abc556b: Add prices, limits and capabilities from models.dev to curated providers every day, and refresh each provider's own model index automatically. A price that drops to zero or changes by more than a factor of 4 waits for a decision in `model.review` and `model.resolve`. Set `MODELS_DEV_URL` to a mirror or to `off` to stop the download.

### Patch Changes

- 4400eaa: Add setup presets for OpenCode Go, MiniMax M Plan, Kimi Code, Synthetic, StepFun Step Plan and Ollama Cloud. Presets name their billing kind and key page. Hosted workspaces can register every curated remote provider, including base URLs with a path.
- 857a7b0: Price cache writes and context tiers separately, and keep manual model values when a provider sync reports different ones. `model.set` accepts `CachedUSD`, `CacheWriteUSD`, `Tiers` and `Clear`.

## 0.2.0

### Minor Changes

- 89fea0e: Let a hosted service embed the workspace pages with its own sign-in, API origin and permitted actions. The self-hosted console does not change.

## 0.1.3

### Patch Changes

- 5beb016: Show the recorded token counts in the console Usage breakdown before filters are applied, instead of zero.
- 0638872: Count a key rotation with an unconfirmed delivery as scheduled on the Virtual keys page, in the Scheduled rotations total, the row badge and the next rotation time.
- 5d429af: Group the console Usage breakdown by customer and run before filters are applied, instead of listing model groups under those labels.
- b6d6ba0: Keep the request and agent run detail panels on the latest selection when replies arrive out of order, and update them after the page refreshes, for example after **Stop run** or **Settle charge**.
- 502fe4a: Keep the alias settings that the console form does not show, such as local-only, strategy, routing rules and route weights, when you edit an alias.
- d6ac739: Mark an alias that failed in a Playground comparison as failed on its card, with the response status and error code.
- 38dde24: Name a stale service with an open incident in the console Active incidents tile instead of showing "All clear".
- 88e7b5d: Show stale and unknown services as such in the Overview workspace health card instead of reporting all models healthy.
- 59fdbb3: Show every content and tool guard rule that applies on the Policies page of the console, for the workspace and for each virtual key. The page no longer renders guard rule patterns.
- 80473bb: Show the real scope, kind, threshold, budget period and spend of each entry in the console Budget alerts list.
- 7b29d5d: Show the complete workspace configuration in the console YAML card, so previewing it without edits reports no changes.
- 0e3376c: Show the configured queue depth and deadline on the Policies page instead of `Default`.
- 9d2f04d: Show a virtual key with an empty model or provider list as granting nothing on the Virtual keys page, instead of as All aliases.
- 76f8ec8: Show the key cooldown on the Configuration page in seconds instead of nanoseconds.
- 2ecdce5: Show the reported tool calls of an agent run in the run trace on the Agent runs page, with the outcome, blocking rule, duration and reporting run of each call.
- 2eb92f0: Head the dialog of a confirmed restore or rollback "Result" instead of the preview title.

## 0.1.2

### Patch Changes

- 2da0cdd: Keep the Gateway console on the current page and tab after a reload. Use the browser's Back and Forward buttons to return to previous views.
- b8ed6b2: Prefill provider endpoints, key requirements and allowed API paths from the Gateway catalog. Show providers with setup defaults first and identify entries that require manual configuration.

## 0.1.1

### Patch Changes

- a201758: Build the React and TypeScript Gateway console with Rsbuild for local development and Linux release archives. Source builds need the console build and the `gateway_console` Go tag to include the web UI.
