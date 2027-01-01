# delino-gateway

## 0.11.2

### Patch Changes

- f5c3918: Keep the workspace picker unselected while it refreshes after the selected workspace is no longer available.
- ec09ca3: Return focus to the navigation trigger when the mobile navigation drawer closes after selecting the already active Gateway page.
- 5cd7868: Scroll the keyboard-focused Gateway console tab into view within its tab list on compact screens.
- 0dac09d: Offer the customer target in the Gateway policy lookup and replacement forms so operators can inspect and replace an individual customer policy.
- 73407b3: Show the gateway explanation and field for a provider name conflict in Gateway Cloud.
- 318f976: Keep keyboard focus inside the open Gateway Cloud key inspector when a focused version action disappears as its deadline passes.
- 5b06482: Name the version ID of each version revocation action in the virtual key inspector.
- fafb76d: Move keyboard focus to the **Route to** control of the new route when adding an alias fallback route, so focus stays visible and the new route stays in tab order before Cancel.
- 5773d2e: Reveal alias validation errors next to the failing control or alert when a keyboard submission is rejected.
- 7e94667: Block the Gateway Cloud alias editor from saving its earlier snapshot after a refresh changes or removes the edited alias.
- 8a8094d: Identify each Playground result card by its requested alias alongside the resolved model, so two aliases that resolve to the same model remain distinguishable.
- 480171f: Show the Shadow comparison report as a side-by-side table with the request count, error rate, latency, tokens, unsettled count and formatted cost of both groups, and keep the raw reply under **Raw JSON**. Mark a cost as partial when the group has unsettled requests.
- b7aad18: Show the chosen provider with the model in the Gateway console **Route** column so requests with the same alias and model remain distinguishable.
- 38c42f0: Match the aliases search against the displayed strategy badge, including the default Priority failover label for an alias without a strategy.
- d92f28a: Keep the custom retirement window within 0 to 3650 days and explain an invalid value before sending `model.retirements`.
- 0437de6: Name each Sync status row sync action after its provider in the accessible name.
- cefe532: Clear the previous Gateway Cloud copy result when another endpoint copy starts, so stale success feedback does not remain while the new write is pending.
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
- 7b60f28: Keep the active Gateway filter pill and segmented control visible in forced-colors mode.
- 8f522ce: Keep focus on the preset search button and announce searching and no-match results in a status region on Providers.
- 71a7eec: Apply the pool member order from `pool.list` on Gateway Accounts without waiting for the service catalog, and show **Listed order** only after the order is known.
- 211cd3f: Advance the Accounts next reset when a displayed deadline passes and mark expired usage windows stale until a refresh.
- e5f7ede: Clear the Accounts missing-pool notice when a refresh lists the owned pool again.
- 15c12fb: Focus and bring the Accounts Edit pool failure notice into view when the pool read fails or the pool is missing, so the reason no editor opened is visible from a pool far down the page.
- edb5c16: Keep keyboard focus on the Edit pool button while the pool loads, and return focus to that button when the editor closes.
- cf89df5: Stop an open workspace page dialog from submitting a request after a directory refresh removes the selected workspace, and show a warning until the person selects a workspace again.
- 0a7d0e1: Disable an open model Edit form and warn when a Models Catalog refresh reports that its model is missing, so the submission cannot add a model.
- 4a51a9e: Clear a decision error when a successful price review refresh no longer lists the proposal that caused it.
- 30d5543: Clean up keychain entries from failed or late login writes. Retry cleanup of failed writes and replaced entries on the next save or logout. Warn if logout could not complete the cleanup.
- f46d92b: Include the shared directory helper in the gateway release source archive so release builds include the credential store directory creation fix.
- 79aebc2: Distinguish unpriced usage from confirmed free usage in the Usage spend breakdown. Mark a group with only `unknown` basis requests as **Unpriced**, mark a group that mixes unpriced and priced requests as partial, and mark **Total spend** partial with an unpriced request count.
- 95250fb: Show ephemeral virtual key rows with the effective grants intersected with their parent key.
- 13328c2: Show the hosted organization name with its identifier once in the Access organization list.
- 353684a: Name each Access workspace creation action on a team row after its team in its accessible name.
- 6d9d877: Exclude usage windows with an unknown remaining allowance from the Accounts Next reset card, so an unknown balance is not treated as a verified unused window.
- e0fde02: Read and measure inference request bodies outside the installation write lock so a large body does not delay other workspaces' state updates.
- adce78b: Meet 3:1 control border contrast for the workspace picker, language select, search field and toolbar select in the light Gateway console, keeping their dark-scheme borders unchanged.
- 46b2d2c: Start the Custom window dialog on Models with the selected retirement window and provider filter, so its defaults keep that scope.
- 68981c9: Treat inline WAV audio with a zero-length data chunk as having an unknown duration.
- fb4b682: Preserve stored 64-bit policy limits exactly when the Gateway Cloud console replaces an unrelated policy field.
- 53eb3e4: Expire upcoming model retirements in the list, tab badge and catalog warning when the retirement passes while the page stays open.
- b2f9423: Keep a policy list entry that contains a comma intact by opening Advanced JSON instead of a Guided comma-separated input that would split it.
- 5432b25: Show the caps of an active primary parent key as inherited limits on ephemeral virtual key rows in the Gateway console, instead of `Workspace defaults` when the parent sets a cap.
- eafdb0c: Inspect requests outside the installation write lock so other requests and management changes can proceed during inspection. Apply the current guard policies before dispatch.
- cf3e52c: Reject a usage summary whose five-minute cache lifetime count is invalid instead of treating its cache writes as five-minute writes.
- f78d08d: Disable an open virtual key action form and explain the new key status when its primary key becomes inactive, so Rotate and Change key limits send no request for an expired or revoked key.
- b243cce: Include the calendar year in long-range virtual key expiration dates so deadlines in different years remain distinguishable.
- 952c9c9: Check public status labels of a configuration in linear time so `monitor.configure` does not scan every stored label for each publication.
- c77c3b4: Show price review confirmations and errors in the selected console language, including when a refresh or model comparison leaves them visible.
- bff3ff5: Count routing limits from the returned policy layers in the Overview setup readiness, so the Policies step matches the limits that Policies displays.
- 43d2774: Preserve the failure reason and request ID of each failed Overview setup check in the setup warning while keeping the other results visible.
- 73501b3: Keep the Overview setup checks available and mark the Requests step unknown when the workspace usage totals fail to load.
- 349ea68: Keep the provider deletion dialog bound to the provider selected on the Providers page.
- 20a04d8: Count each policy layer that contributes to the effective policy, including the direct policy, in the Policies Inheritance breakdown and Raw JSON summary.
- 4dc95ae: Wrap the translated Policies workspace scope labels within narrow viewports.
- 607fc1d: Keep the request ID in the verification error of a failed Gateway console management request when its response has no JSON body.
- 200de2f: Prefill the Advanced Usage query with the displayed breakdown grouping, and prefill the Usage records Filter dialog with the displayed Usage report's date range and provider, so adding another filter does not widen the report.
- 616a5e0: Name each provider preset setup action after the provider it configures in its accessible name.
- af10523: Reload the visible provider preset catalog on each visit and when Refresh reloads Providers, with the query shown in the search field, so it shows current results and clears a failed search after recovery.
- 38258d9: Show a successful Realtime upgrade attempt in the Gateway request trace with success styling.
- 4eb49a9: Reject Usage filter times that do not exist in the browser time zone, such as a time skipped by a forward clock change, and show a localized error instead of sending a shifted bound.
- 33f28f1: The approval preview of the MCP `remove_account` tool now separates the aliases that the removal deletes from those that only lose the account, and names a default or shadow alias that it clears.
- cd851b8: Skip installation state writes for streamed response events that only need authorization and resource checks.
- 7229a34: Show **Unsettled** in the Gateway request trace until the charge is settled. Keep the zero amount visible for settled requests with no charge.
- a4d06d0: Show the field explanation and request IDs of both Usage read failures when both reads fail, in an order that does not depend on which reply arrives first.
- 6689f7b: Apply response guard rules to assembled Gemini stream text in both JSON arrays and server-sent events. Keep the original response format when masking and return unchanged bytes when no rule matches.

  Remove token log probabilities, grounding metadata, and citations for candidates whose text is masked.

- 7bcb02a: Show the Requests total, estimated or unsettled request count, and Usage records tab count in the console's selected number format.
- 04f2186: Serialize client setup commits and undo so a failed setup cannot remove the key, undo record or backup from a concurrent setup.
- d0fba4e: Meter Gemini `:streamGenerateContent` responses that arrive as one JSON array from their final cumulative usage summary, keep the reservation of a priced Gemini stream without readable usage until `usage.reconcile`, and refuse Gemini `alt` and `$alt` values other than `json`, `json;enum-encoding=int` and `sse`.
- 46cdd46: Keep requests bound to an agent run active through brief state read failures. Cancel on a confirmed denial or when a failed read reaches the five-second verification deadline.

## 0.11.1

### Patch Changes

- 2d5ecd9: Keep reconnect guidance neutral until the gateway reports its reason.
- 84dec0b: Keep keyboard focus with the moved route when reordering alias routes, so a second Move up or Move down continues with the same route.
- ee8bd83: Keep untouched route features when editing an alias in the Gateway console, including an explicit empty list.
- ce288a2: Keep keyboard focus on the invalid field when Advanced Usage validation fails, so the focused control stays visible.
- 6d08d91: Clear the policy target when a refreshed virtual key list no longer contains the selected key, so the chooser, shown policy and replacement target match the workspace policy.
- 008bad7: Preserve stored zero-valued tiers when editing an alias route that is already free.
- 15edab5: Keep a stored alias route context limit, including `0`, when the operator switches the route between provider and account pool and back.
- d949a89: Clear the earlier Playground comparison when a new comparison starts, so the earlier cards do not remain while the new comparison runs or beside its failure.
- ea29132: Reject duplicate and over-limit Playground model alias lists before dispatch.
- d303a7c: Keep the empty Request log guidance to the available actions when the viewer cannot open Playground.
- 5280919: Refresh the Request log after a successful Playground comparison so the completed request appears without a manual refresh.
- 2d810b2: Keep Usage totals and group sums exact and independent of record order when large valid ledger amounts are combined.
- 22784f0: Keep a stored model feature name that contains a comma unchanged when the person edits another field of the model in the Gateway console.
- 581eaa2: Reject a model form that names the same model as its recommended replacement before sending `model.set`.
- 58a6e19: Fix Korean politeness and wording in Accounts, Lino, and Gateway UI copy.
- 4498eb1: Cancel an in-progress virtual key policy read when returning to the workspace scope on Policies, so its loading state and error stay out of the workspace policy.
- 8029ebd: Accept configuration collection keys that differ only by case in Gateway preview, apply and rollback, and reject only identical keys in those collections.
- 4a388ee: Remove the failure feedback and request ID of a failed model comparison when the operator dismisses its selection in the Gateway console.
- ef45877: Show the pending state on the cost estimate action and the decision preview while an estimate runs, and keep the Simulate routing action name.
- f41625c: Show the key ID on ephemeral virtual key rows.
- 48f37f3: Keep the JSON editor open with a localized error when a limit value cannot appear in its Guided number field.
- f0fe9e7: Keep Guided open with a whole-number error for incomplete or fractional policy limits, so only an intentionally empty input removes a limit.
- 03dec26: Keep a model edit and its unsaved input open when an older model comparison settles in the Gateway console.
- 793636f: Mark virtual key rotation as a destructive action in the dialog.
- 3c1a71c: Explain the local-only restriction in the Gateway alias editor and prevent account pool routes on local-only aliases.
- 4cec529: Lock the Gateway console dialog fields while an operation is pending, so edits made after submission cannot be discarded by the result or a later submission.
- 6c373f6: Expose the request error as an alert when a provider model status read fails on Models.
- e1e8615: Keep the Models provider filter inside its card for long provider names.
- 73d13be: Count only provider models with recorded observations in Observed models on Providers.
- c54bc53: Count every route in an alias in the Overview setup readiness, so an alias with a primary and fallback route counts as two model routes.
- aa8543d: Hide earlier provider preset matches and their setup actions while a new catalog search is pending, so a stale entry cannot open a draft for the previous query.
- 16c1909: Clear the charge authorization in the Gateway Playground when the operator changes the prompt or virtual API key token, so that each changed set of calls needs its own consent.
- 262a27b: Wrap long model and tool identifiers inside their policy cards.
- 48f42a2: Lock the gateway console policy fields while a replacement reads the stored policy again or waits for the reply, so shown values match the submitted request.
- 476ee05: Keep the Policies virtual key picker within the compact viewport width.
- 736c85a: Retry a failed provider preset search with the visible query when you reopen the Preset catalog, so the results match the search field.
- 84e3a94: Distinguish provider cards whose names differ by repeated internal spaces in their headings and Inspect names, and preserve each name's exact spacing.
- 7a8f205: Show whether the request queue is enabled on the Policies page.
- a9e8938: Show the loading indicator while the Request log inspector retries a failed trace read on refresh.
- f3518bc: Keep a virtual key with every version revoked in the Revoked badge, count and filter after its expiry.
- d899224: Let the virtual key forms send an explicit empty `Models` or `Providers` list with `[]`, distinct from a blank field that omits the list.
- 0efc50b: Remove a resolved price proposal by provider, model and proposal value so a refresh that replaced its row during submission still removes it.
- 6369ce8: Expose the selected Request log row and its Inspect button to assistive technology, and announce the updated request trace in a named region.

## 0.11.0

### Minor Changes

- ab9b0b4: Replace the separate SandRun and Gateway MCP servers with `delino mcp`. Register one client entry and use `search` and `execute` to discover and combine operations in JavaScript. Remove old manual entries when upgrading.

### Patch Changes

- 59dc25b: Replace the duplicated Gateway brand mark SVG with `DelinoLogoMark` from `delino-ui/brand-logos`.
- 621c3b3: Expand the desktop `AppShell` and Gateway console layout containers to full viewport width while keeping narrow focused views bounded.

## 0.10.2

### Patch Changes

- 941eaf1: Prevent model comparisons from exceeding the API's 32-model limit.
- f5d118c: Show unknown model context capacity until a positive limit is known.
- fdad87a: Name alias route groups for assistive technology.
- 00667fb: Limit team and workspace creation to manageable parents.
- 3c6be55: Align Gateway Cloud's embedded grid, sidebar context header, mobile drawer, and translation failure banner with Delino Console, pass organization context to embedded products, and use the two-column `AppShellSkeleton` during product bundle loads.
- e30e742: Keep the selected provider key and its upstream account binding when you rotate or reconnect it.
- 5db2173: Preserve policy form drafts when a replacement target lookup fails.
- c0b907a: Show each price review proposal's source in its row.

## 0.10.1

### Patch Changes

- aa4a526: Label virtual key grants by kind so model and provider names remain distinct.
- 0d50903: Reject zero as a model context limit so clearing restores the synchronized value.
- 0106e0f: Identify virtual key row actions by key name and ID.
- 4be25a6: Recognize subscription providers with a normalized base URL when reconnecting an account.
- 8e7014a: Include additional provider endpoints in provider key search and counts.
- e79c506: Clear the previous replacement error and request ID in the Gateway policy form when the operator selects a different target.
- cefd54f: Let pool owners reorder selected accounts when the pool uses the Listed order strategy.
- 26eff17: Preserve whitespace in text area inputs so cost estimates use the submitted prompt.

## 0.10.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- 547143f: Mark loopback provider presets as unavailable in Gateway Cloud and require a supported public HTTPS endpoint.

## 0.9.0

### Minor Changes

- 46f9dd8: Use a verified directory membership for managed Gateway calls. Embedding servers must use `ExecuteMember` and `InferMember` and create a team explicitly. The self-hosted server still manages identities locally.
- 504c205: Check routing, account and monitoring data before starting Gateway. Correct incomplete records before upgrading. Restore only archives with ledger data and usage records by ID. Reconcile outstanding requests before upgrading.
- 6a94d57: Run `cloud login --save` again if the CLI cannot verify the saved Logto destination. Setup refuses to reuse an issued key without a recorded workspace. Run `setup CLIENT --undo` and revoke that key before issuing a new one.
- 504c205: Set an approved origin on every provider entry in `SECRET_STORES`. Gateway refuses to use the registry if any provider entry lacks an origin.
- 504c205: Read credential cooldowns from `Block.Until` in `credential.list`. The shared console now uses the current quota, revision, import, usage and retirement fields.

### Patch Changes

- c91dd5f: Clear the optional plan, fee and renewal date when switching subscriptions in Connect account.
- 0a1f0c3: Close the mobile navigation drawer when browser history restores another route.

## 0.8.0

### Minor Changes

- 5323670: This breaking change rejects the next full monitor.configure request when a saved rule contains an undeclared Dimension or Metric; use monitor.get to find and clear or correct those values before reconfiguring.
- 327c255: `run_action` now refuses inputs with two top-level field names that differ only by letter case. Send only one spelling of each field. The error names the conflicting fields before any gateway call or approval.
- 4318853: Backup jobs that use a service account without `view` now receive `permission_denied` from `backup.create`, even if the account has `manage_keys`. Use `service.create` to create a replacement account with `view` and `manage_keys`. Replace `DELINO_GATEWAY_TOKEN` in the job and verify that it can create an archive before retiring the old account.
- 5016a40: Verify the Logto destination before refreshing or revoking a saved Cloud login. If you saved a Cloud login in the OS keychain before this release, run `delino-gateway cloud login --save` again to restore automatic renewal. Your current access token works until it expires.

### Patch Changes

- 4de451d: Expose the selected request log row to assistive technology.
- 2596250: Keep the selected Requests tab visible after opening or restoring its route.
- cb9e15b: Update provider key cooldown state when its deadline passes while the page is open.
- 9a778da: Include the year in model retirement dates so deadlines from different years are distinguishable.
- d75d500: Explain ledger admission denials in `diagnose_gateway` and report queued requests as informational.
- 3ff966d: Apply the same Guard name and type policies to dated Anthropic built-in tools and their server tool calls.
- daab428: Record and display the workspace for virtual keys issued by `setup --issue-key`. Refuse to reuse a key for a different workspace, and show how to undo setup and revoke the old key.
- 74b076b: Bring the Request log inspector into view when an operator selects a request on a compact screen.
- 941927b: Restore keyboard focus to a remaining alias route after removing a route.
- e4183bd: Show effective tokens-per-minute limits on the Policies page.
- 0969265: Show the next try time for waiting accounts alongside usage window resets.
- 817049e: Wait five minutes after each UTC hour ends before sending Hybrid usage, so Cloud accepts the report when the installation clock is ahead by less than five minutes.
- 8154231: Show virtual key request caps without compact rounding so their display never overstates the enforced limit.
- 4a32de9: Keep keyboard focus on an alias route when changing its order.
- 87f3472: Keep the budget reservation for a background OpenAI response until a retrieval or cancellation reports usage or an operator reconciles the create request. Settle the original request at its admission rates and release concurrency as soon as the create returns.
- 651a307: Apply tool name and type policies to Gemini server-side tool calls in request history, unary responses and streams.
- 857bce0: Include known zero-dollar subscription fees in the Gateway Accounts totals. Show the ratio only when the total paid is positive.
- 9dc229e: Skip caching response bodies from requests admitted before workspace cache invalidation. Complete idempotency claims and deliver responses as usual.
- 954fb68: Wait for in-flight shadow mirrors during shutdown. Cancel mirrors that exceed the shutdown window and record their unsettled usage before closing the database.
- 18dd963: Discard pending and held Hybrid webhook reports when no webhook URL is configured. Preserve Cloud usage and status events.
- 742f3ab: Disable token rate fields when an alias route is marked free and omit those rates when saving the route.
- 9ceeb0c: Give health probes separate deadlines for resolving credentials and contacting providers so slow credential lookups no longer count toward provider outages.
- 190ea42: Log safe failure codes for Hybrid policy sync and delivery, and record committed changes to workspace settings.
- ab5d3a5: Name both reporting periods when the Gateway Accounts card combines current billing cycles with usage from the last 30 days.
- 46afce3: Require the current user or root to own the client socket for Linux local key page requests, including OpenRouter callbacks.
- 45f7ac1: Treat equivalent zero rates as unavailable list prices in plan usage, including rates written in scientific notation.
- 3a9e1fd: Apply the same tool policy to supported OpenAI web search and computer tool versions in requests and responses.
- 8cf9de3: Mark partial list-price amounts and ratios on Accounts and show how many requests have no list price.
- c30e081: Limit repeated password sign-in, invitation acceptance and recovery attempts, reserve separate key derivation capacity for authorized backups, and document trusted proxy configuration.
- 37cbe2a: Preserve active requests and cached results when Gateway Cloud renews an unchanged Hybrid policy. Accept an explicit empty provider registry for a workspace with no registered providers.
- 1c8ba84: Preserve catalog features that an image-only provider index row does not report.
- 30f0e60: Keep the Playground draft in the current workspace when an operator selects Requests again.
- 35e4375: Show plan window details in simulation and estimate results only to the pool owner and their service accounts.
- c364505: Show Rotate in Provider keys only for shared keys and accounts that the key manager owns.
- 12a89b8: Reject guarded event-stream responses that contain unrecognized fields and no data fields.
- 05fe056: Reject unpriced request service tiers before dispatch. Turn off client fast mode if it requests `fast` or `priority`.
- a6d0518: Require a new ownership and terms acknowledgment when the selected subscription changes in the Gateway account connection form.
- 7130a78: Round public daily availability down to two decimal places to limit exposure of request counts. A day with errors shows less than 100%.
- cdfdcb1: Release higher-tier session affinity when a lower-tier account can serve through a direct route or another pool.
- b73c112: Block chat completion streams when a tool name fragment matches a name deny list.
- 30459f3: Preserve the full precision of token prices in the Gateway console so small positive prices stay distinguishable from zero.
- dda8897: Explain when the Usage breakdown is empty because no records match the applied filters.
- 51ae404: Show the year on every Usage ledger timestamp so charges from different years are distinguishable.
- 0065a2f: Check every batch request body for provider references during upload. Refuse files that contain these references and report the input line number.
- 42ef851: Hide another person's pool reset and projected depletion times from workspace managers in `account.usage`.
- e7c4464: Report an interrupt during `login` as an interrupt. An interrupt that arrived while the CLI checked a poll response could end the sign-in with a message that the device code expired.
- 9b2ab36: Name the model's provider when confirming a pricing decision.
- 4bc00ec: Prevent selecting more than 64 accounts when editing a pool.
- 547e6d1: Finish saving a rotated Gateway Cloud login before responding to an interrupt. If saving fails, use the refreshed access token for the current command and ask the user to sign in again.
- 1d1a021: Prefill cost estimates from the Gateway Playground draft.
- 4e35198: Allow setup and undo to preserve TOML files containing NaN values.
- 4c4b8c8: Reload open model price reviews when a proposal has already been resolved elsewhere.
- 47dca4a: Reject stored Responses item references with a missing or null type before sending requests to the provider. Inline messages and replayed typed items remain supported.
- e57f42c: Reject Hybrid installation tokens, invitation tickets and password recovery tickets entered as provider keys in the CLI.
- d7339db: Correct Gateway console text: the Overview health card reports real requests, not probes, an unknown key quota is not tied to probes, and the alert rules description names every rule kind.
- 9fbc48e: Keep long policy model IDs within the compact console layout.
- 4ae092c: Show upstream failure codes in request attempt summaries.
- 6a13dc8: Render the full Gateway Cloud warm wave in the hosted console and Gateway favicon.
- 29e95df: Show effective weights for every candidate in a weighted alias route tier.
- ec62711: Restore keyboard focus to desktop navigation when the mobile drawer closes after widening the viewport.

## 0.7.4

### Patch Changes

- 14275c7: Apply content rules to assembled answer and reasoning text in chat streams with list-form deltas, including streams that switch to plain text deltas.
- d50ae7b: Back off queued inference admission checks to reduce shared database writes while capacity is full.
- 529985b: Check each input of an embeddings `input` array against the route's context window instead of the total token count, so a batch of individually valid inputs is no longer refused with `context_limit`. The whole batch is still billed and counted against the token quota.
- 2e0f144: A refused `delino-gateway account` command now names the field that the gateway refused next to the error code, in text and JSON diagnostics and in the text result of a failed account.
- 5573da7: Close the account connection page before the MCP server reports the session as cancelled or expired.
- 914a6a2: Refuse a person's own account ID as the scope of a new service account, so `service.create` no longer stores a service that reaches no workspace.
- 21a6118: `delino-gateway setup` and `delino-gateway mcp install` can now replace an existing setting object in a JSON or JSONC file that keeps other settings on the same line, such as a one-line file. Before, the command failed and changed nothing.
- efa19bd: `skill install` now keeps its previous record when it cannot write the skill file. A later `--undo` or installation no longer says that somebody changed the file.

  Overlapping `skill install` commands now run one at a time, so that a failed command cannot restore an old record over a successful installation.

- 4b6257d: The TOML editor of `setup` now reads a whole table when the last line of a multi-line string in it starts with `#`. Before, it treated that line as a comment and cut the table short.
- 3d62ac9: `diagnose_gateway` now reports exceeded budgets as problems and groups requests dispatched without a known price or verification into separate informational counts. Threshold findings still report the usage percentage.
- 22f92ba: The text output of `delino-gateway` now shows each control or format character in a next step, in an `Error:` line and in an `mcp install` preview as a `\u` escape sequence. Before, it removed control characters, so a printed command could name a different model, and it printed format characters such as a right-to-left override as they are.
- 20b3dd8: Count the content and title of a single Gemini `embedContent` request in its input estimate, so that admission and settlement no longer treat it as free.
- 9c520aa: `delino-gateway account status NAME --test` now reports `usage_report` in `CheckedBy` when the usage report rejects the account and no test request is sent. Before, it reported `none`.
- 9387c00: Prefill the Advanced Usage query with the displayed report's date range and provider so operators can refine its filters.
- fd50dda: Label the routes of the Gateway alias form in the order the gateway tries them, and show the Priority and Key priority settings that decide that order, so that Edit no longer marks a different route as primary than the route chain does.
- 49d605f: When a Gateway alias route switches to an account pool, hide validation messages for its provider-only fields so the form can report the current issue with the route.
- 713b7f2: Check streamed chat tool calls independently when providers omit call indexes. Reject conflicting call IDs on the same index when a tool policy is active.
- 08f490e: Ask for confirmation in the Gateway alias form before binding an alias under the name of another existing alias, because that replaces the other alias.
- 301420b: Reword the Korean placeholder for the workspace default policy, the Korean queue time limit label and the Korean Gateway description in Delino Console, and capitalize the French team count in the Gateway console.
- f2da867: State and check the length of a new password as 12 to 1024 bytes in the console's invitation and password recovery forms, so that they accept every password that the Gateway accepts.
- a502e64: Keep the provider and upstream model ID read-only when you edit a catalog model, and say that the form changes that model. Before, a changed ID added a second model without the context length that the form showed.
- 7867c74: Show the saved retirement date when you edit a model, so that you can review or clear it.
- 335da64: Offer request-specific settlement in Requests and Usage only when the gateway can reconcile the request.
- 3f7cee3: Fall back to another route when a Realtime upstream refuses the connection or does not resolve, and record the attempt as failed instead of uncertain.
- b6207c2: Fall back after upstream TLS handshake or proxy connection failures detected before an HTTP request or Realtime handshake obtains a connection.
- 2ac49fc: Reject case-equivalent YAML mapping keys during configuration preview and apply and recognize Unicode case variants of credential field names. Preserve accepted key spellings and existing revision rollback behavior.
- 91f519c: Apply content rules to object keys and non-string literals in metadata, schemas, and Gemini function results. Block and record matches that cannot be safely masked.
- aea1965: Refresh opened Budget alerts and Audit log tabs when Gateway Health data refreshes. Keep the current rows and the audit filter while loading, and show failures on the affected tab.
- ab4da7f: Cancel a pending model comparison in the Gateway console when the operator leaves Models, so that its result no longer opens over another page.
- b89ff73: Update model sync status as each provider responds, and distinguish lookup errors, failed syncs, and providers that have never synced.
- 57e34ea: Charge 0.1 credit per successful hosted inference request in a shared organization. Keep provider costs separate.
- c937aea: Show when Gateway Cloud is refreshing the installation list. Keep the last successful update time until the list arrives, and mark retained results stale when the refresh fails.
- 20af836: Keep a managed resource accessible when its provider returns 404 or 410 for a subresource.
- 3fa2dcb: Keep the block from a vendor usage report until its reset when a later request or health probe is refused. Before, a short refusal could replace the block and Delino Gateway used the exhausted account again.
- 1737f70: Keep a stored alias route feature that contains a comma when an edit leaves the Features field untouched, instead of splitting it into two features.
- d8b8ca5: Reconfiguring monitoring keeps the alert state of unchanged rules. Reordering rules or editing other rules or status publications no longer generates duplicate recorded alerts or webhook events.
- e98ad1a: Keep the selected workspace when a Gateway page reloads, and ask for a selection instead of switching workspaces when the selected one is no longer available.
- b7d2a99: Restore large workspace archives. `backup.restore` now accepts a request of up to 64 MiB, `backup.create` refuses an archive that a restore cannot accept, and size refusals name the limit.
- 122f2e7: Keep Delino Gateway and any open form visible during a temporary management failure. Show the request ID and ask the user to check the current state before retrying.
- 0e0ce20: Name the provider in the accessible names of the comparison checkbox, Edit and Inspect controls of each model on Models, so that the same model ID on two providers can be told apart.
- 0df4b6f: Remove a selected model from the Models comparison when a catalog refresh no longer lists it, so the comparison does not fail on a model that no longer exists.
- 229d3e6: State the 512 limit of setting names and model IDs in bytes in the rejection messages, which is the unit that the Gateway checks and the guide documents.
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
- 17124ba: Keep the provider reservation for a normally closed Realtime session on a priced route until its charge is reconciled. Release the reservation when the client WebSocket upgrade is rejected before any frames are relayed.
- 2202aa8: A usage record that `usage.reconcile` rebuilds after a crash now keeps the customer, tags and route price of the request, so customer and tag usage queries include it and a free route still requires a charge of 0. Requests that an earlier version dispatched stay without these facts.
- a411031: Leave `--own-account` out of suggested reconnect commands and explain when to add it after reviewing the provider's policy.
- 7867c74: Reload the open Upcoming retirements list when Models refreshes.
- f777c73: Read the policy of the selected virtual key again when Policies refreshes, so that the effective policy shows its current limits.
- c085109: Refuse to start with a `HYBRID_SIGNING_KEY` that is not valid base64 instead of signing with its truncated prefix.
- 25b9cd0: Return a Responses API result that names the container which the provider created, such as a `code_interpreter_call` item or a `container_file_citation` annotation, instead of declining it as `resource_unavailable`.
- 3f7cee3: Report a streamed response retrieval that ends without a terminal event as uncertain instead of successful.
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
- bdbf546: Record provider-reported usage for a stored response or video job once, including when it first appears on a later read. File reads and video downloads no longer contribute usage or spend.
- b824595: Move between page tabs with the arrow, Home and End keys, and leave the tab list with the Tab key.
- 8483053: Keep the From and Until date fields on Usage apart on a desktop viewport, so that each date picker stays clickable.
- b79918a: Validate incomplete or reversed Gateway Usage dates before loading the report. Apply corrected filters with Enter and clear either time bound by emptying its field.
- 7d3fc61: Label missing Gateway Usage breakdown values before and after applying filters, and keep their totals separate from recorded values such as a customer named `unknown`.
- 5b0b9c5: Keep Gateway Usage totals and records in sync when refreshing a filtered report. Mark unapplied filter edits and retry the submitted query on refresh after a failure.
- e98ad1a: Name the team of each workspace in the workspace picker when names repeat, and in the Workspaces list on Access.
- 9aae210: A `cancel_account_connection` call of the MCP server now has no effect from the moment the person submits the page. Before, a cancel while the key was saved ended the status check, so the account could be reported as `unverified` with a retry step. The session now reports `checking` during the save.
- bbc3f25: Keep batches readable after their provider processing deadline so that a later status or list read can settle reported usage, including usage from expired batches. Configured resource access limits and file expiry still apply.
- 5b25099: Keep the loading state of Budget alerts and Audit log until their own load settles.
- 0fe1b95: Keep the Gateway operation dialog open while a change is pending so users can see the outcome and copy one-time tokens.
- 5b25099: Keep the applied usage filter on the Records tab after a page refresh.
- eaaa354: Measure the body once when planning an inference request across multiple routes. Apply each route's own token estimation settings and rates to the measured input.
- b16b012: Order `reset_soonest` pool accounts only by the reset of a window with a known allowance.
- 4785480: Refuse a batch input line whose body spells a field that the gateway reads in another letter case, such as `Messages` or `MAX_TOKENS`, so that the batch reservation does not miss its input or output limit.
- 4178e34: `delino-gateway account connect --batch` now refuses a line that has a stray `}` or `]` after its JSON object. Before, it saved the account and ignored the rest of the line.
- e30357a: `delino-gateway account connect` and `account reconnect` now refuse `--key-limit` and `--key-expiration` when the key does not come from the OpenRouter sign-in. Before, the command saved the account and ignored these options. If the automatic choice selects another way, add `--oauth` for `openrouter`, or remove the options.
- 16db5d8: An interrupted `delino-gateway account connect --batch` now lists every account. Each account that the command did not send to the gateway is `failed` with the error code `not_attempted`, and the command exits with status 1. Before, those accounts had no entry, and the command could exit with status 0.
- 38ebbf8: Reserve the cache writes of a batch input line at the rate of the lifetime that the line asks for, so that the hold of a batch with 1-hour or 5-minute writes is not below the estimates of its lines. A file that was uploaded earlier reserves its input as 1-hour writes.
- e18df4c: Reset synchronized model facts and sync status when a provider is removed or changes its base URL. Retain manually entered model values and discard in-flight sync results from the previous configuration.
- cfbef85: Sandbox standalone Gateway API responses when they open in a browser. The embedded console keeps its existing policy, and API response bodies, media types and authentication stay the same.
- 5b25099: Show failed Budget alerts, Audit log and Provider presets loads as errors, not as empty results.
- d78dff4: Skip extra settlement writes when a finished batch reports too little information to settle.
- e8a98d8: Show ephemeral key issuance, limit changes and rotation actions in the virtual key inspector only while the selected key is an active primary key.
- 60639a7: Keep Virtual keys and Overview in sync with key expiry, revoked versions and unavailable parent keys. Keep previous versions active and revocable during their rotation grace period.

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
