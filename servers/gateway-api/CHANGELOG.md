# @servers/gateway-api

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
