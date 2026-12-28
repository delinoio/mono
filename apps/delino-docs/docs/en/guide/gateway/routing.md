# Aliases and routing

An alias is the model name that applications send. Its routes tell the gateway which providers and models can answer, in which order, and at which price.

To change aliases, you need the `manage` permission in the workspace.

## Bind an alias {#bind}

In the console:

1. Open **Aliases**, and select **Bind alias**.
2. Enter the **Alias name** and the values for the first route. To use a [pool of your own accounts](/guide/gateway/account-pools), select **Account pool** in **Route to** and enter the pool's name.
3. To add another route, select **+ Add fallback route**. Use **Move up** and **Move down** to change the order.
4. Select **Bind alias**.

With the CLI:

```bash
printf '%s\n' '{
  "Name": "coding",
  "Routes": [
    {
      "Provider": "openai",
      "Key": "service",
      "Model": "<upstream-model>",
      "Context": 128000,
      "Features": ["streaming", "tools", "structured_outputs"],
      "InputUSD": "<usd-per-input-token>",
      "OutputUSD": "<usd-per-output-token>"
    },
    {
      "Provider": "openrouter",
      "Key": "openrouter-service",
      "Model": "<fallback-model>",
      "Context": 128000,
      "Features": ["streaming", "tools", "structured_outputs"],
      "InputUSD": "<usd-per-input-token>",
      "OutputUSD": "<usd-per-output-token>"
    }
  ]
}' | delino-gateway rpc alias.set --input -
```

`alias.set` replaces the entire alias. The console form shows only some of the settings and keeps the ones that it does not show. If you change a route from a provider to a pool, the form removes the settings that a route to a pool [cannot have](/guide/gateway/account-pools#pool).

For the Gemini paths, the alias name is part of the URL. Use only letters, digits, `.`, `_` and `-` in such a name.

### Route fields {#route-fields}

| Field                                          | Meaning                                                                                                                                                                          |
| ---------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Provider`                                     | Provider name. Required, except for a route with `Pool`.                                                                                                                         |
| `Model`                                        | Model ID at the provider. Required.                                                                                                                                              |
| `Key`                                          | Provider key name. Required if the provider requires a key.                                                                                                                      |
| `Pool`                                         | Name of a [pool of your own accounts](/guide/gateway/account-pools#pool). It replaces `Provider` and `Key`.                                                                      |
| `Context`                                      | Context size in tokens. For a real provider, set it here or in the model catalog. Without a value, the gateway refuses the route with `context_limit`. A mock route uses 8192.   |
| `Features`                                     | What the model supports: `streaming`, `tools`, `structured_outputs`, `images`, `reasoning`. If a request needs a feature that is not in the list, the gateway refuses the route. |
| `InputUSD`, `OutputUSD`                        | Price in USD per token.                                                                                                                                                          |
| `CachedUSD`, `CacheWriteUSD`, `ReasoningUSD`   | Prices of cache reads, cache writes and reasoning tokens. Defaults: input price for the cache ([exceptions](#price-tiers)), output price for reasoning.                          |
| `Tiers`                                        | [Higher prices](#price-tiers) for requests with a large input.                                                                                                                   |
| `ImageUSD`, `AudioSecondUSD`, `VideoSecondUSD` | Price per image, per second of audio and per second of video.                                                                                                                    |
| `Free`                                         | `true` if the route has no cost. You cannot combine it with a price.                                                                                                             |
| `Priority`, `KeyPriority`                      | Order of the routes. Lower numbers come first. The default is 0.                                                                                                                 |
| `Weight`                                       | Share of the requests between routes with the same priority.                                                                                                                     |
| `TimeoutSeconds`                               | Time limit of one attempt on this route. The default is 120 seconds, and the workspace's time limit also applies.                                                                |
| `Region`, `RetentionDays`                      | Facts about the route that [access rules](/guide/gateway/policies#access) can check. The gateway does not verify them.                                                           |
| `Version`                                      | A name for the model version. The [result cache](/guide/gateway/configuration#cache) requires it.                                                                                |
| `ExpectedOutput`, `BytesPerToken`              | Values for the cost estimate. The defaults are 256 output tokens and 4 bytes per token.                                                                                          |

**A route without a known price does not work.** The gateway cannot check a budget without a price, so it returns `price_unknown`. For many providers, the [model catalog](/guide/gateway/providers#models) supplies the prices. For the others, set the prices, or mark the route as free. An administrator can allow unknown prices with `AllowUnknownPrice` in the [workspace configuration](/guide/gateway/configuration#settings).

The gateway relies on your values for `Free` and the feature list. Check them against the provider's documentation.

### Prices for large inputs {#price-tiers}

Some models cost more above a certain input size. `Tiers` describes these prices. In this example, a request with more than 200,000 input tokens uses the higher prices for all its tokens:

```json
{
  "InputUSD": "0.000002",
  "OutputUSD": "0.000012",
  "CachedUSD": "0.0000002",
  "Tiers": [
    {
      "AboveInput": 200000,
      "InputUSD": "0.000004",
      "OutputUSD": "0.000018",
      "CachedUSD": "0.0000004"
    }
  ]
}
```

- The input size includes cache reads and cache writes. The gateway uses the highest tier that the request exceeds.
- A route can have at most 16 tiers, with increasing `AboveInput` values.
- A tier without `InputUSD` or `OutputUSD` keeps the usual price for that side. A tier with an input price but without a cache price uses its input price for the cache.
- Anthropic reports cache writes in `cache_creation_input_tokens`, with a lifetime of 5 minutes or 1 hour. Without `CacheWriteUSD`, a 5-minute write costs 1.25 times the input price. A 1-hour write costs 2 times the input price, or `CacheWriteUSD` if that is higher. A `CacheWriteUSD` of `0` makes all writes free. These prices apply to every provider that reports cache writes in this way. If your provider charges another price, enter it in `CacheWriteUSD`.
- All other cache writes cost `CacheWriteUSD`, or the input price without it.
- `CacheWriteUSD` and `Tiers` require a version later than 0.3.0. The prices by cache lifetime require a version later than 0.6.4.

A route's prices take precedence over the model catalog's prices. If a route sets `InputUSD`, the gateway does not use the catalog's cache prices and tiers for that route.

## Test the route before you send traffic {#simulate}

A simulation makes the same decision as a real request but sends nothing and reserves nothing.

In the console, open **Aliases**, and then the **Simulator & Cost estimator** tab. Enter the virtual key ID (not the token), the alias and an input. Select **Simulate routing** or **Estimate cost**.

With the CLI:

```bash
printf '%s\n' '{"Key":"<virtual-key-id>","Model":"coding","Text":"Hello"}' |
  delino-gateway rpc simulate --input - --json |
  jq '{Routes: [.Routes[]? | {Provider, Model, Cost}], Denied, Denial, Selected}'
```

- `Routes` lists the allowed routes in the order in which they are used. `Cost` is the estimate in micro-USD.
- `Denied` lists each refused route with its [reasons](/guide/gateway/troubleshooting#denied).
- `Selected` is the index of the route that the limits currently allow, or `-1`.

To simulate a complete request, send `Path` and `Body` instead of `Text`. For example, a body with `"stream": true` shows whether the route supports streaming.

## How the gateway selects a route {#order}

For each request, the gateway removes the routes that the request cannot use. It then sorts the remaining routes by these rules, in this order:

1. The model of the first [routing rule](#rules) that matches.
2. The provider key that last served the same [session](#sessions).
3. `Priority`, and then `KeyPriority`.
4. The alias's strategy.
5. The remaining quota that the provider reported.
6. The weight.
7. The order in the list.

Set the alias's strategy to one of these `Strategy` values:

| Strategy             | Order between routes with the same priority            |
| -------------------- | ------------------------------------------------------ |
| `priority` (default) | No additional rule.                                    |
| `cost`               | Lowest estimated cost first.                           |
| `latency`            | Lowest mean latency first. Unmeasured routes are last. |
| `availability`       | Highest success rate first.                            |

To send about 10% of the requests to a new model, give two routes the same priority and the weights 90 and 10.

If the first route's limits are exhausted, for example its provider's budget, the gateway uses the next route in the order.

A route to a pool can use several accounts. The [pool's strategy](/guide/gateway/account-pools#pool) sets their order, and the routes before and after the pool keep their place in the list.

### Sessions {#sessions}

A session is one client conversation. The gateway keeps a session on the provider key that last served it so that the provider can reuse its prompt cache. If this key cannot serve a request, the gateway uses another allowed route, and the session moves to the key that succeeds. A session ends after 24 hours without a successful request.

The gateway uses the first of these identifiers:

| Client                         | Identifier                                                                     |
| ------------------------------ | ------------------------------------------------------------------------------ |
| Your application               | `X-Delino-Gateway-Session` header                                              |
| Claude Code                    | `X-Claude-Code-Session-Id` header                                              |
| OpenCode                       | `X-OpenCode-Session` header                                                    |
| Codex                          | `Session-Id` or `Session_id` header                                            |
| Claude Code                    | `session_id` in the JSON string of `metadata.user_id` in a `/v1/messages` body |
| Codex and other OpenAI clients | `prompt_cache_key` in a `/v1/responses` or `/v1/chat/completions` body         |

- Sessions are separate for each workspace, virtual key and alias. The gateway stores only a hash of the identifier.
- The gateway ignores an identifier of more than 512 bytes. A plain `metadata.user_id` does not select a session.
- A session never overrides a policy, a limit or a blocked provider key.
- The gateway does not forward these headers. If a provider has a [`SessionHeader`](/guide/gateway/providers#fields) or is at `opencode.ai`, the gateway sends it a pseudonym of the session.

### Routing rules {#rules}

A rule prefers one of the alias's models when all of the rule's conditions match. The other routes stay available for fallback.

```json
{
  "Name": "assistant",
  "Routes": [
    { "Provider": "demo", "Model": "small" },
    { "Provider": "demo", "Model": "large" }
  ],
  "Rules": [
    { "Name": "review", "Model": "large", "Task": "review" },
    { "Name": "sql", "Model": "large", "Keywords": ["select ", "join "] },
    { "Name": "long", "Model": "large", "MinComplexity": 2000 }
  ]
}
```

- `Task` is compared with the `X-Delino-Gateway-Task` header.
- `Keywords` matches if the input contains one of the words. Matching is not case-sensitive.
- `MinComplexity` is the minimum input size in estimated tokens, with 4 bytes per token.

The gateway evaluates the rules in list order. The console does not show rules or strategies in its form. Set them with the CLI or in the [YAML configuration](/guide/gateway/configuration).

### Local-only aliases {#local-only}

With `"LocalOnly": true`, the gateway accepts only routes to mock providers and providers that are marked as local. It refuses to save an alias that has any other route.

## Fallback {#fallback}

The gateway tries the next route after these failures:

- The provider answers with status 401, 402, 403 or 429, or a status from 500 to 599.
- The gateway cannot connect to the provider.
- The gateway cannot read the provider key from its secret store.

After 401, 402 or 403, the gateway does not use the same provider key again for the request. The same applies when a 429 says that the account's quota is used up. After another 429 or a server error, it can use a different model with the same key.

It does not try another route in these cases:

- The provider refuses the request with another status, such as 400, 404 or 422. The gateway returns the status with the code `upstream_failure`.
- The request refers to a stored response, a file, a batch or a video. It stays with the provider key that owns the object.
- The response has already started, even if only a stream comment was sent.
- The gateway sent the request, but the connection broke or timed out. The provider may have done the work, so a second request could cost you twice. The code is `uncertain` or `timeout`. See [Settle an uncertain request](/guide/gateway/usage#settle).

If all allowed routes fail, the application gets the most useful failure in this order: a rate limit, an outage, an account without balance or quota, a refusal, and a rejected provider key. For a rate limit or an account without quota, `Retry-After` gives the seconds until the first route is available again. If all routes are only waiting for such a time, the gateway answers with status 429 and `Retry-After` without calling a provider.

The request log shows each attempt with its status, its duration and the next provider.

## Health and recovery {#health}

The gateway records the result of each real attempt per provider and model.

- After 3 consecutive failures (server errors or timeouts), the model is unhealthy. The gateway then refuses its routes with the reason `provider_unhealthy` for a while.
- After a refused provider key or an exhausted account, the gateway [blocks the key](#blocked-keys) for a while. The reason is `key_unavailable`. These results do not count as model failures.
- If the provider reports its remaining quota in the response headers, the gateway refuses a route without enough quota until the reset time. The reason is `quota_exhausted`. If the gateway cannot read the reset time, it ignores the quota after one minute.

**An unhealthy model gets another try after a cooldown.** The cooldown starts at the last failure and lasts one minute, or the value of `Health.KeyCooldown`. Then one request tries the model. If this trial fails, the next cooldown is twice as long, up to 1 hour. The model is healthy again after `Health.Recoveries` successes. While every route that could serve a request is waiting in this way, the gateway answers with status 429, the code `rate_limit` and `Retry-After`, without calling a provider. In version 0.7.1 and earlier, time alone does not restore a model, and only a successful health probe does.

A health probe can restore a model before a request has to try it. Probes are off by default. To turn them on:

1. Add `/v1/models` to the provider's `Operations`. The probe reads this path and looks for the model ID in the list.
2. Set a probe interval in the [workspace configuration](/guide/gateway/configuration). Durations are in nanoseconds. This example probes each model every 30 seconds:

   ```yaml
   Health:
     Failures: 3
     Recoveries: 1
     ProbeInterval: 30000000000
     KeyCooldown: 60000000000
   ```

A probe requires a model list in the OpenAI format with bearer authentication, and it never uses a provider key that has a `Users` or `Keys` restriction. If the workspace policy restricts `CIDRs`, the list must contain `127.0.0.1`, because the probe uses this address. The native Anthropic and Gemini APIs do not have such a list. For these providers, do not add `/v1/models`, because the refused probe would block the key.

In version 0.7.1 and earlier, set `Failures` to a high number, for example `1000000`, for providers that you cannot probe. If a model is already unhealthy and you cannot use probes, register the same endpoint as a provider with a new name, add its key, and bind the routes to it.

### Blocked provider keys {#blocked-keys}

A provider's response can block a provider key for all requests. `credential.list` shows the cause in `Block.Reason` and the end in `Block.Until`:

| Reason         | Provider response                                                                                              | Duration                                                                                                                 |
| -------------- | -------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| `throttled`    | 429                                                                                                            | The time that the provider gives. Without it, one minute, doubling after each further refusal up to a maximum of 1 hour. |
| `unauthorized` | 401                                                                                                            | One minute.                                                                                                              |
| `exhausted`    | 402, or a 403 or 429 with a known error code for a missing balance, a used-up quota or an expired subscription | The time in `Retry-After`. Without it, 10 minutes, doubling after each further refusal up to a maximum of 6 hours.       |

- If the provider gives a longer time, the gateway uses at most 24 hours.
- `Health.KeyCooldown` in the [workspace configuration](/guide/gateway/configuration) changes the one-minute duration. The first `exhausted` block takes 10 times this value.
- Any other status 403 refuses only that request and does not block the key.
- A successful request ends the block. After you add balance or renew a subscription, [save the provider key again](/guide/gateway/providers#rotate) with the same name to end the block immediately.

### See the health

To see model health, open **Providers**. With the CLI, use `provider.list`: `Status` is `healthy`, `unhealthy`, `stale` (no result in the last hour) or `unknown`.

## Next steps

- [Policies and budgets](/guide/gateway/policies) restricts who can use the routes.
- [Virtual keys](/guide/gateway/virtual-keys) gives applications access.
