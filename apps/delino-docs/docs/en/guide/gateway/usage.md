# Usage and costs

The gateway records the tokens and the cost of each real request. It uses these records for budgets, reports and comparisons with your providers' invoices. Mock requests are not recorded.

Amounts are in micro-USD: USD 1 is 1000000. The gateway calculates and compares costs. It does not pay the provider and does not invoice you.

## See the cost

In the console, open **Usage**. The **Breakdown** tab shows the total cost, the tokens and the requests for a period, and the share of each group. The **Usage records** tab shows one line for each request. Times are in your local time zone.

In **Breakdown**, a group whose requests all have the `unknown` basis shows **Unpriced** instead of `$0.00`. A group that mixes unpriced and priced requests, and **Total spend** when any request is unpriced, are marked partial. In **Requests**, the request trace shows **Unsettled** instead of a cost until the request is settled.

With the CLI, `usage.get` returns totals and `usage.list` returns the records:

```bash
printf '%s\n' '{
  "From": "2027-01-01T00:00:00Z",
  "To": "2027-02-01T00:00:00Z",
  "GroupBy": "model"
}' | delino-gateway rpc usage.get --input - --json |
  jq '.Groups | map_values({Requests, Tokens, MicroUSD, Unpriced})'
```

`From` is inclusive, and `To` is exclusive. You need the `view` permission.

### Group and filter {#group}

`GroupBy` accepts `workspace`, `user`, `team`, `customer`, `key`, `providerkey`, `model`, `alias`, `provider`, `account`, `run` and `tag:<name>`. For example, `tag:project` groups by the `project` label of the [`X-Delino-Gateway-Tags` header](/guide/gateway/applications#labels). Records without a value are in the group with the empty name. The console shows them as **Not recorded**.

These filters work with both actions: `Provider`, `Account`, `ProviderKey`, `Key`, `Customer`, `Model`, `Alias`, `Run`, `Team`, `User` and `Tags`. `Tags` is an object, and a record must match all of its values.

## How the cost is calculated {#basis}

The gateway uses the price that was valid when the request ran. A later price change does not change old records. The `Basis` of a record tells you the source of the amount:

| Basis       | Meaning                                                                                                                          |
| ----------- | -------------------------------------------------------------------------------------------------------------------------------- |
| `measured`  | Token counts from the provider, multiplied by the route's price.                                                                 |
| `provider`  | The provider reported the cost, as OpenRouter does, or a person settled the request.                                             |
| `estimated` | The provider reported no token counts for a response that is not a stream. The gateway used its own estimate before the request. |
| `free`      | The route is free.                                                                                                               |
| `unknown`   | The price or a quantity is missing. `Unpriced` counts these requests, and their cost is not in the total.                        |

The estimate uses the route’s `BytesPerToken` for input (4 bytes per token by default). For output, it takes the smaller of the route’s `ExpectedOutput` (256 tokens by default) and the output limit for the operation, which the request can set where supported. The estimate can be much too low for a long answer. OpenAI-compatible streams report token counts only if the request asks for them. Send this field in each streaming chat request:

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

In versions later than 0.6.4, the gateway does not estimate a completed stream that reports no token counts. Unless the route is free, the request stays [unsettled](#settle), and its basis is `unknown` until you settle it. For Gemini `:streamGenerateContent` JSON-array streams, the gateway settles usage from the final cumulative `usageMetadata` summary when the array ends with a finish or block reason and has no error element.

Input and output counts include cached and reasoning tokens. `CacheWrite` counts the tokens that the provider wrote to its cache. If neither the route nor the [model catalog](/guide/gateway/providers#models) has `CachedUSD` or `CacheWriteUSD`, the gateway uses the normal input price for them. [Anthropic cache writes](/guide/gateway/routing#price-tiers) are an exception: they cost more, by their lifetime. Without `ReasoningUSD`, it uses the output price.

For a subscription, the cost is the value of the usage at list prices, not a charge from the provider. [Pools of your own accounts](/guide/gateway/account-pools#usage) shows how to compare it with the fee.

## Settle an uncertain request {#settle}

A request is unsettled if the gateway does not know its final cost. Possible causes are a broken connection, a timeout after the request was sent, a cancelled stream, a blocked response or a gateway process that stopped. For these causes, the status is `uncertain`. In versions later than 0.6.4, a completed stream without token counts on a route that is not free, and a [batch](/guide/gateway/inference-api#resources) whose usage is not recorded yet, are also unsettled, although the request did not fail. In versions later than 0.7.4, a [background response](/guide/gateway/inference-api#resources) on a route that is not free is also unsettled until a retrieval or cancellation reports its usage. An unsettled request keeps its reservation in all budgets.

1. In the console, open **Requests** and select the **Unsettled** filter. With the CLI:

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. Find the request in the provider's usage records. Do not assume that a broken request has no cost.
3. In **Usage**, select **Settle a request**. Enter the request ID and the verified charge in USD. With the CLI, `ChargeUSD` is a decimal string, and `Input` and `Output` are optional token counts:

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

The status changes to `reconciled`. The cost counts toward the budget period in which the request started. Enter `0` only if the provider confirms that it charged nothing.

## Compare with a provider invoice {#statements}

A statement is the amount that a provider charged to one account in one period. The gateway shows the difference between this amount and its own records.

1. To find the account name, open the **Usage records** tab or use `usage.list`. The value has the format `<provider>/<account>`. If the provider key has no `Account`, the second part is the key name.
2. On the **Billing reconciliation** tab, select **Enter statement**. With the CLI:

   ```bash
   printf '%s\n' '{
     "Account": "openai/service",
     "Provider": "openai",
     "From": "2027-01-01T00:00:00Z",
     "To": "2027-02-01T00:00:00Z",
     "Currency": "USD",
     "MicroUSD": 125000000
   }' | delino-gateway rpc billing.set --input - --json |
     jq '{MicroUSD, DeltaMicroUSD, Unpriced}'
   ```

3. To see the comparison again, select **Compare statement** or use `billing.get` with the same account, provider, period and currency.

`DeltaMicroUSD` is the statement minus the gateway's amount. If it is positive, look for requests that did not go through the gateway, unpriced requests and wrong prices. The only currency is `USD`.

### Import OpenAI costs every day {#openai-billing}

The gateway can read the daily costs of an OpenAI project and enter them as statements. The operator sets `OPENAI_BILLING` on every gateway process:

```json
[
  {
    "Workspace": "<workspace-id>",
    "Provider": "openai",
    "Account": "service",
    "Project": "proj_example",
    "TokenEnv": "STORE_OPENAI_ADMIN",
    "Days": 7,
    "IntervalMinutes": 120
  }
]
```

| Field             | Value                                                                                                  |
| ----------------- | ------------------------------------------------------------------------------------------------------ |
| `Provider`        | A provider of the workspace with the base URL `https://api.openai.com`.                                |
| `Account`         | The provider key's `Account`, or the key name.                                                         |
| `Project`         | The OpenAI project ID. Use a project that only this account uses.                                      |
| `TokenEnv`        | Name of the environment variable that contains an OpenAI admin key. The name must start with `STORE_`. |
| `Days`            | Number of complete UTC days to read, from 1 to 31. `USAGE_TTL` must be at least one day longer.        |
| `IntervalMinutes` | Minimum time between two reads of the same day, from 15 to 1440.                                       |

Everyone with the `view` permission in the workspace can see the cost of the entire project.

For one UTC day, `billing.get` also returns `Sync`. `Sync.Failed` is `true` as long as no read has succeeded since the last attempt. The last correct statement is then kept. A later read can replace a statement that you entered for the same day.

## Retention

The gateway keeps usage records for 365 days, and request details for 30 days. Unsettled requests stay until you settle them. Use the [`USAGE_TTL` and `REQUEST_TTL`](/guide/gateway/settings) settings to change these times.

## Next steps

- [Policies and budgets](/guide/gateway/policies) explains how to stop requests at a budget.
- [Requests and monitoring](/guide/gateway/monitoring) explains how to send a notification before a budget runs out.
