# @apps/gateway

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
