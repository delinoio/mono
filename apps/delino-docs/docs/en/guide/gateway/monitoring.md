# Requests and monitoring

The gateway records how it handled each request, the health of each model and all management operations. It can send alerts to your systems. It never stores the text of a request in these records.

## Examine a request

In the console, open **Requests**. The list has the filters **All**, **Failed**, **Unsettled** and **Cached**. Select a request to see its attempts. To open a request from an application's log, select **Find by ID** and enter its `X-Request-ID`.

With the CLI:

```bash
printf '%s\n' '{"ID":"<request-id>"}' |
  delino-gateway rpc request.get --input - --json
```

| Field                        | Meaning                                                                                            |
| ---------------------------- | -------------------------------------------------------------------------------------------------- |
| `Alias`, `Provider`, `Model` | The requested name and the selected route.                                                         |
| `Status`                     | See the next table.                                                                                |
| `Attempts`                   | Each attempt with its provider key, status, code, duration and the next provider.                  |
| `Attempts[].Reason`          | Why the route was selected: `eligible`, `session` or the name of a routing rule.                   |
| `Events`                     | Content and tool rules that masked or blocked something.                                           |
| `Estimated`, `MicroUSD`      | The cost estimate and the settled cost, in micro-USD.                                              |
| `FirstMS`, `DurationMS`      | Time to the first output and total time.                                                           |
| `Hit`, `Shadow`, `Mock`      | Whether the response came from the cache, the request is a shadow copy, or the provider is a mock. |

| Status                 | Meaning                                                             |
| ---------------------- | ------------------------------------------------------------------- |
| `queued`, `running`    | The request waits for capacity, or is active.                       |
| `completed`            | The provider answered.                                              |
| `failed`               | All allowed attempts failed.                                        |
| `denied`               | The gateway refused the request. No provider received it.           |
| `cancelled`, `expired` | The request left the queue without an attempt.                      |
| `uncertain`            | The outcome is not known. [Settle it](/guide/gateway/usage#settle). |
| `reconciled`           | Someone settled an uncertain request.                               |

A denied request does not show the reason for each route. [Simulate](/guide/gateway/routing#simulate) the same request to see it. A request with an unknown virtual key or an invalid format does not appear in the list.

## Watch the health of models

Open **Health**. The **Service health** tab shows one row for each provider and model with real traffic in the last 30 days, with its daily availability and incidents. With the CLI, use `status.get`.

| Health     | Meaning                                       |
| ---------- | --------------------------------------------- |
| `healthy`  | The last request succeeded.                   |
| `degraded` | The last request failed. An incident is open. |
| `stale`    | There was no request in the last hour.        |

Only server errors, broken connections and timeouts count as failures here. A refused request or a problem with the provider key does not.

The **Health** page reports the results of real requests. The gateway follows different rules when it decides to stop using a route. See [Health and recovery](/guide/gateway/routing#health). **Providers** shows that state.

## Send alerts to a webhook {#alerts}

1. The operator registers the destination in the [`WEBHOOKS` setting](/guide/gateway/settings#webhooks).
2. In **Health**, select **+ Configure monitoring** and enter the rules as JSON. With the CLI:

   ```bash
   printf '%s\n' '{
     "Rules": [
       {"Name": "budget 80", "Kind": "budget", "Threshold": 80, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "provider down", "Kind": "incident", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "retirement", "Kind": "retirement", "Threshold": 30, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "cost spike", "Kind": "anomaly", "Dimension": "key", "Metric": "cost", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5}
     ],
     "Publish": []
   }' | delino-gateway rpc monitor.configure --input -
   ```

This operation replaces all rules and all public status entries. Read them first with `monitor.get`. You need the `manage` permission.

| Kind         | `Threshold`                                                                                                                   |
| ------------ | ----------------------------------------------------------------------------------------------------------------------------- |
| `budget`     | Percentage of a budget, up to 100. It applies to each budget and budget window.                                               |
| `incident`   | Number of consecutive failures of a model. The rule sends one event for each incident.                                        |
| `retirement` | Days before the retirement date of a model that an alias uses.                                                                |
| `anomaly`    | Factor greater than 1. Compares the current hour with the same hour in the previous four weeks.                               |
| `pool`       | Percentage of a pool's accounts that cannot answer. With `"Metric": "depletion"`: hours before the pool's allowance runs out. |
| `credential` | Days before a provider key expires. The rule also sends an event when an account needs a new key.                             |
| `renewal`    | Days before the end of the billing cycle. The rule sends one event for each cycle.                                            |

For `anomaly`, also set `Dimension` (`workspace`, `key`, `provider` or `model`) and `Metric` (`requests`, `tokens`, `cost` or `error_rate`). Without data from the previous weeks, the rule sends nothing.

The `pool`, `credential` and `renewal` kinds watch [your own accounts](/guide/gateway/account-pools#alerts). They require a version later than 0.4.0.

### Receive a webhook {#receive}

The gateway sends an HTTPS `POST` request with a JSON body:

```json
{
  "ID": "01a2ab43-7825-7079-844b-a0188f3db9b6",
  "Workspace": "<workspace-id>",
  "Scope": "openai/<upstream-model>",
  "Rule": {
    "Name": "provider down",
    "Kind": "incident",
    "Dimension": "",
    "Metric": "",
    "Threshold": 3,
    "Destination": "ops",
    "MaxAttempts": 5
  },
  "Start": "2027-01-15T03:04:05Z",
  "Baseline": 0,
  "Observed": 3
}
```

- `X-Delino-Gateway-Signature` is `sha256=` and the hexadecimal HMAC-SHA256 of the raw body, computed with the webhook's secret. Verify it against the raw body before parsing or using the body.
- After the signature verifies, deduplicate deliveries by the `ID` field in the signed body. `X-Delino-Gateway-Event-ID` carries the same value for routing and logs, but the signature does not cover this header. Do not use the header as the deduplication key.
- Answer with a status from 200 to 299 within 10 seconds. Redirects are not followed.

If a delivery fails, the gateway retries after 1 second, then 2 seconds, then 4 seconds, and so on. After `MaxAttempts`, it holds the event. To send it again with the same ID, open **Alert rules & Webhooks** in **Health** and select **Retry by event ID**, or use `monitor.replay` with the `ID`.

In versions later than 0.6.4, the gateway keeps a held event for 30 days. Then it discards the event, and you cannot send it again. The `Discarded` field of `monitor.get` counts these events.

### Record alerts without a webhook {#recorded-alerts}

Omit `Destination` and `MaxAttempts` to keep a rule's alerts in the gateway. The gateway then makes no outbound calls for the rule. This requires version 0.3.0 or later.

```bash
printf '%s\n' '{"Rules":[{"Name":"budget","Kind":"budget","Threshold":80}]}' |
  delino-gateway rpc monitor.configure --input -
```

Read the alerts in the `Alerts` field of `monitor.get`. The gateway keeps an alert for 30 days and stores at most the 1,000 newest alerts per workspace. The console does not show them.

## Publish a status {#public-status}

`GET /status` needs no authentication and shows only the entries that you publish. By default, the list is empty. In the monitoring configuration, add an entry for each model:

```json
{
  "Provider": "openai",
  "Model": "<upstream-model>",
  "Label": "Chat",
  "Fields": ["health", "availability", "incidents", "updated"]
}
```

The response contains the label and the selected fields. Do not use internal names in a label.

In versions later than 0.7.4, each day's `availability` percentage is rounded down to two decimal places.

In versions later than 0.6.4, `monitor.configure` rejects a new `Label` that another workspace already publishes.

## Collect metrics and traces {#metrics}

- `GET /metrics` returns counters in the Prometheus format. They count from the start of a single gateway process, so scrape each process.

  | Metric                                          | Meaning                        |
  | ----------------------------------------------- | ------------------------------ |
  | `delino_gateway_requests_total`                 | Finished requests.             |
  | `delino_gateway_errors_total`                   | Finished requests that failed. |
  | `delino_gateway_request_duration_seconds_total` | Sum of the request durations.  |

  The `traffic` label is `live` or `mock`. There are no labels for workspaces, keys or models.

- To export one trace span for each request, set an [OTLP endpoint](/guide/gateway/settings#telemetry). The span contains the request ID, and the service name is `delino-gateway`.
- The server writes its log to standard error, with one line for each request and each management operation. The lines contain request IDs and codes, but no content or credentials.

`/metrics` does not require authentication. Do not expose it on a public network.

## Next steps

- [Usage and costs](/guide/gateway/usage) explains the amounts.
- [Troubleshooting](/guide/gateway/troubleshooting) explains the error codes.
