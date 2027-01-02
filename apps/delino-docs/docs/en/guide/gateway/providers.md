# Providers and keys

A provider is an upstream API endpoint. A provider key is the credential of your account at that provider. Applications never receive a provider key.

To change providers and provider keys, you need the `manage_keys` permission in the workspace. The [owner and admin roles](/guide/gateway/access#roles) have it.

**Warning:** A call to a real provider can cause charges from that provider. Set [limits](/guide/gateway/policies) before you route applications to it.

## Add a provider in the console

1. Open **Providers**, and select the **Preset catalog** tab.
2. Search for the provider. A provider with setup defaults shows its base URL and **Use preset**. For the other entries, select **Set up manually**.
3. Review the values and change them if necessary:

   | Field                                  | Meaning                                                                                                                    |
   | -------------------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
   | **Name**                               | The name that routes use. It cannot contain `/`.                                                                           |
   | **Base URL**                           | The API origin, without the operation path. For example, `https://api.openai.com`.                                         |
   | **Self-hosted provider**               | Marks the provider as local. Only [local-only aliases](/guide/gateway/routing#local-only) and policies check this setting. |
   | **Require a provider key**             | Refuses routes that have no provider key.                                                                                  |
   | **Allowed API paths, comma-separated** | The operations that the gateway can send to this provider.                                                                 |

4. Select **Add provider**.

A preset is only a set of suggested values. It does not prove that your account can use the API. The [model catalog](#models) supplies the prices.

A preset of the `subscription` kind is for a plan with a fixed fee. For such a plan, follow [Pools of your own accounts](/guide/gateway/account-pools), and read the provider's rules first. These presets require a version later than 0.3.0.

The console can only add providers with a new name. If the name already exists, it shows **That provider already exists. Choose a new name.** To change a provider, use the CLI.

## Add a provider with the CLI

1. Find the setup defaults:

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, Kind, BaseURL, RequiresKey, Operations, Auth, SessionHeader, ForwardUserAgent, KeyURL}'
   ```

   If `Auth`, `SessionHeader` or `ForwardUserAgent` has a value, copy it too. `KeyURL` is the page where you create a key.

2. Register the provider:

   ```bash
   printf '%s\n' '{
     "Name": "openai",
     "BaseURL": "https://api.openai.com",
     "RequiresKey": true,
     "Operations": ["/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/models"],
     "CreateOnly": true
   }' | delino-gateway rpc provider.set --input -
   ```

`provider.set` replaces the entire provider. With `"CreateOnly": true`, it refuses a name that already exists. When you change a provider, omit `CreateOnly` and send every field again. You cannot change the `BaseURL` while the provider has a provider key. Revoke its keys first, or add a provider with a new name.

### Provider fields {#fields}

| Field              | Default               | Meaning                                                                                                                    |
| ------------------ | --------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| `Name`             | Required              | Name of up to 512 bytes, without `/`.                                                                                      |
| `BaseURL`          | Required              | HTTPS origin, with an optional path prefix. It cannot contain a user name, a query or a fragment.                          |
| `RequiresKey`      | `false`               | Refuse a route without a provider key.                                                                                     |
| `Operations`       | Chat completions only | Allowed [operation paths](/guide/gateway/inference-api#operations). Without this field, only `/v1/chat/completions` works. |
| `Local`            | `false`               | Requests stay on your own systems. Set it only after you check where the provider processes requests.                      |
| `Limits`           | None                  | [Limits](/guide/gateway/policies#limits) for all requests from the workspace to this provider.                             |
| `Auth`             | Native API header     | `bearer` sends the key as a bearer token for every operation.                                                              |
| `SessionHeader`    | None                  | `x-opencode-session` sends a pseudonym of the [session](/guide/gateway/routing#sessions). OpenCode Go requires it.         |
| `ForwardUserAgent` | `false`               | Send the client's `User-Agent` to the provider.                                                                            |
| `Mock`             | `false`               | Create a [mock provider](#mock). It has no `BaseURL` and no key.                                                           |
| `Steps`            | None                  | Scripted responses for a mock provider.                                                                                    |

Plain HTTP works only for `localhost` and loopback IP addresses, such as Ollama, LM Studio or vLLM on the gateway host. In a container, a loopback address is the container itself.

Write Gemini operations with the literal text `{model}`, for example `/v1beta/models/{model}:generateContent`.

The gateway sends the provider key in the native API's header: `X-Api-Key` for `/v1/messages`, `X-Goog-Api-Key` for the Gemini paths, and `Authorization: Bearer` for all other paths. With `"Auth": "bearer"`, it uses `Authorization: Bearer` for all paths. It does not support other authentication schemes, such as signed requests.

## Add a provider key {#keys}

In the console, open **Provider keys** and select **+ Save provider key**. Enter the provider name, a key name and the secret, and select **Save provider key**.

With the CLI, send the secret over standard input:

```bash
read -rs -p 'Provider key: ' secret
printf '%s' "$secret" |
  jq -Rs '{Name: "service", Provider: "openai", Secret: .}' |
  delino-gateway rpc credential.set --input -
unset secret
```

The gateway encrypts the secret with the installation key. No command or page shows it again.

### Restrict a provider key {#restrict}

| Field        | Meaning                                                                                                                                                             |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Account`    | A name for the upstream account. Usage counts keys with the same `Account` as one account. You cannot change it later.                                              |
| `QuotaGroup` | A name for keys that share one upstream quota.                                                                                                                      |
| `Users`      | IDs of the users and service accounts whose virtual keys can use this key.                                                                                          |
| `Keys`       | IDs of the virtual keys that can use this key.                                                                                                                      |
| `Models`     | Upstream models that this key can call.                                                                                                                             |
| `Limits`     | [Limits](/guide/gateway/policies#limits) for this key.                                                                                                              |
| `OwnAccount` | `true` states that the account is your own. Only your own virtual keys can then use this key. See [Pools of your own accounts](/guide/gateway/account-pools#rules). |
| `Endpoints`  | Other providers on the same host that accept this key, for example, for another API format. They share one quota.                                                   |

If you omit a list, it adds no restriction. An empty list allows nothing.

### Use a secret store {#secret-reference}

The gateway can read a provider key from Vault, Infisical, AWS Secrets Manager, Google Secret Manager or Azure Key Vault. The operator registers the secret in the [`SECRET_STORES` setting](/guide/gateway/settings#secret-stores). You then send its reference name instead of the secret:

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

The gateway reads the store for each request. If the store does not answer, the gateway does not use an old value. It skips this key's routes for 30 seconds and tries another route if the alias has one.

### Rotate a provider key {#rotate}

1. Create a new key at the provider.
2. Save it with the same name and the same provider. In the console, select **Rotate** in the key's row. The restrictions stay in place, and new requests use the new secret immediately.
3. Revoke the old key at the provider.

### Revoke a provider key {#revoke}

In the console, select **Revoke**. With the CLI:

```bash
printf '%s\n' '{"Name":"service"}' |
  delino-gateway rpc credential.revoke --input -
```

**Warning:** This command also removes every route that uses the key. An alias with no other routes is deleted. If you save a key with the same name later, you must bind the routes again.

## Model catalog and prices {#models}

A workspace's catalog holds each model's context size, prices, features and retirement date. The gateway uses these values for routes that do not specify them.

For each value, the gateway uses the first of these sources that has it:

1. **Your value:** You set it in the console or with `model.set`.
2. **The provider:** The gateway reads the provider's model list once a day, and also soon after you save a new provider key. The provider's `Operations` must contain `/v1/models`.
3. **models.dev:** The public catalog of [models.dev](https://models.dev) has prices, context sizes and features. The gateway uses it for providers that have a preset's base URL.

The gateway downloads the models.dev catalog at most once a day. The request contains no data about your installation. Without internet access, the gateway uses the copy included in its release. Use the [`MODELS_DEV_URL` setting](/guide/gateway/settings) to choose a mirror or stop the download. Daily updates require a version later than 0.3.0.

To read a provider's model list immediately, open **Models** and select **Sync models**, or use the CLI:

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- The sync reads `<BaseURL>/v1/models` with a bearer token and expects a list in the OpenAI format. It does not work with Anthropic's and Gemini's native model lists.
- Most providers return only model IDs. OpenRouter also returns prices, context sizes and features. For a provider that is in models.dev, the gateway adds these values. For other providers, add them to the model or the route.
- If a sync that you started fails, the gateway marks all of that provider's models as stale and refuses routes to them with the reason `stale_model`. Fix the problem and sync again. Models that are not in the catalog are not affected. If the daily sync fails, the previous list stays in use.
- The daily sync never uses a shared provider key that has a `Users` or `Keys` restriction. If a provider has only such keys, start the sync yourself.

To add or correct values, select **+ Update model**, or use the CLI. Prices are in USD per token, as decimal strings. For example, USD 2.50 per million tokens is `0.0000025`.

```bash
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "InputUSD": "<usd-per-input-token>",
  "OutputUSD": "<usd-per-output-token>",
  "Context": 128000,
  "Features": ["streaming", "tools", "structured_outputs"]
}' | delino-gateway rpc model.set --input -
```

You can also set `CachedUSD`, `CacheWriteUSD` and [`Tiers`](/guide/gateway/routing#price-tiers). If you set `InputUSD`, also set the cache prices, because the other sources' cache prices then no longer apply. A value that you set stays even when a later sync reports a different one. To go back to the next source's value, name the field in `Clear`:

```bash
printf '%s\n' '{"Provider":"openai","ID":"<upstream-model>","Clear":["InputUSD"]}' |
  delino-gateway rpc model.set --input -
```

`model.list` shows the source of each value in `Fields` and the unused values in `Hidden`. This behavior requires a version later than 0.3.0.

### Review large price changes {#price-review}

A sync applies a model's first price and small price changes immediately. A change waits for your decision if it sets a price to zero or raises or lowers a price by more than a factor of 4. Until then, the current price stays in use.

In the console, open **Models**. If any changes are waiting, the **Price changes to review** table shows the current and new prices per million tokens. Compare the new price with the provider's pricing page, and select **Accept** or **Keep current**.

With the CLI:

```bash
delino-gateway rpc model.review --json |
  jq '.[] | {Provider, Model, Current, Proposed, Source, Proposal}'
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "Proposal": "<proposal>",
  "Decision": "accept"
}' | delino-gateway rpc model.resolve --input -
```

- With the `keep` decision, the gateway asks again only when the new price changes.
- If the new price changed after you read it, the command fails with the code `already_exists`. Read the list again.
- A price that you set yourself applies immediately and ends the review.

### Prices of zero {#zero-prices}

The gateway never marks a route as free because a price in the catalog is zero.

- For a preset of the `subscription` kind, a zero price from models.dev is a known price. The requests work and count toward the token and request limits, but not toward a budget.
- For a preset of the `metered` kind, an initial zero price from models.dev can also mean that the price is missing. The price then stays unknown, and the gateway refuses the route. If the model is free, set `Free` on the route.

### Model retirement {#retirement}

A model can have a retirement date and a replacement. From that date, the gateway refuses the model with the reason `retired_model`.

Open the **Upcoming retirements** tab, or use `model.retirements` with `{"Days":90}`. The result shows the aliases that use each model, the requests from the last 30 days, and two separate key lists: `RecentKeys` for keys that called the model in the last 30 days (including revoked keys) and `PotentialKeys` for active keys whose current static grants permit a configured route. An [alert rule](/guide/gateway/monitoring#alerts) can send a webhook before the date.

## Use a mock provider {#mock}

A mock provider returns scripted responses. Use it for tests and demos, and to check fallback behavior.

Without steps, it returns a chat completion with the content `Mock`, or the same content as a stream. For the Anthropic and Gemini formats, supply a body in that format.

This provider fails once and then succeeds:

```bash
printf '%s\n' '{
  "Name": "flaky",
  "Mock": true,
  "Steps": [
    {"Status": 503},
    {"Status": 200, "Body": "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"Hello!\"}}]}"}
  ]
}' | delino-gateway rpc provider.set --input -
```

Each request uses the next step. After the last step, the provider keeps repeating it. When you save the provider again, it starts from the first step.

| Step field    | Meaning                                                                               |
| ------------- | ------------------------------------------------------------------------------------- |
| `Status`      | HTTP status from 200 to 599. The default is 200.                                      |
| `Body`        | Response body.                                                                        |
| `ContentType` | The default is `application/json`.                                                    |
| `Chunks`      | List of raw server-sent events, for a stream. Each chunk must end with an empty line. |
| `Delay`       | Delay before the response, in nanoseconds.                                            |
| `Ambiguous`   | Simulates a connection that breaks after the request. The outcome is `uncertain`.     |

One alias cannot have mock routes and real routes at the same time.

## Delete a provider

A provider that has a route or a provider key cannot be deleted. Delete its aliases or routes, revoke its keys, and then delete it in **Providers** or with `provider.delete` and `{"Name":"<provider>"}`.

## Next steps

- [Aliases and routing](/guide/gateway/routing) makes the provider available to applications.
- [Pools of your own accounts](/guide/gateway/account-pools) explains how to connect several subscriptions with one command.
