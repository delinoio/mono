# Workspace configuration

All of a workspace's providers, aliases and policies form one configuration document. You can export it as YAML, review a change before you apply it, and go back to an earlier revision. Some settings exist only in this document.

The document contains no secrets. Provider keys and virtual keys are not part of it.

## Change the configuration in the console

1. Open **Configuration**. The **Declarative workspace YAML** card shows the current document. Select **Copy YAML**, and edit the text in your editor.
2. Select **Preview YAML**, paste the text and select **Preview YAML** again. The gateway checks the document and lists the changed paths.
3. Review every path, and then select **Apply revision**.

To apply or roll back a revision, you need the `manage` and `manage_keys` permissions.

**Warning:** The YAML replaces the entire configuration. Any provider or alias that is not in the text is deleted.

## Change the configuration with the CLI

You need `jq`. JSON is valid YAML, so you can edit the output of `config.get` directly.

1. Save the current configuration, and edit the file:

   ```bash
   delino-gateway rpc config.get --json | jq . > workspace.yaml
   ```

2. Preview the change:

   ```bash
   preview="$(jq -Rs '{YAML: .}' < workspace.yaml |
     delino-gateway rpc config.preview --input - --json)"
   printf '%s\n' "$preview" | jq '.Changes'
   ```

3. Apply the same file with the confirmation from the preview:

   ```bash
   confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
   jq -Rs --arg confirm "$confirmation" '{YAML: ., Confirmation: $confirm}' < workspace.yaml |
     delino-gateway rpc config.apply --input -
   ```

If the file or the live configuration changed after the preview, the gateway refuses the confirmation with the code `failed_precondition`. Create a new preview.

## Example

This document has one mock provider, one alias, a daily budget of USD 10 and a queue:

```yaml
Providers:
  demo:
    Name: demo
    Mock: true
Aliases:
  coding:
    Name: coding
    Routes:
      - Provider: demo
        Model: demo-v1
        Context: 8192
        Free: true
DefaultAlias: coding
Policy:
  Limits:
    RPM: 60
    Concurrency: 4
    Windows:
      - Period: daily
        Amount: 10000000
        Reset: "00:00"
        TimeZone: UTC
        Action: block
        Thresholds: [80, 100]
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
```

These rules apply to the document:

- It is one YAML mapping of up to 1 MiB, without anchors, aliases, custom tags or duplicate names.
- A provider's or alias's `Name` must match its key.
- Unknown fields and fields with secret-like names, such as `api_key`, are refused.
- You cannot remove a provider that has a provider key, or change its `BaseURL`. Revoke the key first.

## Workspace settings {#settings}

| Setting                        | Default  | Meaning                                                                                                                                                                |
| ------------------------------ | -------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Providers`                    | None     | [Providers](/guide/gateway/providers#fields) by name.                                                                                                                  |
| `Aliases`                      | None     | [Aliases](/guide/gateway/routing#route-fields) by name.                                                                                                                |
| `Pools`                        | None     | [Pools of your own accounts](/guide/gateway/account-pools#pool) by name. You cannot add or change another person's pool.                                               |
| `DefaultAlias`                 | None     | Alias for requests [without a model](/guide/gateway/inference-api#model).                                                                                              |
| `Policy`                       | None     | Workspace [policy](/guide/gateway/policies).                                                                                                                           |
| `Keys`, `Customers`            | None     | Policies by virtual key ID and by customer ID.                                                                                                                         |
| `Queue`                        | Off      | [Queue](/guide/gateway/policies#queue) for requests above the concurrency limit.                                                                                       |
| `Health.Failures`              | 3        | Consecutive failures that make a model [unhealthy](/guide/gateway/routing#health).                                                                                     |
| `Health.Recoveries`            | 1        | Consecutive successes that make it healthy again.                                                                                                                      |
| `Health.ProbeInterval`         | 0 (off)  | Time between probes, in nanoseconds.                                                                                                                                   |
| `Health.KeyCooldown`           | 1 minute | Base time of a [blocked provider key](/guide/gateway/routing#blocked-keys) and of the cooldown of an [unhealthy model](/guide/gateway/routing#health), in nanoseconds. |
| `TimeoutSeconds`               | 120      | Time limit for a request, including all its attempts. Each route also has [its own limit](/guide/gateway/inference-api#limits).                                        |
| `FirstSeconds`                 | 0 (off)  | Maximum time to an attempt's first output.                                                                                                                             |
| `IdleSeconds`                  | 0 (off)  | Maximum time between two outputs of a stream.                                                                                                                          |
| `StoreResults`, `CacheSeconds` | Off      | [Result cache](#cache).                                                                                                                                                |
| `ResourceSeconds`              | 0 (off)  | How long you can access [files, batches, videos and stored responses](/guide/gateway/inference-api#resources).                                                         |
| `ShadowAlias`, `ShadowPercent` | Off      | [Shadow traffic](#shadow).                                                                                                                                             |
| `AllowUnknownPrice`            | `false`  | Allows routes without a price. Budgets cannot count these requests until you [settle them](/guide/gateway/usage#settle).                                               |

The console and the CLI have no other way to set `DefaultAlias`, `Queue`, `Health`, the time limits, the cache and shadow traffic. Set them in this document.

## History and rollback {#rollback}

`config.apply` and rollbacks each add a revision. Changes made with the console forms or with actions such as `alias.set` do not. If you need a complete history, make all changes in the document.

In the console, open the **Revisions & Rollback** tab, select **Preview rollback** in a revision's row, review the changes, and select **Roll back configuration**. With the CLI:

```bash
delino-gateway rpc config.history --json | jq '.[] | {Version, AppliedAt}'
preview="$(printf '%s\n' '{"Version":1}' |
  delino-gateway rpc config.rollback --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'
printf '%s\n' "$preview" | jq '{Version: 1, Confirmation}' |
  delino-gateway rpc config.rollback --input -
```

A rollback adds a new revision with the old content. It fails if the old content no longer fits, for example because a provider key that it needs has been revoked.

## Import from LiteLLM {#litellm}

The gateway can read the model list from a LiteLLM configuration and propose routes. It does not change anything.

1. Make a copy of the LiteLLM file and remove the secrets.
2. In **Configuration**, open the **Import & Backups** tab and select **Inspect LiteLLM import**. With the CLI:

   ```bash
   jq -Rs '{YAML: .}' < config.yaml |
     delino-gateway rpc config.import --input - --json
   ```

3. Review `Routes` and `Warnings`. The import reads `model_name`, `model`, `api_base`, `custom_llm_provider` and `fallbacks`. It reports the other settings but does not convert them.
4. Add the providers, the provider keys and the prices. Then bind the aliases.

## Result cache {#cache}

The cache can answer an identical request without calling the provider. It is off by default because it stores responses. The stored data is encrypted with the installation key.

1. Set `StoreResults: true` and a positive `CacheSeconds` in the workspace configuration.
2. Set a `Version` on each route that can use the cache.

A response is stored only if both of these conditions are true:

- The operation is `/v1/chat/completions` or `/v1/embeddings`, without streaming.
- The request succeeded, and it is not a shadow request.

A cache hit requires the same body, the same virtual key, the same customer, run and labels, the same route and an unchanged configuration. The response has the `X-Delino-Gateway-Cache: hit` header. A hit costs nothing but counts as a request toward the limits.

Every configuration change clears the cache. To clear it manually, select **Clear cache** in **Policies**, or use `cache.invalidate`.

## Shadow traffic {#shadow}

Shadow traffic sends a copy of some requests to a second alias so that you can compare models on real inputs. The application gets only the first alias's response.

```yaml
ShadowAlias: candidate
ShadowPercent: 5
```

**Warning:** Shadow requests are real requests. The provider charges for them, and they count toward the limits of the virtual key and the workspace. The second provider sees your users' inputs.

The gateway copies only text chats to `/v1/chat/completions` without tools, images, web search or stored responses. Both aliases must be real, or both must be mock.

To compare the results, open **Requests**, and then **Shadow comparison**, or use `shadow.compare` with optional `From` and `To` times. The result contains the number of requests, the success rate, the mean duration, the tokens and the cost of both groups. It does not judge the quality of the answers, and the shadow answers are not stored.

## Next steps

- [Backup and upgrade](/guide/gateway/backup-upgrade) explains how to save the configuration together with the usage.
