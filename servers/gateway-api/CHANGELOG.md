# @servers/gateway-api

## 0.9.3

### Patch Changes

- e0fde02: Read and measure inference request bodies outside the installation write lock so a large body does not delay other workspaces' state updates.
- 42d3794: Use the canonical lowercase organization ID so both header spellings select the same Gateway organization.
- 68981c9: Treat inline WAV audio with a zero-length data chunk as having an unknown duration.
- eafdb0c: Inspect requests outside the installation write lock so other requests and management changes can proceed during inspection. Apply the current guard policies before dispatch.
- cf3e52c: Reject a usage summary whose five-minute cache lifetime count is invalid instead of treating its cache writes as five-minute writes.
- 952c9c9: Check public status labels of a configuration in linear time so `monitor.configure` does not scan every stored label for each publication.
- 64cea1d: Report state-store failures during service-token verification as `unavailable` with `state_unavailable` instead of `unauthenticated`.
- cd851b8: Skip installation state writes for streamed response events that only need authorization and resource checks.
- 6689f7b: Apply response guard rules to assembled Gemini stream text in both JSON arrays and server-sent events. Keep the original response format when masking and return unchanged bytes when no rule matches.

  Remove token log probabilities, grounding metadata, and citations for candidates whose text is masked.

- d0fba4e: Meter Gemini `:streamGenerateContent` responses that arrive as one JSON array from their final cumulative usage summary, keep the reservation of a priced Gemini stream without readable usage until `usage.reconcile`, and refuse Gemini `alt` and `$alt` values other than `json`, `json;enum-encoding=int` and `sse`.

## 0.9.2

### Patch Changes

- 8029ebd: Accept configuration collection keys that differ only by case in Gateway preview, apply and rollback, and reject only identical keys in those collections.

## 0.9.1

### Patch Changes

- ab9b0b4: Replace the separate SandRun and Gateway MCP servers with `delino mcp`. Register one client entry and use `search` and `execute` to discover and combine operations in JavaScript. Remove old manual entries when upgrading.

## 0.9.0

### Minor Changes

- 46f9dd8: Use a verified directory membership for managed Gateway calls. Embedding servers must use `ExecuteMember` and `InferMember` and create a team explicitly. The self-hosted server still manages identities locally.
- 504c205: Check routing, account and monitoring data before starting Gateway. Correct incomplete records before upgrading. Restore only archives with ledger data and usage records by ID. Reconcile outstanding requests before upgrading.
- 6567d43: Require Delino Accounts for hosted organization access, delegated work and applicable billing checks. Configure the Accounts endpoint and machine credentials before upgrading. Manage teams and grants in Console and remove manual SandRun to OwnSand link setup. Self-hosted Gateway remains independent.
- 504c205: Read credential cooldowns from `Block.Until` in `credential.list`. The shared console now uses the current quota, revision, import, usage and retirement fields.

## 0.8.0

### Minor Changes

- 5323670: This breaking change rejects the next full monitor.configure request when a saved rule contains an undeclared Dimension or Metric; use monitor.get to find and clear or correct those values before reconfiguring.

### Patch Changes

- 3ff966d: Apply the same Guard name and type policies to dated Anthropic built-in tools and their server tool calls.
- 00d7be2: Send a browser sandbox policy on all hosted Gateway API responses, including resource downloads and errors.
- 87f3472: Keep the budget reservation for a background OpenAI response until a retrieval or cancellation reports usage or an operator reconciles the create request. Settle the original request at its admission rates and release concurrency as soon as the create returns.
- 651a307: Apply tool name and type policies to Gemini server-side tool calls in request history, unary responses and streams.
- 9dc229e: Skip caching response bodies from requests admitted before workspace cache invalidation. Complete idempotency claims and deliver responses as usual.
- 954fb68: Wait for in-flight shadow mirrors during shutdown. Cancel mirrors that exceed the shutdown window and record their unsettled usage before closing the database.
- e137f55: Use the verified Fly client IP for hosted Gateway CIDR policy checks on inference, Realtime, and Playground requests.
  Use an IPv4-only API listener on Fly.
- 9ceeb0c: Give health probes separate deadlines for resolving credentials and contacting providers so slow credential lookups no longer count toward provider outages.
- 45f7ac1: Treat equivalent zero rates as unavailable list prices in plan usage, including rates written in scientific notation.
- 3a9e1fd: Apply the same tool policy to supported OpenAI web search and computer tool versions in requests and responses.
- 35e4375: Show plan window details in simulation and estimate results only to the pool owner and their service accounts.
- 12a89b8: Reject guarded event-stream responses that contain unrecognized fields and no data fields.
- 05fe056: Reject unpriced request service tiers before dispatch. Turn off client fast mode if it requests `fast` or `priority`.
- 7130a78: Round public daily availability down to two decimal places to limit exposure of request counts. A day with errors shows less than 100%.
- cdfdcb1: Release higher-tier session affinity when a lower-tier account can serve through a direct route or another pool.
- b73c112: Block chat completion streams when a tool name fragment matches a name deny list.
- 0065a2f: Check every batch request body for provider references during upload. Refuse files that contain these references and report the input line number.
- 42ef851: Hide another person's pool reset and projected depletion times from workspace managers in `account.usage`.
- e55ce2c: Log the failure kind for each failed Logto machine token request. For an HTTP rejection, include the status code. Keep credentials and raw upstream details out of the log.
- 47dca4a: Reject stored Responses item references with a missing or null type before sending requests to the provider. Inline messages and replayed typed items remain supported.
- 9e85fb3: Update the Sentry SDK to v0.50.1, which fixes a shutdown that could wait until its deadline and report an error although the queued error reports were already sent.

## 0.7.7

### Patch Changes

- 14275c7: Apply content rules to assembled answer and reasoning text in chat streams with list-form deltas, including streams that switch to plain text deltas.
- d50ae7b: Back off queued inference admission checks to reduce shared database writes while capacity is full.
- 529985b: Check each input of an embeddings `input` array against the route's context window instead of the total token count, so a batch of individually valid inputs is no longer refused with `context_limit`. The whole batch is still billed and counted against the token quota.
- 20b3dd8: Count the content and title of a single Gemini `embedContent` request in its input estimate, so that admission and settlement no longer treat it as free.
- 713b7f2: Check streamed chat tool calls independently when providers omit call indexes. Reject conflicting call IDs on the same index when a tool policy is active.
- 335da64: Offer request-specific settlement in Requests and Usage only when the gateway can reconcile the request.
- 3f7cee3: Fall back to another route when a Realtime upstream refuses the connection or does not resolve, and record the attempt as failed instead of uncertain.
- b6207c2: Fall back after upstream TLS handshake or proxy connection failures detected before an HTTP request or Realtime handshake obtains a connection.
- 2ac49fc: Reject case-equivalent YAML mapping keys during configuration preview and apply and recognize Unicode case variants of credential field names. Preserve accepted key spellings and existing revision rollback behavior.
- 91f519c: Apply content rules to object keys and non-string literals in metadata, schemas, and Gemini function results. Block and record matches that cannot be safely masked.
- 57e34ea: Charge 0.1 credit per successful hosted inference request in a shared organization. Keep provider costs separate.
- 20af836: Keep a managed resource accessible when its provider returns 404 or 410 for a subresource.
- 3fa2dcb: Keep the block from a vendor usage report until its reset when a later request or health probe is refused. Before, a short refusal could replace the block and Delino Gateway used the exhausted account again.
- d8b8ca5: Reconfiguring monitoring keeps the alert state of unchanged rules. Reordering rules or editing other rules or status publications no longer generates duplicate recorded alerts or webhook events.
- b7d2a99: Restore large workspace archives. `backup.restore` now accepts a request of up to 64 MiB, `backup.create` refuses an archive that a restore cannot accept, and size refusals name the limit.
- 229d3e6: State the 512 limit of setting names and model IDs in bytes in the rejection messages, which is the unit that the Gateway checks and the guide documents.
- 17124ba: Keep the provider reservation for a normally closed Realtime session on a priced route until its charge is reconciled. Release the reservation when the client WebSocket upgrade is rejected before any frames are relayed.
- 2202aa8: A usage record that `usage.reconcile` rebuilds after a crash now keeps the customer, tags and route price of the request, so customer and tag usage queries include it and a free route still requires a charge of 0. Requests that an earlier version dispatched stay without these facts.
- 25b9cd0: Return a Responses API result that names the container which the provider created, such as a `code_interpreter_call` item or a `container_file_citation` annotation, instead of declining it as `resource_unavailable`.
- 3f7cee3: Report a streamed response retrieval that ends without a terminal event as uncertain instead of successful.
- bdbf546: Record provider-reported usage for a stored response or video job once, including when it first appears on a later read. File reads and video downloads no longer contribute usage or spend.
- bbc3f25: Keep batches readable after their provider processing deadline so that a later status or list read can settle reported usage, including usage from expired batches. Configured resource access limits and file expiry still apply.
- eaaa354: Measure the body once when planning an inference request across multiple routes. Apply each route's own token estimation settings and rates to the measured input.
- b16b012: Order `reset_soonest` pool accounts only by the reset of a window with a known allowance.
- 4785480: Refuse a batch input line whose body spells a field that the gateway reads in another letter case, such as `Messages` or `MAX_TOKENS`, so that the batch reservation does not miss its input or output limit.
- 38ebbf8: Reserve the cache writes of a batch input line at the rate of the lifetime that the line asks for, so that the hold of a batch with 1-hour or 5-minute writes is not below the estimates of its lines. A file that was uploaded earlier reserves its input as 1-hour writes.
- e18df4c: Reset synchronized model facts and sync status when a provider is removed or changes its base URL. Retain manually entered model values and discard in-flight sync results from the previous configuration.
- d78dff4: Skip extra settlement writes when a finished batch reports too little information to settle.

## 0.7.6

### Patch Changes

- c00438c: Build managed video links from a configured public origin. Set `PUBLIC_ORIGIN` so that `polling_url`, `urls` and `unsigned_urls` are absolute links. The hosted API defaults to `https://gateway.api.delino.io`.

## 0.7.5

### Patch Changes

- 3cf0862: Return a request ID and a `Failure` detail for Logto authentication failures, and log the request ID with each authentication outcome.
- 2fd2316: Reject inference requests with a missing or invalid API key before the Gateway reads the request body.
- ad4d782: Rebuild multipart upload bodies from the validated fields before forwarding them, so that a provider reads the same fields that the Gateway checked.
- 3a4065e: Let a provider model that the Gateway marked unhealthy recover without a probe: after a cooldown, one request tries the model again.
- f987dc9: Keep error-level log calls from panicking when `SENTRY_DSN` is set and the first error attribute is a value whose `Error` method panics, such as a nil pointer. The error report now uses the same text as standard output.

## 0.7.4

### Patch Changes

- fa183b9: Apply the queue priority and arrival order when a fallback takes capacity in a new scope.
- 8f9ab96: Check the model that a batch input file names against the grants and prices of the key before the batch starts, and record the reported batch usage once. A batch input file must use the `batch` purpose and name one model. Files uploaded earlier must be uploaded again before they can start a batch. Status reads no longer record the usage of a batch again on each poll.
- 7e17ad3: A mask rule now blocks tool call arguments that have duplicate JSON keys or more than 128 nesting levels, with status 403. Before, the gateway could release them as invalid JSON.
- 7e17ad3: A policy with content rules now refuses audio output with status 403, because the gateway cannot examine audio. To keep audio output, use a policy without content rules.
- 1673ff8: Limit the stored management audit log: keep only the newest refused and anonymous management calls, and keep the total of refused calls for each action and outcome. Authenticated management actions stay until `AUDIT_TTL`, as before. The installation-wide `audit.list` returns the totals.
- 20adbea: Keep Gateway Cloud requests that are in flight running for up to 15 seconds after SIGINT or SIGTERM, instead of cancelling them at the signal. Inference that has not reached a provider answers 503 and releases its hold.
- 63d390b: Limit the Hybrid installations of each Gateway Cloud account and reject a repeated registration of a name that is in use.
- 63d390b: Limit the Hybrid event receipts that Gateway Cloud stores for each installation. A full installation rejects new events and still accepts retries of stored ones.
- 6caa80f: Open Gateway Cloud in Console and authorize management and inference against the selected Delino organization. Support organization selection in the Cloud command. Self-hosted installations keep local identities.
- 75f1462: Look up managed files, batches, videos and responses faster when the gateway rewrites a provider result with many references, such as a list page or a stream with many events. Handles and output do not change.
- 8f35320: Reject inference requests with a missing or invalid API key without waiting for other requests that update Gateway state.
- 8f9ab96: Keep the reservation of a completed stream that reports no usage, instead of settling it at the admission estimate. Reconcile such a request with `usage.reconcile`, or have chat completion clients set `stream_options.include_usage`.
- 7e17ad3: Content rules now examine tool call arguments in the same way in all encodings, including object keys, numbers and literals. A rule can now block or mask arguments that it ignored before, for example Anthropic `input` and Gemini `args`. A mask that cannot keep the arguments valid JSON blocks the call with status 403.
- fa183b9: Keep the provider and credential rate accounting of an attempt that was sent when the request falls back to another route.
- cd115b0: Price Anthropic cache writes by their lifetime. Without `CacheWriteUSD`, a 5-minute write now costs 1.25 times the input price instead of the input price. A 1-hour write now costs 2 times the input price, or `CacheWriteUSD` if that is higher. Before, `CacheWriteUSD` priced 1-hour writes. Records that were settled before the upgrade keep their amounts.
- eee4781: Show who applied each configuration revision. `config.history` now returns the `Actor` of each revision that is applied or rolled back after this change.
- f0e47fd: A Responses request that names a provider conversation or container is now refused, including a `code_interpreter` tool with a container ID. A container with `type: auto` still works.
- 5c9b181: Allow Delino Console as the default browser origin for SandCrew, SandFlow and Gateway Cloud. Remove the old web app origins from development and production defaults.
- a2d6618: Update `github.com/jackc/pgx/v5` to 5.14.0 (GHSA-w722-7wvf-5whx,
  GHSA-xj8m-whmx-jxhc, GHSA-6h54-xp68-7vc5).
- 0d95751: Update the container base image from Debian 12 to Debian 13.

## 0.7.3

### Patch Changes

- 27cf91b: Build with Go 1.26.12, which fixes GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in the standard library.
- c9cfd6d: Update `golang.org/x/net` to v0.64.0 (GO-2026-7051, GO-2026-7052).

## 0.7.2

### Patch Changes

- f4b196e: Apply tool policies to the `web_search_options` field of Chat Completions requests. The gateway checks it as a tool with the name and type `web_search`, so a policy that does not allow this tool now rejects the request before the provider call.
- a6225e5: Deploy Accounts, Gateway Cloud, SandRun and SandCrew on Fly.io in Ashburn while keeping OwnSand and its relay on the existing server. Preserve existing public API domains.

## 0.7.1

### Patch Changes

- ab147d3: Apply guard rules to tool call arguments that write characters as `\u` or `\/` JSON escapes. A `mask` rule now masks such content and a `block` rule now blocks the call.
- 6cc105b: Apply tool name and type policies to Anthropic `mcp_tool_use` blocks. A denied or unlisted MCP tool name now blocks the request or response. These blocks have the tool type `mcp`.
- 3845e85: Keep a Realtime session open while either side sends frames. `IdleSeconds` no longer ends a session because the client is silent while the provider still streams.

## 0.7.0

### Minor Changes

- e9c67d3: Return a public text for AI agents at `GET /llms.txt`. It explains how to send requests and how to operate the gateway, and links the documentation.

## 0.6.0

### Minor Changes

- 11de8f5: Describe the inputs of all management actions. `action.describe` and `delino-gateway actions [ACTION]` return a JSON Schema, an example, the required permission, the fields that carry a secret and whether the deployment supports the action.
- 11de8f5: Name the field that a management action rejects. The error details contain a message, the path of the field and a hint, for example for an unknown field or a route to a provider that does not exist. The CLI, the console and the Gateway Cloud console show them. The error codes do not change.
- b85f59b: Pool several of your own upstream accounts. `account.connect` registers a service, its key and the pool membership in one step, and an alias route with `Pool` uses every account of the pool that offers the model. An owned account serves only the virtual keys of its owner. `pool.set`, `pool.delete` and `pool.list` manage the pools, with tiers and the strategies `reset_soonest`, `balanced` and `ordered`.
- 5b3445b: Show the usage windows, renewal date, fee and list value of your own subscriptions with `account.usage`. The gateway reads the documented usage APIs of OpenCode Go and MiniMax M Plan and estimates other plans from the recorded use. The `reset_soonest` strategy uses the windows, and the alert kinds `pool`, `credential` and `renewal` watch accounts and pools.

## 0.5.0

### Minor Changes

- 4400eaa: Add setup presets for OpenCode Go, MiniMax M Plan, Kimi Code, Synthetic, StepFun Step Plan and Ollama Cloud. Presets name their billing kind and key page. Hosted workspaces can register every curated remote provider, including base URLs with a path.
- 857a7b0: Price cache writes and context tiers separately, and keep manual model values when a provider sync reports different ones. `model.set` accepts `CachedUSD`, `CacheWriteUSD`, `Tiers` and `Clear`.
- abc556b: Add prices, limits and capabilities from models.dev to curated providers every day, and refresh each provider's own model index automatically. A price that drops to zero or changes by more than a factor of 4 waits for a decision in `model.review` and `model.resolve`. Set `MODELS_DEV_URL` to a mirror or to `off` to stop the download.

### Patch Changes

- 7df5df2: Accept the native requests of Claude Code and Codex. The gateway forwards the `beta` query parameter, `context_management` and `safeguards` of the Messages API and `client_metadata` of the Responses API, and it accepts the same virtual key in two headers.

## 0.4.0

### Minor Changes

- 7dc96a4: Move a request to another permitted provider account when one account is rejected, out of balance or out of quota. Cooldowns now follow the recovery time of the provider or back off exponentially, and `credential.list` shows the reason and end of each block.
- d2ac125: Keep each Claude Code, Codex and OpenCode conversation on the provider account that served it, without the `X-Delino-Gateway-Session` header. The gateway reads the session that these agents already send, and gives OpenCode a stable pseudonym in the `x-opencode-session` header that OpenCode Go requires.
- 0fb58a9: Let an AI agent manage a Gateway Cloud workspace. Users can create and revoke service tokens for their own teams and workspaces, preview, apply, roll back and import workspace configurations, read provider status, and record alerts. Every provider of a configuration must pass the same approval as `provider.set`.

### Patch Changes

- 7dc96a4: Recover a route whose provider reports a remaining quota without a usable reset time. Such a counter now expires after one minute instead of excluding the route forever, and a reset given as a bare number of seconds is accepted.

## 0.3.0

### Minor Changes

- 0eb3aa7: Let the Gateway Cloud console at `https://gateway.delino.io` call the management services from a browser. Set `CORS_ORIGINS` to replace the allowed origins.

### Patch Changes

- f8aa85e: Return the caller's own cancellation or deadline status when its context ends during a shared Logto signing-key lookup, even when the shared fetch has already failed, so the request no longer logs a false `auth_rejected` record.

## 0.2.1

### Patch Changes

- 000aa68: Group HTTP server error reports from scoped IPv6 clients (for example `[fe80::1%eth0]:51234`) into one issue by replacing the address and port with `<addr>` in the grouping key.
- 0106365: Keep every log attribute in error reports, with the value that the log shows. Attributes whose names contain a dot no longer overwrite grouped attributes (the report key now writes such a dot as `\.` and a backslash as `\\`), durations, times, lists and objects keep their JSON form, and a value such as NaN no longer removes all attributes from the report.
- e26b86f: Keep server telemetry shutdown bounded when standard output stops taking data. A failed shutdown now waits for its `telemetry_shutdown_failed` record only until the shutdown deadline, plus at most 100 milliseconds, instead of waiting for as long as the write is blocked.
- 13f2071: Record an error report delivery that ends with any non-2xx response, and give a
  delivery that gets no response the `transport` error class.
- c3ca470: Stop at startup when `OTEL_RESOURCE_ATTRIBUTES` has an empty attribute key or a value that is not valid UTF-8 after percent decoding. Before, the server started and silently lost the entry or the resource metadata series.
- 05610d7: Reject a configured browser origin that has an IPv6 address without brackets (for example `https://2001:db8::1:8443`), even with `GODEBUG=urlstrictcolons=0`, instead of reading the last group as a port. Write the address in brackets.
- 24a69db: Return no deadline error when server telemetry shuts down again after the error
  reports were sent. A repeated or overlapping shutdown with time left no longer
  writes a `telemetry_shutdown_failed` record with the `deadline_exceeded` class
  for them.
- 665942a: Stop error reports when server telemetry shuts down. A shutdown that reaches its deadline or is canceled now cancels the report request in flight and sends no other report, and loggers that the server created earlier no longer submit reports after the shutdown starts.
- 7be5e64: Stop continuous profiling once when server telemetry shuts down more than one time. A repeated shutdown no longer waits for its whole deadline on the stopped profiler or leaves a goroutine behind, and overlapping shutdown calls no longer crash the server.

## 0.2.0

### Minor Changes

- 56feb4f: Manage customer installations, publish versioned policies and receive signed Hybrid usage and status events.
- 2f3e0f6: Run the Gateway with Logto workspace management, customer provider credentials and virtual inference keys.
