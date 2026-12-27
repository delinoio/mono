# @apps/console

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
