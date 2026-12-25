# Providers and keys

A provider is an upstream API endpoint. A provider key is the credential of your account at that provider. Applications never receive a provider key.

To change providers and provider keys, you need the `manage_keys` permission in the workspace. The [owner and admin roles](/guide/gateway/access#roles) have it.

**Warning:** A call to a real provider can cause charges from that provider. Set [limits](/guide/gateway/policies) before you route applications to it.

## Add a provider in the console

1. Open **Providers**, and select the **Preset catalog** tab.
2. Search for the provider. A provider with setup defaults shows its base URL and **Use preset**. For the other entries, select **Set up manually**.
3. Examine the values, and change them if necessary:

   | Field                                  | Meaning                                                                                                               |
   | -------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
   | **Name**                               | The name that routes use. It cannot contain `/`.                                                                      |
   | **Base URL**                           | The API origin, without the operation path. For example, `https://api.openai.com`.                                    |
   | **Self-hosted provider**               | Marks the provider as local. Only [local-only aliases](/guide/gateway/routing#local-only) and policies use this mark. |
   | **Require a provider key**             | Refuses a route that has no provider key.                                                                             |
   | **Allowed API paths, comma-separated** | The operations that the gateway can send to this provider.                                                            |

4. Select **Add provider**.

A preset is only a set of suggested values. It does not prove that your account can use the API, and it contains no prices.

The console only adds providers with a new name. If the name exists, it shows `That provider already exists. Choose a new name.` To change a provider, use the CLI.

## Add a provider with the CLI

1. Find the setup defaults:

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, BaseURL, RequiresKey, Operations}'
   ```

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

`provider.set` replaces the complete provider. With `"CreateOnly": true`, it refuses a name that exists. When you change a provider, omit `CreateOnly` and send every field again. You cannot change the `BaseURL` while the provider has a provider key. Revoke its keys first, or add a provider with a new name.

### Provider fields {#fields}

| Field         | Default               | Meaning                                                                                                                    |
| ------------- | --------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| `Name`        | Required              | Name of up to 512 bytes, without `/`.                                                                                      |
| `BaseURL`     | Required              | HTTPS origin, with an optional path prefix. It cannot contain a user name, a query or a fragment.                          |
| `RequiresKey` | `false`               | Refuse a route without a provider key.                                                                                     |
| `Operations`  | Chat completions only | Allowed [operation paths](/guide/gateway/inference-api#operations). Without this field, only `/v1/chat/completions` works. |
| `Local`       | `false`               | Requests stay on your own systems. Set it only after you check where the provider processes requests.                      |
| `Limits`      | None                  | [Limits](/guide/gateway/policies#limits) for all requests of the workspace to this provider.                               |
| `Mock`        | `false`               | Make a [mock provider](#mock). It has no `BaseURL` and no key.                                                             |
| `Steps`       | None                  | Scripted responses of a mock provider.                                                                                     |

Plain HTTP works only for `localhost` and loopback IP addresses, such as Ollama, LM Studio or vLLM on the gateway host. In a container, a loopback address is the container itself.

Write Gemini operations with the literal text `{model}`, for example `/v1beta/models/{model}:generateContent`.

The gateway sends the provider key in the header of the native API: `X-Api-Key` for `/v1/messages`, `X-Goog-Api-Key` for the Gemini paths, and `Authorization: Bearer` for all other paths. It does not support other authentication schemes, such as signed requests.

## Add a provider key {#keys}

In the console, open **Provider keys** and select **+ Save provider key**. Enter the provider name, a key name and the secret, and select **Save provider key**.

With the CLI, send the secret through standard input:

```bash
read -rs -p 'Provider key: ' secret
printf '%s' "$secret" |
  jq -Rs '{Name: "service", Provider: "openai", Secret: .}' |
  delino-gateway rpc credential.set --input -
unset secret
```

The gateway encrypts the secret with the installation key. No command and no page shows it again.

### Restrict a provider key {#restrict}

| Field        | Meaning                                                                                                                  |
| ------------ | ------------------------------------------------------------------------------------------------------------------------ |
| `Account`    | A name for the upstream account. Keys with the same `Account` count as one account in usage. You cannot change it later. |
| `QuotaGroup` | A name for keys that share one upstream quota.                                                                           |
| `Users`      | IDs of the users and service accounts whose virtual keys can use this key.                                               |
| `Keys`       | IDs of the virtual keys that can use this key.                                                                           |
| `Models`     | Upstream models that this key can call.                                                                                  |
| `Limits`     | [Limits](/guide/gateway/policies#limits) for this key.                                                                   |

If you omit a list, it adds no restriction. An empty list permits nothing.

### Use a secret store {#secret-reference}

The gateway can read a provider key from Vault, Infisical, AWS Secrets Manager, Google Secret Manager or Azure Key Vault. The operator registers the secret in the [`SECRET_STORES` setting](/guide/gateway/settings#secret-stores). Then send its reference name instead of the secret:

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

The gateway reads the store for each request. If the store does not answer, the gateway does not use an old value. It skips the routes of this key for 30 seconds, and tries another route if the alias has one.

### Rotate a provider key {#rotate}

1. Create a new key at the provider.
2. Save it with the same name and the same provider. In the console, select **Rotate** in the row of the key. The restrictions stay, and new requests use the new secret immediately.
3. Revoke the old key at the provider.

### Revoke a provider key {#revoke}

In the console, select **Revoke**. With the CLI:

```bash
printf '%s\n' '{"Name":"service"}' |
  delino-gateway rpc credential.revoke --input -
```

**Warning:** This command also removes every route that uses the key. An alias that has no other route is deleted. If you save a key with the same name later, you must bind the routes again.

## Sync the model catalog {#models}

The catalog of a workspace holds the context size, the prices, the features and the retirement date of models. The gateway uses these values for a route that does not specify them.

To read the model list of a provider, open **Models** and select **Sync models**, or use the CLI:

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- The sync reads `<BaseURL>/v1/models` with a bearer token, and expects a list in the OpenAI format. It does not work with the native model lists of Anthropic and Gemini.
- Most providers return only model IDs. OpenRouter also returns prices, context sizes and features. For the other providers, add these values to the model or to the route.
- If a sync fails, the gateway marks all models of that provider as stale, and refuses routes to them with the reason `stale_model`. Correct the problem, and sync again. Models that are not in the catalog are not affected.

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

You can also set `CachedUSD`, `CacheWriteUSD` and [`Tiers`](/guide/gateway/routing#price-tiers). A value that you set stays when a later sync reports another value. To return to the value of the provider, name the field in `Clear`:

```bash
printf '%s\n' '{"Provider":"openai","ID":"<upstream-model>","Clear":["InputUSD"]}' |
  delino-gateway rpc model.set --input -
```

`model.list` shows the source of each value in `Fields`, and the provider values that your values replace in `Hidden`. This behavior needs a version after 0.2.1.

### Model retirement {#retirement}

A model can have a retirement date and a replacement. From that date, the gateway refuses the model with the reason `retired_model`.

Open the **Upcoming retirements** tab, or use `model.retirements` with `{"Days":90}`. The result shows the aliases that use each model, the keys that can call it, and the requests of the last 30 days. An [alert rule](/guide/gateway/monitoring#alerts) can send a webhook before the date.

## Use a mock provider {#mock}

A mock provider returns scripted responses. Use it for tests, for demonstrations and to examine the fallback behavior.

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

Each request uses the next step. After the last step, the provider repeats it. When you save the provider again, it starts from the first step.

| Step field    | Meaning                                                                               |
| ------------- | ------------------------------------------------------------------------------------- |
| `Status`      | HTTP status from 200 to 599. The default is 200.                                      |
| `Body`        | Response body.                                                                        |
| `ContentType` | The default is `application/json`.                                                    |
| `Chunks`      | List of raw server-sent events, for a stream. Each chunk must end with an empty line. |
| `Delay`       | Time before the response, in nanoseconds.                                             |
| `Ambiguous`   | Simulates a connection that breaks after the request. The outcome is `uncertain`.     |

One alias cannot have mock routes and real routes at the same time.

## Delete a provider

A provider that has a route or a provider key cannot be deleted. Delete its aliases or routes, revoke its keys, and then delete it in **Providers**, or with `provider.delete` and `{"Name":"<provider>"}`.

## Next steps

- [Aliases and routing](/guide/gateway/routing) makes the provider available to applications.
