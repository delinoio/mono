# Policies and budgets

A policy restricts requests. It can apply to the workspace, to one virtual key or to one customer. Every applicable policy must allow a request.

To change a policy, you need the `manage` permission in the workspace.

## Which policies apply

For each request, the gateway checks these scopes:

1. The workspace policy.
2. The customer policy, if the request names a customer.
3. The policy and the caps of the virtual key.
4. The caps of the ephemeral key and the agent run, if the request uses them.
5. The limits of the provider and the provider key that the route uses.

Access lists intersect, so a provider must be in every list that exists. Each scope has its own counters, and each limit applies separately. No policy can grant more access than another policy allows.

## Inspect the effective policy

In the console, open **Policies**. Select **Workspace default** or **Virtual key effective**, or use **Look up by ID** to enter an optional virtual key ID or customer ID (leaving both blank inspects the workspace policy). The page shows the limits, the access rules, the content and tool rules, and the inherited layers.

With the CLI:

```bash
printf '%s\n' '{"Key":"<virtual-key-id>"}' |
  delino-gateway rpc policy.get --input - --json
```

`Inherited` lists the outer layers, `Direct` is the key's policy, and `Effective` is the intersection of the access rules.

## Replace a policy

**Warning:** `policy.set` replaces the entire policy. A field that you omit is unrestricted afterward. Read the current policy first.

In the console, select **Replace policy**. You can target the workspace policy by leaving both ID fields blank, or enter either an optional virtual key ID or a customer ID (not both). The form starts with the current values of the selected policy and saves only your changes, so the other settings stay as they are. If you clear a field, you remove that limit or restriction.

- The **Guided** form has the budget, the request rate, the concurrency, the request and token caps, and the allowed models and providers. For budget windows, token limits per minute, network rules and other settings, use **Advanced JSON**.
- The **Content and tool rules (JSON)** field is always empty. Leave it empty to keep the stored rules, or enter `{}` to remove them.

To save, select **Replace the selected policy**, and then select **Replace policy**. In version 0.6.4 and earlier, the form does not read the current policy, and it resets the settings that it does not show.

With the CLI, specify the scope with `Key` or `Customer`. Without either, you replace the workspace policy.

```bash
printf '%s\n' '{
  "Key": "<virtual-key-id>",
  "Limits": {
    "RPM": 60,
    "Concurrency": 5,
    "Windows": [
      {
        "Period": "daily",
        "Amount": 10000000,
        "Reset": "00:00",
        "TimeZone": "UTC",
        "Action": "block",
        "Thresholds": [80, 100]
      }
    ]
  }
}' | delino-gateway rpc policy.set --input -
```

## Limits {#limits}

Zero or an omitted field means no limit.

| Field         | Limit                                                                | Code for refused requests                       |
| ------------- | -------------------------------------------------------------------- | ----------------------------------------------- |
| `RPM`         | Requests in the last 60 seconds.                                     | 429 `rate_limit`                                |
| `TPM`         | Tokens in the last 60 seconds, with an estimate for active requests. | 429 `rate_limit`                                |
| `Concurrency` | Active requests. A stream counts until it ends.                      | 429 `capacity`, or the request [waits](#queue)  |
| `Requests`    | Requests over the lifetime of the scope.                             | 402 `budget_exhausted`                          |
| `Tokens`      | Tokens over the lifetime of the scope.                               | 402 `budget_exhausted`                          |
| `Budget`      | Cost in micro-USD over the lifetime of the scope.                    | 402 `budget_exhausted`                          |
| `Windows`     | [Budgets](#budgets) for a calendar period.                           | 402 `budget_exhausted` if the action is `block` |

Amounts are in micro-USD: USD 1 is 1000000. The lifetime counters never reset. To allow more, increase the value.

## Calendar budgets {#budgets}

A window is a budget that restarts each period. A scope can have one window for each `Period`.

| Field        | Value                                                                                         |
| ------------ | --------------------------------------------------------------------------------------------- |
| `Period`     | `daily`, `weekly` or `monthly`. A week starts on Monday, and a month on day 1.                |
| `Amount`     | Budget in micro-USD. Here, zero is a budget of zero, not an unlimited budget.                 |
| `Reset`      | Start time of the period, as `HH:MM` in 24-hour format.                                       |
| `TimeZone`   | IANA time zone, such as `UTC` or `Asia/Seoul`.                                                |
| `Action`     | `block` refuses requests. `warn` allows them and only records alerts.                         |
| `Thresholds` | Percentages from 1 to 100. An alert is recorded when the settled cost reaches the percentage. |

### How a budget is checked

Before it sends a request, the gateway estimates the cost and reserves that amount. It refuses the request if the used, reserved and estimated costs together exceed the budget. After the response, it replaces the reservation with the actual cost.

- The estimate counts the input at 4 bytes per token and up to 256 output tokens. An actual response can cost more, so the total can exceed the budget by the cost of the active requests. After that, new requests are refused.
- A request with an uncertain outcome keeps its reservation until you [settle it](/guide/gateway/usage#settle).
- Mock requests cost nothing, but they count as requests.

To see the alerts, open **Health**, and then **Budget alerts**, or use `budget.alerts`. The kinds are `threshold`, `overage` and `unknown_price`. For a notification, add an [alert rule](/guide/gateway/monitoring#alerts).

## Access rules {#access}

`Access` restricts the routes that a request can use. If no route remains, the request gets status 422 with the code `no_eligible_route`.

| Field              | Meaning                                                                             |
| ------------------ | ----------------------------------------------------------------------------------- |
| `Providers`        | Allowed provider names.                                                             |
| `Models`           | Allowed model IDs at the provider, not alias names.                                 |
| `Regions`          | Allowed values for a route's `Region`.                                              |
| `MaxRetentionDays` | Highest allowed `RetentionDays` for a route. A route without this value is refused. |
| `LocalOnly`        | Allows only providers that are marked as local, and mock providers.                 |
| `CIDRs`            | Allowed client networks, for example `["10.0.0.0/8"]`.                              |

An omitted list adds no restriction. An empty list allows nothing.

`CIDRs` compares the address of the direct connection. The gateway does not read `X-Forwarded-For`. Behind a reverse proxy, every request has the proxy's address, so filter client networks at the proxy.

```bash
printf '%s\n' '{
  "Access": {"Providers": ["openai"], "MaxRetentionDays": 30},
  "Limits": {"RPM": 600}
}' | delino-gateway rpc policy.set --input -
```

## Content and tool rules {#guard}

`Guard` inspects requests and responses.

```json
{
  "Guard": {
    "Rules": [
      { "ID": "email", "Pattern": "[A-Za-z0-9._-]+@[A-Za-z0-9.-]+", "Action": "mask" },
      { "ID": "project-name", "Pattern": "(?i)project aurora", "Action": "block" }
    ],
    "DenyNames": ["delete_file"]
  }
}
```

- `Pattern` is a regular expression in Go syntax, up to 4096 bytes. It must not match empty text. One policy can have up to 128 rules.
- `mask` replaces each match with `[REDACTED]`. `block` refuses the request with status 403.
- `AllowNames` and `DenyNames` match a tool's name, and `AllowTypes` and `DenyTypes` match its type, such as `function`. Matching is case-sensitive. An empty allowlist denies all tools.
- In versions later than 0.7.4, the versions and spellings of a provider's built-in tool count as one tool. For example, `web_search` in a list also matches Anthropic's `web_search_20250305` and OpenAI's `web_search_preview`.
- The rules check the text of every JSON field. A match in a field such as `model`, `name` or an ID blocks the request even for a `mask` rule.

These limits apply to a policy with content or tool rules:

- The gateway refuses multipart uploads, speech generation, file and video downloads, and Realtime connections because it cannot inspect them.
- The gateway holds parts of a stream until it can check them, so the first text can arrive later.
- If a rule blocks a response, the provider already did the work. The request becomes `uncertain`, and you must [settle its cost](/guide/gateway/usage#settle).
- With content rules, in versions later than 0.6.4, a request for audio output gets status 403, and the gateway blocks a response that contains audio, because it cannot inspect audio. A policy with only tool rules keeps audio output.
- In versions later than 0.6.4, if a `mask` rule matches JSON tool arguments that have duplicate keys or more than 128 nesting levels, the gateway blocks the call instead of masking it.

The gateway never runs a tool. The program that runs the tool must do its own authorization check. The request log records the rule ID and the result but not the matching text.

## Wait for capacity {#queue}

By default, a request above the `Concurrency` limit gets status 429 immediately. With a queue, it waits for a free slot. The queue applies only to concurrency, not to rate limits or budgets.

Set the queue in the [workspace configuration](/guide/gateway/configuration):

```yaml
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
  Priorities:
    interactive: 10
    batch: 0
```

- `Depth` is the maximum number of waiting requests in the workspace. The next request gets 429 `queue_full`.
- After `MaxWaitSeconds`, a waiting request gets 429 `queue_expired`.
- A request selects a priority class with the `X-Delino-Gateway-Priority` header. The virtual key's policy must allow the class in `Priorities`, for example `{"Key":"<virtual-key-id>","Priorities":["interactive"]}`. If it does not, the request gets status 403.
- Higher numbers run first. Without the header, the priority is 0.

## Limits for your customers {#customers}

If one application serves many customers, it can name the customer in the `X-Delino-Gateway-Customer` header. The usage is then recorded with the customer ID, and a customer policy applies.

1. Allow the application's virtual key to name customers. This field belongs to the key policy:

   ```bash
   printf '%s\n' '{"Key":"<virtual-key-id>","TrustedCustomer":true}' |
     delino-gateway rpc policy.set --input -
   ```

2. Set a customer's limits:

   ```bash
   printf '%s\n' '{"Customer":"acme","Limits":{"Budget":5000000}}' |
     delino-gateway rpc policy.set --input -
   ```

A key without `TrustedCustomer` gets status 403 if it sends the header. The gateway does not check whether the customer exists. A customer without a policy has no limits of its own.

## Next steps

- [Requests and monitoring](/guide/gateway/monitoring) explains how to send budget alerts.
- [Troubleshooting](/guide/gateway/troubleshooting) explains why requests are refused.
