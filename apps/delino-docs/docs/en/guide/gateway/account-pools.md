# Pools of your own accounts

A pool combines several provider accounts that belong to you, such as two subscriptions, behind one alias. If one account reaches a limit, the gateway continues with another account in the pool.

The `account` commands and the **Accounts** page require version 0.6.0 or later. The account and pool actions require version 0.5.0 or later. All of these features work in your own installation and in [Gateway Cloud](/guide/gateway/cloud). For Gateway Cloud, add `--cloud` to the `account` commands, and use `cloud rpc` instead of `rpc`.

## Rules for an account {#rules}

An account in a pool must be your own. When you connect it, you state that both of the following are true:

- The account belongs to you.
- The provider's terms permit you to use the account through a gateway.

The gateway records who made this statement and when. It cannot verify the statement, so read the terms first. The provider can change its rules, or suspend an account that does not follow them.

- Only your own virtual keys, and the virtual keys of service accounts that you created, can use the account. Nobody else can use it, not even an admin or the installation owner. They can see its status and remove it.
- The gateway uses only the provider's documented APIs, with an API key that you create for this purpose. It never uses the stored login of another tool.

### Subscriptions with a preset {#subscriptions}

| Service                     | API formats               | Provider's rules                                                                                                                   |
| --------------------------- | ------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| `opencode-go`               | Chat, Responses, Messages | For the usual requests of coding agents. The gateway sends the session ID and your client's `User-Agent`, as OpenCode Go requires. |
| `minimax-m-plan`            | Chat, Responses, Messages | For individual, interactive use in tools that support the OpenAI or Anthropic format. Do not share the key.                        |
| `kimi-code`, `kimi-code-cn` | Chat, Responses, Messages | Only for interactive use. Do not change your client's `User-Agent`, and do not give other people access.                           |
| `synthetic`                 | Chat, Messages            | Do not share the account.                                                                                                          |
| `stepfun-step-plan`         | Chat, Messages            | For coding tools and agents.                                                                                                       |
| `ollama-cloud`              | Chat, Responses, Messages | Do not create several accounts to avoid a limit.                                                                                   |

There are no presets for Z.AI's GLM Coding Plan or for Alibaba Cloud's Coding Plan and Token Plan. These providers permit the plans only in the tools that they list, or do not permit custom applications.

A pool can also contain an account that is billed per token, such as `openai` or `openrouter`. By default, the gateway uses such an account only when no subscription can answer.

## Connect an account {#connect}

`account connect` itself needs only the `manage_keys` permission. The search in step 1, the free check, the status and the other `account` commands also need `view`. The alias needs `manage`, and the virtual key needs `manage` and `use`. [Save a login](/guide/gateway/cli#saved-login) first.

1. Find the service, and read the provider's policy at the address in `Policy`:

   ```bash
   printf '%s\n' '{"Query":"opencode"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.KeyURL) | {ID, Kind, KeyURL, Policy: .References.Policy}'
   ```

2. Connect the account. The command asks for your statement, opens the page where you create the key and reads the key without displaying it:

   ```bash
   delino-gateway account connect opencode-go --name go-1 --pool plans --open
   ```

   The command adds the missing providers, saves the key once for all of the service's API formats and adds the account to the pool. If a step fails, nothing changes. The command then waits up to 30 seconds for a free check of the key.

3. Repeat step 2 with a different `--name` for each account.
4. Bind an alias to the pool. When you connect another account later, the alias uses it without any changes.

   ```bash
   printf '%s\n' '{"Name":"coding","Routes":[{"Pool":"plans","Model":"glm-5.3"}]}' |
     delino-gateway rpc alias.set --input -
   ```

5. [Connect a coding agent](/guide/gateway/applications#coding-agents) to the alias, or [issue a virtual key](/guide/gateway/virtual-keys). Issue the key yourself: a key that another person issued for you cannot use your accounts.

In the console, open **Accounts**, and select **+ Connect account**. The form offers only the subscriptions. For other services, use the CLI. To bind an alias to the pool, select **Account pool** in **Route to** of the [alias form](/guide/gateway/routing#bind).

### Check results {#result}

| Result       | Meaning                                                                                                                                                                                            |
| ------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `connected`  | The provider accepted the key.                                                                                                                                                                     |
| `unverified` | The key is saved, but it is not yet confirmed that the provider accepts it. Look at `account status` later. Without the `view` permission, the command cannot check the key and shows this result. |
| `rejected`   | The key is saved, but the provider refused it. [Replace the key](#manage).                                                                                                                         |
| `failed`     | The gateway saved nothing. The output shows the reason.                                                                                                                                            |

`--test` sends one short real request with the account. This can cost money and requires the `view`, `manage` and `use` permissions. Select the model with `--test-model`. If the provider refuses the key, the result is `rejected`, and the next step is `reconnect`.

The output also lists the next steps. `add_models` means that the gateway does not know any of the account's models. If the provider allows `/v1/models`, this step offers `model.sync`. For other providers, use [`model.set`](/guide/gateway/providers#models) to add each model with its price.

### Ways to provide the key {#key-input}

The command never accepts the key as an argument, never prints it and never writes it to a file. Without an option, it uses the first available method in this table:

| Method                        | Behavior                                                                                                                                                                                                                                                         |
| ----------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_PROVIDER_KEY` | Reads the key from the environment variable.                                                                                                                                                                                                                     |
| Terminal, or `--open`         | Shows the page where you create the key and reads the key without displaying it. `--open` also opens the page.                                                                                                                                                   |
| `--stdin`                     | Reads one key from a pipe, for example from a secret manager.                                                                                                                                                                                                    |
| `--oauth`                     | Only for `openrouter`: you approve a new key at OpenRouter instead of copying one.                                                                                                                                                                               |
| `--local-form`                | Opens a page on `127.0.0.1` where you paste the key. The page has a random address, accepts one submission and closes after 10 minutes. An AI agent cannot see the key there. On Linux, in versions later than 0.7.4, only your user and root can open the page. |

In a terminal or on the page, you confirm the account statement. With the other methods, add `--own-account`. `--no-browser` prints an address instead of opening it.

For OpenRouter, you can suggest a spending limit and an expiration date for the new key:

```bash
delino-gateway account connect openrouter --name router --pool plans --oauth \
  --key-limit 20 --key-expiration 30-days
```

`--key-limit` and `--key-expiration` set values only for the OpenRouter sign-in. In versions later than 0.7.3, the command refuses them if the key comes from another method, and saves nothing.

On a remote computer, add `--no-callback`, and enter the code that OpenRouter shows.

### Connect several accounts {#batch}

`--batch` reads up to 64 accounts of one service from standard input. It checks all lines first and then connects each account separately.

```sh
delino-gateway account connect opencode-go --pool plans --batch --own-account < <accounts-file>
```

Each line is `<name>=<key>` or a JSON object:

```text
go-1=<provider-key>
{"Name":"go-2","Secret":"<provider-key>","Tier":1,"Plan":{"Name":"Go"}}
```

Create the file in a protected location and delete it afterward.

In versions later than 0.7.3, if you interrupt the command, it makes no more calls and lists each remaining account as `failed` with the code `not_attempted`.

## Change a pool {#pool}

In the console, open **Accounts**, and select **Edit pool**. With the CLI, `pool.set` replaces the whole pool:

```bash
printf '%s\n' '{
  "Name": "plans",
  "Strategy": "reset_soonest",
  "Members": [{"Key": "go-1"}, {"Key": "go-2"}, {"Key": "router", "Tier": 1}],
  "Models": {"glm": ["glm-5.3", "hf:zai-org/GLM-5.3"]}
}' | delino-gateway rpc pool.set --input -
```

- **Tier:** The gateway uses an account in a higher tier only when no account in a lower tier can answer. A session returns when a lower tier is available again. The default is 0 for a subscription and 1 for an account that is billed per token.
- **Models:** Providers can use different names for the same model. `Models` maps a name for your routes to the providers' names. An account uses the first name that its provider offers.
- **Limits:** A pool can have 64 accounts and 256 names in `Models`. A tier is a number from 0 to 100.

`Strategy` selects the account in a tier for a new session:

| Strategy                  | Console label           | Account used first                                                                                                                   |
| ------------------------- | ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `reset_soonest` (default) | **Reset soonest first** | The account whose [usage window](#usage) resets first and still has allowance. An account with a used-up window is last in its tier. |
| `balanced`                | **Balanced**            | The least recently used account.                                                                                                     |
| `ordered`                 | **Listed order**        | The first account in the list.                                                                                                       |

To change the listed order in the console, select **Listed order** in **Edit pool**, and then use **Move up** and **Move down**. This requires version 0.10.1 or later. With the CLI, the order of `Members` is the listed order.

An existing [session](/guide/gateway/routing#sessions) stays on its account as long as the account can answer. [Fallback](/guide/gateway/routing#fallback) and [blocked keys](/guide/gateway/routing#blocked-keys) work as for other routes. All of an account's API formats share its quota and its block.

An account can have several providers, one for each base URL of the service. The gateway uses the first healthy provider that has the model and that the virtual key and the limits allow. If this provider fails, the account's next provider can answer the request.

A route with `Pool` can also have `Model`, `Priority`, `TimeoutSeconds`, `Context`, `Features` and prices. It cannot have `Provider`, `Key`, `Weight`, `KeyPriority`, `Region`, `Version` or `RetentionDays`. An alias with `LocalOnly` cannot use a pool.

One alias can contain pools that belong to several people. Each person reaches only their own pool. Only the owner can create or change a pool, but an admin can delete it. When you [restore a backup](/guide/gateway/backup-upgrade#restore), other people's pools stay as they are now.

## See the plan and usage {#usage}

```bash
delino-gateway account list
delino-gateway account status go-1
```

In the console, **Accounts** shows the same data: the available accounts, the next reset, the usage of each window and the comparison with the fee.

| Status              | Meaning                                                                                                           |
| ------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `active`            | The account can answer requests.                                                                                  |
| `waiting_for_reset` | A provider limit ends at the time in `Until`.                                                                     |
| `exhausted`         | No allowance is left, and the provider gave no reset time. The gateway tries again at `Until`.                    |
| `reconnect_needed`  | The provider refused the key, the key expired, or you must confirm the account again. [Replace the key](#manage). |
| `unknown`           | The account has not been used yet, and there is no report from the provider.                                      |

### Official and estimated windows {#windows}

A usage window is a plan's limit for 5 hours, a day, a week or a month.

- **Official:** For OpenCode Go and MiniMax M Plan, the gateway reads the provider's documented usage API with your key. It checks every 5 minutes while you use the account and every 30 minutes otherwise. If the report shows that no allowance is left, the gateway does not use the account until the reset.
- **Estimated:** For the other plans, the gateway adds up your usage at list prices since the start of the window and compares the total with `LimitUSD`. It cannot see your usage in other tools. An estimate never blocks an account. It only changes the order in the pool and can trigger an alert. Without `LimitUSD`, the used share is unknown.

### Describe the plan {#plan}

The gateway needs the plan and a renewal date to compare the fee with your usage. Add `--plan Go --renews 2027-01-15` to `account connect`, or change the plan later. This call does not need a key:

```bash
printf '%s\n' '{
  "Name": "go-1",
  "Provider": "opencode-go",
  "Plan": {"Name": "Go", "CycleStart": "2027-01-15T00:00:00Z"}
}' | delino-gateway rpc credential.set --input -
```

- `catalog.search` shows the known plans of a service in `Plans`, with the fee and the windows. For another plan, use `--fee` and, for a billing cycle of more than one month, `--cycle-months`.
- With `credential.set`, you can also enter `Windows`. Each window has a `Kind` (`five_hour`, `daily`, `weekly` or `monthly`), an `Anchor` (`first_use`, `rolling`, `calendar` or `cycle`) and an optional `LimitUSD`.
- `--key-expires` saves the provider key's expiration date for an alert.

The value at list prices is not a charge from the provider. A plan without a list price, for example Kimi Code, shows no value until you set the prices with `model.set`.

### Read the data with a program {#data}

`account.usage` returns the same data as JSON. For another person's account, `Details` is `null`. For another person's pool, `DepletedAt` is `null`, and in versions later than 0.7.4, `NextReset` is `null` too.

```bash
delino-gateway rpc account.usage --json
```

| Field                  | Meaning                                                                                                                                                                                                                                                                    |
| ---------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Details.ListValueUSD` | Value of your usage at list prices since `Details.Since`. It does not include charges that the provider reports. It is `null` if none of the requests had a list price.                                                                                                    |
| `Details.Ratio`        | `ListValueUSD` divided by the fee.                                                                                                                                                                                                                                         |
| `Details.ModelListAt`  | Last time a provider listed its models for the current key. It is `null` if there has been no list for this key yet.                                                                                                                                                       |
| `DepletedAt` of a pool | Time when no account will have any allowance left if you continue at the same rate. It is `null` if a usage window resets or a blocked account recovers before this time, or if data is missing. A time in the past means that the allowance has probably already run out. |

## Get an alert {#alerts}

These rules record an alert when half of a pool cannot answer, when the allowance will run out within 24 hours, 7 days before a key expires, and 3 days before a renewal:

```bash
printf '%s\n' '{"Rules": [
  {"Name": "pool half down", "Kind": "pool", "Threshold": 50},
  {"Name": "pool runs out", "Kind": "pool", "Metric": "depletion", "Threshold": 24},
  {"Name": "keys", "Kind": "credential", "Threshold": 7},
  {"Name": "renewals", "Kind": "renewal", "Threshold": 3}
]}' | delino-gateway rpc monitor.configure --input -
```

`monitor.configure` replaces all rules and all public status entries. Read them first with `monitor.get`, and include your existing `Rules` and `Publish` entries in the input. Read the alerts with `monitor.get`, or add a [webhook](/guide/gateway/monitoring#alerts). A rule of the `credential` kind also records an alert when an account needs a new key.

## Replace a key or remove an account {#manage}

```bash
delino-gateway account reconnect go-1
delino-gateway account remove go-1
```

- `reconnect` replaces the key, ends the block and keeps the pool and the plan. It supports the same [ways to provide the key](#key-input), except `--batch`. In the console, select **Reconnect**.
- `remove` deletes the key from the gateway and the account from its pools. The key stays valid at the provider, so delete it there too.
- After a password recovery, the gateway asks you to confirm each account again. Use `reconnect` with `--own-account`.

## Next steps

- [Connect a coding agent](/guide/gateway/applications#coding-agents) uses the alias in Claude Code, Codex or OpenCode.
- [Operate with an AI agent](/guide/gateway/ai-agents) lets an agent connect accounts without seeing the keys.
- [Troubleshooting](/guide/gateway/troubleshooting#denied) explains why an account or a pool did not answer a request.
