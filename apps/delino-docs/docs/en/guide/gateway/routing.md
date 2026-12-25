# Aliases and routing

An alias is the model name that applications send. Its routes tell the gateway which providers and models can answer, in which order, and at which price.

To change aliases, you need the `manage` permission in the workspace.

## Bind an alias {#bind}

In the console:

1. Open **Aliases**, and select **Bind alias**.
2. Enter the **Alias name**, and the values of the first route. To use a [pool of your own accounts](/guide/gateway/account-pools), select **Account pool** in **Route to**, and enter the name of the pool.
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

`alias.set` replaces the complete alias. The console form shows only a part of the settings, and keeps the settings that it does not show. If you change a route from a provider to a pool, the form removes the settings that a route to a pool [cannot have](/guide/gateway/account-pools#pool).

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
| `CachedUSD`, `CacheWriteUSD`, `ReasoningUSD`   | Price of cache reads, cache writes and reasoning tokens. By default, the input price applies to the cache and the output price to reasoning.                                     |
| `Tiers`                                        | [Higher prices](#price-tiers) for requests with a large input.                                                                                                                   |
| `ImageUSD`, `AudioSecondUSD`, `VideoSecondUSD` | Price per image, per second of audio and per second of video.                                                                                                                    |
| `Free`                                         | `true` if the route has no cost. You cannot combine it with a price.                                                                                                             |
| `Priority`, `KeyPriority`                      | Order of the routes. The lower number is first. The default is 0.                                                                                                                |
| `Weight`                                       | Share of the requests between routes with the same priority.                                                                                                                     |
| `TimeoutSeconds`                               | Time limit of one attempt on this route. The default is 120 seconds, and the time limit of the workspace also applies.                                                           |
| `Region`, `RetentionDays`                      | Facts about the route that [access rules](/guide/gateway/policies#access) can check. The gateway does not verify them.                                                           |
| `Version`                                      | A name for the model version. The [result cache](/guide/gateway/configuration#cache) needs it.                                                                                   |
| `ExpectedOutput`, `BytesPerToken`              | Values for the cost estimate. The defaults are 256 output tokens and 4 bytes per token.                                                                                          |

**A route without a known price does not work.** The gateway cannot check a budget without a price, so it answers `price_unknown`. For many providers, the [model catalog](/guide/gateway/providers#models) supplies the prices. For the others, set the prices, or mark the route as free. An administrator can permit unknown prices with `AllowUnknownPrice` in the [workspace configuration](/guide/gateway/configuration#settings).

`Free` and the feature list are your statements. Check them with the documentation of the provider.

### Prices for large inputs {#price-tiers}

Some models have higher prices above an input size. `Tiers` describes these prices. In this example, a request with more than 200,000 input tokens uses the higher prices for all its tokens:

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
- A route can have at most 16 tiers, with increasing values of `AboveInput`.
- A tier without `InputUSD` or `OutputUSD` keeps the usual price for that side. A tier with an input price but without a cache price uses its input price for the cache.
- `CacheWriteUSD` is one price for all cache lifetimes. If your applications use a longer lifetime with a higher price, enter the higher price.
- `CacheWriteUSD` and `Tiers` need a version after 0.3.0.

The prices of a route have priority over the prices of the model catalog. If a route sets `InputUSD`, the gateway does not use the cache prices and tiers of the catalog for the route.

## Test the route before you send traffic {#simulate}

A simulation makes the same decision as a real request, but sends nothing and reserves nothing.

In the console, open **Aliases**, and then the **Simulator & Cost estimator** tab. Enter the virtual key ID (not the token), the alias and an input. Select **Simulate routing** or **Estimate cost**.

With the CLI:

```bash
printf '%s\n' '{"Key":"<virtual-key-id>","Model":"coding","Text":"Hello"}' |
  delino-gateway rpc simulate --input - --json |
  jq '{Routes: [.Routes[]? | {Provider, Model, Cost}], Denied, Denial, Selected}'
```

- `Routes` lists the permitted routes in the order of use. `Cost` is the estimate in micro-USD.
- `Denied` lists each refused route with its [reasons](/guide/gateway/troubleshooting#denied).
- `Selected` is the index of the route that the limits permit now, or `-1`.

To simulate a complete request, send `Path` and `Body` instead of `Text`. For example, a body with `"stream": true` shows whether the route supports streaming.

## How the gateway selects a route {#order}

For each request, the gateway removes the routes that the request cannot use. Then it sorts the other routes with these rules, in this order:

1. The model of the first [routing rule](#rules) that matches.
2. The provider key that served the same [session](#sessions) last.
3. `Priority`, and then `KeyPriority`.
4. The strategy of the alias.
5. The remaining quota that the provider reported.
6. The weight.
7. The order in the list.

The strategy of an alias is one of these values of `Strategy`:

| Strategy             | Order between routes with the same priority            |
| -------------------- | ------------------------------------------------------ |
| `priority` (default) | No additional rule.                                    |
| `cost`               | Lowest estimated cost first.                           |
| `latency`            | Lowest mean latency first. Unmeasured routes are last. |
| `availability`       | Highest success rate first.                            |

To send approximately 10% of the requests to a new model, give two routes the same priority and the weights 90 and 10.

If the limits of the first route are exhausted, for example the budget of its provider, the gateway uses the next route in the order.

A route to a pool can use several accounts. The [strategy of the pool](/guide/gateway/account-pools#pool) sets their order, and the routes before and after it keep their place in the list.

### Sessions {#sessions}

A session is one conversation of a client. The gateway keeps a session on the provider key that served it last, so that the provider can reuse its prompt cache. If this key cannot serve a request, the gateway uses another permitted route, and the session moves to the key that succeeds. A session ends after 24 hours without a successful request.

The gateway uses the first of these identifiers:

| Client                             | Identifier                                                                     |
| ---------------------------------- | ------------------------------------------------------------------------------ |
| Your application                   | `X-Delino-Gateway-Session` header                                              |
| Claude Code                        | `X-Claude-Code-Session-Id` header                                              |
| OpenCode                           | `X-OpenCode-Session` header                                                    |
| Codex                              | `Session-Id` or `Session_id` header                                            |
| Claude Code                        | `session_id` in the JSON string of `metadata.user_id` in a `/v1/messages` body |
| Codex and other clients for OpenAI | `prompt_cache_key` in a `/v1/responses` or `/v1/chat/completions` body         |

- Sessions are separate for each workspace, virtual key and alias. The gateway stores only a hash of the identifier.
- The gateway ignores an identifier of more than 512 bytes. A plain `metadata.user_id` does not select a session.
- A session never overrides a policy, a limit or a blocked provider key.
- The gateway does not forward these headers. If a provider has a [`SessionHeader`](/guide/gateway/providers#fields) or is at `opencode.ai`, the gateway sends it a pseudonym of the session.

### Routing rules {#rules}

A rule prefers one model of the alias when all its conditions match. The other routes stay available for fallback.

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

- `Task` compares the value with the `X-Delino-Gateway-Task` header.
- `Keywords` matches if the input contains one of the words. Upper and lower case are the same.
- `MinComplexity` is the minimum input size in estimated tokens, with 4 bytes for each token.

The gateway evaluates the rules in the order of the list. The console does not show rules or strategies in its form. Set them with the CLI or in the [YAML configuration](/guide/gateway/configuration).

### Local-only aliases {#local-only}

With `"LocalOnly": true`, the gateway accepts only routes to providers that are marked as local, and mock providers. It refuses to save an alias with another route.

## Fallback {#fallback}

The gateway tries the next route after these failures:

- The provider answers with status 401, 402, 403 or 429, or with a status from 500 to 599.
- The gateway cannot connect to the provider.
- The gateway cannot read the provider key from its secret store.

After 401, 402 or 403, the gateway does not use the same provider key again for the request. The same applies when a 429 says that the quota of the account is used up. After another 429 or a server error, it can use a different model with the same key.

It does not try another route in these cases:

- The provider refuses the request with another status, such as 400, 404 or 422. The gateway returns the status with the code `upstream_failure`.
- The request refers to a stored response, a file, a batch or a video. It stays with the provider key that owns this object.
- The response already started, also if only a stream comment was sent.
- The gateway sent the request, but the connection broke or timed out. The provider possibly did the work, so a second request could cost twice. The code is `uncertain` or `timeout`. See [Settle an uncertain request](/guide/gateway/usage#settle).

If all permitted routes fail, the application gets the most useful failure in this order: a rate limit, an outage, an account without balance or quota, a refusal, and a rejected provider key. For a rate limit or an account without quota, `Retry-After` gives the seconds until the first route is available again. If all routes only wait for such a time, the gateway answers with status 429 and `Retry-After`, and does not call a provider.

The request log shows each attempt with its status, its duration and the next provider.

## Health and recovery {#health}

The gateway records the result of each real attempt for each provider and model.

- After 3 consecutive failures (server errors or timeouts), the model is unhealthy. The gateway refuses its routes with the reason `provider_unhealthy`.
- After a refused provider key or an exhausted account, the gateway [blocks the key](#blocked-keys) for some time. The reason is `key_unavailable`. These results do not count as a failure of the model.
- If the provider reports its remaining quota in the response headers, the gateway refuses a route without sufficient quota until the reset time. The reason is `quota_exhausted`. If the gateway cannot read the reset time, it ignores the quota after one minute.

**An unhealthy model recovers only through a successful health probe.** Time alone does not recover it, and without probes the model stays unavailable. Probes are off by default. Turn them on before you use an alias in production:

1. Add `/v1/models` to the `Operations` of the provider. The probe reads this path, and looks for the model ID in the list.
2. Set a probe interval in the [workspace configuration](/guide/gateway/configuration). Durations are in nanoseconds. This example probes each model every 30 seconds:

   ```yaml
   Health:
     Failures: 3
     Recoveries: 1
     ProbeInterval: 30000000000
     KeyCooldown: 60000000000
   ```

A probe needs a model list in the OpenAI format, with bearer authentication, and it never uses a provider key that has a `Users` or `Keys` restriction. If the workspace policy restricts `CIDRs`, the list must contain `127.0.0.1`, because the probe uses this address. The native APIs of Anthropic and Gemini do not have such a list. For these providers, do not add `/v1/models`: the refused probe would stop the use of the key. Set `Failures` to a high number instead, for example `1000000`.

If a model is already unhealthy and you cannot use probes, register the same endpoint as a provider with a new name, add its key, and bind the routes to it.

### Blocked provider keys {#blocked-keys}

The result of a provider can block a provider key for all requests. `credential.list` shows the cause in `Block.Reason` and the end in `Block.Until`:

| Reason         | Answer of the provider                                                                                      | Duration                                                                                                                             |
| -------------- | ----------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `throttled`    | 429                                                                                                         | The time that the provider gives. Without it, one minute, and two times as long after each further refusal, for a maximum of 1 hour. |
| `unauthorized` | 401                                                                                                         | One minute.                                                                                                                          |
| `exhausted`    | 402, or a 403 or 429 with a known error code for a missing balance, a used quota or an expired subscription | The time in `Retry-After`. Without it, 10 minutes, and two times as long after each further refusal, for a maximum of 6 hours.       |

- The gateway uses at most 24 hours from a time that the provider gives.
- `Health.KeyCooldown` in the [workspace configuration](/guide/gateway/configuration) changes the one minute. The first `exhausted` block takes 10 times this value.
- Another status 403 refuses only the one request. It does not block the key.
- A successful request ends the block. After you add balance or renew a subscription, [save the provider key again](/guide/gateway/providers#rotate) with the same name to end the block immediately.

### See the health

To see the health, open **Providers**. With the CLI, use `provider.list`: `Status` is `healthy`, `unhealthy`, `stale` (no result in the last hour) or `unknown`.

## Next steps

- [Policies and budgets](/guide/gateway/policies) restricts who can use the routes.
- [Virtual keys](/guide/gateway/virtual-keys) gives applications access.
