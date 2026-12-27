# delino-gateway

## 0.7.3

### Patch Changes

- c00438c: Build managed video links from a configured public origin. Set `PUBLIC_ORIGIN` so that `polling_url`, `urls` and `unsigned_urls` are absolute links. The hosted API defaults to `https://gateway.api.delino.io`.
- 32b9a8a: Hide the workspace policy on Policies while the policy of a selected virtual key loads or fails to load.

## 0.7.2

### Patch Changes

- 2fd2316: Reject inference requests with a missing or invalid API key before the Gateway reads the request body.
- fd9af7c: Keep the console session when the browser restores the page from its history cache while tab storage is unavailable, instead of returning to the sign-in form.
- ad4d782: Rebuild multipart upload bodies from the validated fields before forwarding them, so that a provider reads the same fields that the Gateway checked.
- 3a4065e: Let a provider model that the Gateway marked unhealthy recover without a probe: after a cooldown, one request tries the model again.
- d059129: Keep `login` polling when the TLS handshake with the Logto token endpoint times out. The poll interval doubles, as for a TCP connection timeout, instead of ending the sign-in.
- 97d642e: Fix mobile and tablet layouts for Gateway and embedded Gateway Cloud: remove the duplicate sticky top bar when embedded in Delino Console, bridge the grouped slide-in mobile navigation drawer with the host top bar, scope `console.css` rules to Gateway shells, and adapt installation tables, secrets, and forms for narrow viewports.
- 7b410c9: Return to the sign-in form when any console request finds that the session ended, such as a Health sub-tab, Access or Provider presets, and not only the page loader or a dialog.

## 0.7.1

### Patch Changes

- c0ce100: The command help and the agent skill now say that Gateway Cloud needs `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` with your own sign-in.
- c0ce100: Reword a few messages of the command, its local key page and its MCP server.
- 1c03f5e: Use singular and plural forms for the counts in the Gateway console, so that one item no longer reads as "1 credentials" or "All 1 models healthy".
- 1c03f5e: Correct Gateway console texts that did not match the forms (simulator, statement comparison, sync status, service account and Playground help) and make several English and Korean texts read more naturally.

## 0.7.0

### Minor Changes

- db31653: Bind provider secret references to an approved provider origin. **Breaking:** add `Origin`, the origin of the provider's base URL, to every `SECRET_STORES` entry with the purpose `provider`. Until you add it, the gateway does not read that secret.

### Patch Changes

- fa183b9: Apply the queue priority and arrival order when a fallback takes capacity in a new scope.
- 8f9ab96: Check the model that a batch input file names against the grants and prices of the key before the batch starts, and record the reported batch usage once. A batch input file must use the `batch` purpose and name one model. Files uploaded earlier must be uploaded again before they can start a batch. Status reads no longer record the usage of a batch again on each poll.
- 7e17ad3: A mask rule now blocks tool call arguments that have duplicate JSON keys or more than 128 nesting levels, with status 403. Before, the gateway could release them as invalid JSON.
- db3ea64: Reword unidiomatic `delino-gateway` messages, such as diagnosis results, policy previews and MCP tool descriptions.
- 7e17ad3: A policy with content rules now refuses audio output with status 403, because the gateway cannot examine audio. To keep audio output, use a policy without content rules.
- 003c258: Send the incident webhook of a continuing open incident only once, also after the acknowledged delivery leaves the 30-day retention.
- 1673ff8: Derive backup archive keys outside the installation write lock, so that `backup.create` and `backup.restore` no longer delay other changes. The archive format does not change.
- 003c258: Discard held webhook deliveries 30 days after the hold, and report the number of discarded deliveries in `monitor.get`.
- 1673ff8: Limit the stored management audit log: keep only the newest refused and anonymous management calls, and keep the total of refused calls for each action and outcome. Authenticated management actions stay until `AUDIT_TTL`, as before. The installation-wide `audit.list` returns the totals.
- 6caa80f: Open Gateway Cloud in Console and authorize management and inference against the selected Delino organization. Support organization selection in the Cloud command. Self-hosted installations keep local identities.
- 75f1462: Look up managed files, batches, videos and responses faster when the gateway rewrites a provider result with many references, such as a list page or a stream with many events. Handles and output do not change.
- 1673ff8: Check passwords outside the installation write lock, so that sign-in, invitation and recovery requests no longer delay other changes. Each process also limits how many password derivations run at once.
- 8f35320: Reject inference requests with a missing or invalid API key without waiting for other requests that update Gateway state.
- 6a214e3: Name the policy link field of both service searches in the installed agent skill.
- 003c258: Keep public status labels unambiguous across workspaces: reject a label that another workspace publishes, and number labels that two workspaces already share.
- bd4edd2: Use one term for each concept in the Spanish and Brazilian Portuguese translations.
- bd4edd2: Use the glossary terms in the French and German translations.
- bd4edd2: Use one term for each concept in the Korean and Japanese translations, as the shared glossary defines, and ask Korean confirmation questions in the formal register.
- bd4edd2: Use one Simplified Chinese term for each concept, as the translation glossary defines it.
- 8f9ab96: Keep the reservation of a completed stream that reports no usage, instead of settling it at the admission estimate. Reconcile such a request with `usage.reconcile`, or have chat completion clients set `stream_options.include_usage`.
- 7e17ad3: Content rules now examine tool call arguments in the same way in all encodings, including object keys, numbers and literals. A rule can now block or mask arguments that it ignored before, for example Anthropic `input` and Gemini `args`. A mask that cannot keep the arguments valid JSON blocks the call with status 403.
- fa183b9: Keep the provider and credential rate accounting of an attempt that was sent when the request falls back to another route.
- bafa26b: Keep the Upcoming retirements list on the selected window when replies for earlier windows arrive late.
- d91e9e7: Keep the Catalog selections that a filter hides when the "Select all visible models" checkbox changes.
- d91e9e7: List and label the routes of an alias by `Priority` and `KeyPriority` on the Aliases page, so that the primary route is the one the gateway tries first.
- bafa26b: Load the sync status of providers that are added after the Sync status tab first loaded, and show the loading caption only while a status request is pending.
- a53e54f: Reword the descriptions of audit.list, plan.route and the credential endpoints field.
- 42d517e: Polish the wording of the Gateway consoles. Korean text now uses the formal `합니다` style, Korean and Japanese name an installation consistently with the guides, and several labels in English, Japanese, Chinese, Spanish and Portuguese read more naturally.
- 6781317: Replace policy now starts from the stored policy and changes only the settings that you edit. Before, it reset settings that the form does not show, and filled limits with default values.
- cd115b0: Price Anthropic cache writes by their lifetime. Without `CacheWriteUSD`, a 5-minute write now costs 1.25 times the input price instead of the input price. A 1-hour write now costs 2 times the input price, or `CacheWriteUSD` if that is higher. Before, `CacheWriteUSD` priced 1-hour writes. Records that were settled before the upgrade keep their amounts.
- da0fe34: Keep owner protection for an organization owner who also has a team role. A team admin can no longer change, remove or transfer the team role of an organization owner.
- eee4781: Show who applied each configuration revision. `config.history` now returns the `Actor` of each revision that is applied or rolled back after this change.
- bafa26b: Reload Upcoming retirements on each visit, so that the list follows the Catalog provider filter, and name the filtered provider on the tab.
- 1add82a: Replace all service logos with a unified Delino folded-ribbon vector logo system grounded in the finalized Delino brand mark across web favicons, desktop and mobile Tauri icons, Lino share PWA icons, Gateway console, and shared `delino-ui` brand and app-switcher components.
- f0e47fd: A Responses request that names a provider conversation or container is now refused, including a `code_interpreter` tool with a container ID. A container with `type: auto` still works.
- d91e9e7: Return the Provider keys filter to All providers when the selected provider loses its last key, so that the table does not stay empty under that label.
- c7eaf19: Show a failed Budget alerts or Audit log load on the Health page only on its own sub-tab.
- d91e9e7: Show an exhausted token counter of a provider key as `0 tok left` instead of `— tok left` on the Provider keys page.
- 6781317: Show an empty effective model or provider list on the Policies page as granting nothing, instead of as unrestricted.
- c7eaf19: Report a failed monitoring load on the Health page instead of showing empty alert rules and webhook deliveries.
- bafa26b: Show a failed Upcoming retirements load as an error without also reporting that no model retires.
- 721a5fd: Show `BytesPerToken` and entries with names that end in `token` in the console's raw JSON views.
- c7eaf19: Keep the Usage breakdown rows in step with the selected Group by after Apply.
- a2d6618: Update `github.com/jackc/pgx/v5` to 5.14.0 (GHSA-w722-7wvf-5whx,
  GHSA-xj8m-whmx-jxhc, GHSA-6h54-xp68-7vc5).

## 0.6.4

### Patch Changes

- 7398ec5: Include the shared UI package when building the embedded Gateway console for Linux releases.
- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.

## 0.6.3

### Patch Changes

- 27cf91b: Build with Go 1.26.12, which fixes GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in the standard library.
- c9cfd6d: Update `golang.org/x/net` to v0.64.0 (GO-2026-7051, GO-2026-7052).

## 0.6.2

### Patch Changes

- f4b196e: Apply tool policies to the `web_search_options` field of Chat Completions requests. The gateway checks it as a tool with the name and type `web_search`, so a policy that does not allow this tool now rejects the request before the provider call.

## 0.6.1

### Patch Changes

- 8f9ada9: Keep the console text in one catalog and show the names of the usage dimensions consistently.
- 350f74d: Count usage records with an unknown basis as unsettled in the console Usage Requests caption instead of showing "All settled".
- f1635b2: Text output of `delino-gateway` now shows control and format characters in nested values and keys as escape sequences. `--json` output does not change.
- 2989ce3: Guard policies now group streamed fragments by the numeric value of their index, so that `1` and `1.0` name the same tool call. A guarded stream with an invalid index fails.
- ab147d3: Apply guard rules to tool call arguments that write characters as `\u` or `\/` JSON escapes. A `mask` rule now masks such content and a `block` rule now blocks the call.
- 6cc105b: Apply tool name and type policies to Anthropic `mcp_tool_use` blocks. A denied or unlisted MCP tool name now blocks the request or response. These blocks have the tool type `mcp`.
- aa33a1d: Guard rules now check a streamed audio transcript as one assembled text, so a match that spans two frames is found.
- 50078e8: On the Policies page, show only the policy of the selected virtual key when you change the selection quickly.
- e70909e: Fix errors on Windows when several `delino-gateway` commands use a saved login at the same time. A command could fail with "cannot read the saved logins", and a refreshed login could fail to save.
- cc8825f: List held Hybrid deliveries on the Access page of the console, each with its own **Retry delivery** button.
- 36db01d: Apply tool policies to both spellings of a Gemini built-in tool, such as `googleSearch` and `google_search`, and to `executable_code` parts.
- c42fb87: Make the console text easier to read in every language.
- 3845e85: Keep a Realtime session open while either side sends frames. `IdleSeconds` no longer ends a session because the client is silent while the provider still streams.
- 88e03b8: Refresh the revision history on the Configuration page after you apply a configuration or roll back.
- 6e38963: Remove a revoked session from the Active sessions list on the console Access page without a manual refresh.
- 48ad03b: Report an image, speech or transcription event stream that closes before its final event as an uncertain attempt, not as a completed one.
- c27377f: Make the command help, some messages, the agent skill and `llms.txt` easier to read.
- 43f3814: Show the earliest scheduled key rotation as the next one on the console Virtual keys page, also when the times have different UTC offsets or fraction widths.
- e534c57: Show only the error when the console cannot load the revision history or your sessions, not a message that none exist.
- f323b2f: Show the console in Korean, Japanese, Simplified Chinese, Spanish, French, German or Brazilian Portuguese. The console starts in the language of the browser. Select another language in the top bar.

## 0.6.0

### Minor Changes

- cbc092e: Connect your own AI subscriptions with `delino-gateway account connect`. The command takes the key from standard input, a hidden prompt, a one-time local page or the OpenRouter sign-in, checks it and shows what is missing. `account list`, `status`, `reconnect` and `remove` manage the accounts.
- e9c67d3: Return a public text for AI agents at `GET /llms.txt`. It explains how to send requests and how to operate the gateway, and links the documentation.
- e9c67d3: Let an AI agent operate a gateway. `delino-gateway mcp` is an MCP server for an installation or Gateway Cloud with the levels `read`, `configure` and `manage`. It finds out why requests fail, connects accounts without showing the key to the agent, and asks for approval before it removes or grants something. `mcp install` and `skill install` set up Claude Code, Codex or OpenCode.
- 9d441a2: Review large price changes on the Models page of the console. **Price changes to review** compares the current and the new price. Accept the new price or keep the current one.
- 9d441a2: Add the Accounts page to the console. It shows what is left in each plan window of your own subscriptions, the next reset and the value of your use compared with the fee. Connect a subscription, replace a rejected key and edit a pool on the same page. An alias route can name an account pool instead of a provider.

### Patch Changes

- 9d441a2: Show `Error` on Provider keys for a key whose latest attempt failed, and do not count it as active. A key in cooldown also shows the cause: too many requests, a rejected key or a used-up quota.

## 0.5.0

### Minor Changes

- 11de8f5: Describe the inputs of all management actions. `action.describe` and `delino-gateway actions [ACTION]` return a JSON Schema, an example, the required permission, the fields that carry a secret and whether the deployment supports the action.
- 11de8f5: Name the field that a management action rejects. The error details contain a message, the path of the field and a hint, for example for an unknown field or a route to a provider that does not exist. The CLI, the console and the Gateway Cloud console show them. The error codes do not change.
- b85f59b: Pool several of your own upstream accounts. `account.connect` registers a service, its key and the pool membership in one step, and an alias route with `Pool` uses every account of the pool that offers the model. An owned account serves only the virtual keys of its owner. `pool.set`, `pool.delete` and `pool.list` manage the pools, with tiers and the strategies `reset_soonest`, `balanced` and `ordered`.
- 5b3445b: Show the usage windows, renewal date, fee and list value of your own subscriptions with `account.usage`. The gateway reads the documented usage APIs of OpenCode Go and MiniMax M Plan and estimates other plans from the recorded use. The `reset_soonest` strategy uses the windows, and the alert kinds `pool`, `credential` and `renewal` watch accounts and pools.

## 0.4.0

### Minor Changes

- 4400eaa: Add setup presets for OpenCode Go, MiniMax M Plan, Kimi Code, Synthetic, StepFun Step Plan and Ollama Cloud. Presets name their billing kind and key page. Hosted workspaces can register every curated remote provider, including base URLs with a path.
- 857a7b0: Price cache writes and context tiers separately, and keep manual model values when a provider sync reports different ones. `model.set` accepts `CachedUSD`, `CacheWriteUSD`, `Tiers` and `Clear`.
- 5ad3781: Keep a CLI login with `--save`. `login EMAIL --save`, `cloud login --save` and, for a service token, `login --token --save` and `cloud login --token --save` store it in the OS keychain, or in a private file without one, for the exact server. Saved Cloud logins refresh automatically. `whoami` shows the account, workspace and expiry, and `logout` revokes and deletes the login. Without `--save`, the CLI stores nothing.
- 7df5df2: Point Claude Code, Codex or OpenCode at a gateway alias with `delino-gateway setup`. The command edits the user-level configuration of the client, stores the virtual key in a separate private file and can undo its changes.
- abc556b: Add prices, limits and capabilities from models.dev to curated providers every day, and refresh each provider's own model index automatically. A price that drops to zero or changes by more than a factor of 4 waits for a decision in `model.review` and `model.resolve`. Set `MODELS_DEV_URL` to a mirror or to `off` to stop the download.

### Patch Changes

- 7df5df2: Accept the native requests of Claude Code and Codex. The gateway forwards the `beta` query parameter, `context_management` and `safeguards` of the Messages API and `client_metadata` of the Responses API, and it accepts the same virtual key in two headers.

## 0.3.0

### Minor Changes

- 929e9e8: Create a Docker Compose installation with `delino-gateway init`. The command writes PostgreSQL and the gateway image of the same version, with a random installation key and database password in a private `.env` file. It never replaces an existing file.
- 7dc96a4: Move a request to another permitted provider account when one account is rejected, out of balance or out of quota. Cooldowns now follow the recovery time of the provider or back off exponentially, and `credential.list` shows the reason and end of each block.
- d2ac125: Keep each Claude Code, Codex and OpenCode conversation on the provider account that served it, without the `X-Delino-Gateway-Session` header. The gateway reads the session that these agents already send, and gives OpenCode a stable pseudonym in the `x-opencode-session` header that OpenCode Go requires.
- 0fb58a9: Give a program a narrow management token. `service.create` accepts an optional `ExpiresAt` of at most 365 days and a workspace ID in `Scope`. An expired token stops working, and `identity.list` shows the expiry.
- 0fb58a9: Record alerts without a webhook. A monitoring rule without a `Destination` keeps its alerts for 30 days in `Alerts` of `monitor.get`.

### Patch Changes

- 89fea0e: Let a hosted service embed the workspace pages with its own sign-in, API origin and permitted actions. The self-hosted console does not change.
- 7dc96a4: Recover a route whose provider reports a remaining quota without a usable reset time. Such a counter now expires after one minute instead of excluding the route forever, and a reset given as a bare number of seconds is accepted.

## 0.2.1

### Patch Changes

- 6d992ed: Keep `config.preview`, `config.apply`, `config.rollback` and backups working for workspaces that have guard patterns with URLs, or aliases, providers, customers or credentials with names such as `token`.
- 00a5845: Accept the documented native Gemini `embedContent` body `model` field and the `countTokens` `generateContentRequest` envelope. The nested model must be `models/ALIAS` and is rewritten to the resolved model, and guard policies and cost estimates cover the wrapped content.
- 48eb422: Back up and restore workspaces whose usage records hold tag, customer or run values that look like secrets, such as a URL with a query or a tag named `token`.
- 5beb016: Show the recorded token counts in the console Usage breakdown before filters are applied, instead of zero.
- 0638872: Count a key rotation with an unconfirmed delivery as scheduled on the Virtual keys page, in the Scheduled rotations total, the row badge and the next rotation time.
- f5632cb: Fetch model indexes from providers registered with a plain HTTP `localhost` base URL, so `model.sync` and health probes succeed and unhealthy routes recover.
- 3a662a9: Return the canonical preset from `catalog.search` when the query is an alias name such as `together-ai`, `fireworks-ai`, `vertex-ai` or `litellm-proxy`.
- 61925b9: Let requests in progress finish during shutdown. After SIGTERM or SIGINT, `delino-gateway serve` refuses new connections and waits up to 15 seconds, so that healthy requests and streams settle instead of becoming uncertain. Queued requests answer 503. If work remains after the window, the gateway records it as uncertain and exits with status 1.
- 5d429af: Group the console Usage breakdown by customer and run before filters are applied, instead of listing model groups under those labels.
- b6d6ba0: Keep the request and agent run detail panels on the latest selection when replies arrive out of order, and update them after the page refreshes, for example after **Stop run** or **Settle charge**.
- 502fe4a: Keep the alias settings that the console form does not show, such as local-only, strategy, routing rules and route weights, when you edit an alias.
- d6ac739: Mark an alias that failed in a Playground comparison as failed on its card, with the response status and error code.
- 38dde24: Name a stale service with an open incident in the console Active incidents tile instead of showing "All clear".
- 77076a1: Print the help or the version when `-h`, `--help` or `--version` follows a command. `delino-gateway rpc --help`, `login --help`, `bootstrap --help` and the cloud commands previously ran the command with the flag name as an operand.
- 88e7b5d: Show stale and unknown services as such in the Overview workspace health card instead of reporting all models healthy.
- 12cf6cc: Route chat completions, responses, embeddings, messages and speech calls without a model through the workspace `DefaultAlias` instead of rejecting them.
- 59fdbb3: Show every content and tool guard rule that applies on the Policies page of the console, for the workspace and for each virtual key. The page no longer renders guard rule patterns.
- 80473bb: Show the real scope, kind, threshold, budget period and spend of each entry in the console Budget alerts list.
- 7b29d5d: Show the complete workspace configuration in the console YAML card, so previewing it without edits reports no changes.
- 0e3376c: Show the configured queue depth and deadline on the Policies page instead of `Default`.
- 9d2f04d: Show a virtual key with an empty model or provider list as granting nothing on the Virtual keys page, instead of as All aliases.
- 76f8ec8: Show the key cooldown on the Configuration page in seconds instead of nanoseconds.
- 2ecdce5: Show the reported tool calls of an agent run in the run trace on the Agent runs page, with the outcome, blocking rule, duration and reporting run of each call.
- 2eb92f0: Head the dialog of a confirmed restore or rollback "Result" instead of the preview title.

## 0.2.0

### Minor Changes

- 7b90d16: Use the optional cloud commands to sign in with Logto, manage hosted inference and connect a Hybrid installation.
- 0b71724: Unify the self-hosted Delino Gateway web console with the Delino Suite shell, centered sign-in layout, design tokens, and Overview readiness indicator while preserving strict `style-src 'self'` CSP compatibility.

### Patch Changes

- 2da0cdd: Keep the Gateway console on the current page and tab after a reload. Use the browser's Back and Forward buttons to return to previous views.
- b8ed6b2: Prefill provider endpoints, key requirements and allowed API paths from the Gateway catalog. Show providers with setup defaults first and identify entries that require manual configuration.

## 0.1.1

### Patch Changes

- 7303441: Ship the self-hosted Gateway with its embedded console as Linux amd64 and arm64 archives on GitHub Releases and a multi-platform image on GHCR.
