# Agent runs

A run groups the requests of one agent execution. You can limit a run, see its requests and tool calls in one trace, and stop it together with its child runs.

The gateway does not start or stop an agent process. It only controls the model requests of the run.

## Start a run

In the console, open **Agent runs** and select **+ Start run**. With the CLI:

```bash
run="$(printf '%s\n' '{"KeyID":"<virtual-key-id>","Requests":200,"MicroUSD":5000000}' |
  delino-gateway rpc run.start --input - --json)"
run_id="$(printf '%s\n' "$run" | jq -er '.ID')"
```

| Field                            | Meaning                                                                                             |
| -------------------------------- | --------------------------------------------------------------------------------------------------- |
| `KeyID`                          | The run's virtual key. You must own the key, or have the `manage` permission.                       |
| `ParentID`                       | The run that started this run. Usage also counts toward the parents' limits.                        |
| `Runtime`                        | Name of a registered [webhook](/guide/gateway/settings#webhooks) that receives a stop notification. |
| `Requests`, `Tokens`, `MicroUSD` | Limits for the run. Zero or an omitted field means no limit.                                        |

You need the `use` permission.

## Send requests in the run

Send the run ID in the `X-Delino-Gateway-Run` header of each request:

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H "X-Delino-Gateway-Run: $run_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

A request without the header does not belong to the run. To restrict an agent to its run, give it an [ephemeral key](/guide/gateway/virtual-keys#ephemeral) with the `RunID`:

```bash
printf '%s\n' "{\"KeyID\":\"<virtual-key-id>\",\"RunID\":\"$run_id\",\"ExpiresAt\":\"2027-01-15T04:00:00Z\"}" |
  delino-gateway rpc key.derive --input - --json
```

This key works only with its run's header. Without the header, the request gets status 401.

## Record tool calls

The gateway sees the tool calls that a model proposes but not whether they run. The program that runs the tools can report each result:

```bash
printf '%s\n' '{
  "RunID": "<run-id>",
  "RequestID": "<request-id>",
  "CallID": "call-1",
  "Name": "read_file",
  "DurationMS": 12,
  "Outcome": "success"
}' | delino-gateway rpc tool.record --input -
```

- `RequestID` is the `X-Request-ID` of a request in the run.
- `Outcome` is `success`, `failed` or `blocked`. For `blocked`, also send the `Rule` that blocked the call.
- You can report each call ID only once per request.
- Do not send arguments or results. The gateway has no field for them.

## See the trace

Select a run in **Agent runs**. The trace shows the run tree, the timeline of requests, attempts and fallbacks, and the reported tool calls. With the CLI, use `run.list`, and `run.get` with the `RunID`. The result also includes the usage of the run and its child runs.

## Stop a run {#stop}

1. In the trace, select **Stop run**. With the CLI, you need the `manage` permission:

   ```bash
   printf '%s\n' '{"RunID":"<run-id>"}' | delino-gateway rpc run.stop --input -
   ```

2. The gateway stops the run and all its child runs. It refuses new requests with status 401, removes waiting requests, cancels active requests and revokes the runs' ephemeral keys. It sends a `run.stop` notification to each registered runtime.
3. Make sure that the agent process has ended. The gateway cannot check this.
4. Select **Confirm termination**, or use `run.confirm`. The run then shows **Termination confirmed**.

You cannot restart a stopped run. If `NotificationFailures` in the result contains a run, its webhook is not registered, and you must stop the runtime yourself. A cancelled request can still incur a cost. See [Settle an uncertain request](/guide/gateway/usage#settle).

## Next steps

- [Usage and costs](/guide/gateway/usage) explains how to group costs by run.
- [Requests and monitoring](/guide/gateway/monitoring) describes the webhooks.
- [Operate with an AI agent](/guide/gateway/ai-agents) explains how to let an agent manage the gateway itself.
