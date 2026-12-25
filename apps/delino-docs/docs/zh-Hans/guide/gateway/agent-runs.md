# 智能体运行

一次运行将智能体在一次执行过程中发出的请求归为一组。你可以为运行设置限额，在同一个跟踪视图中查看其请求和工具调用，以及同时停止该运行及其所有子运行。

网关不会启动或停止智能体进程。它只控制该运行中的模型请求。

## 启动运行

在控制台中，打开**智能体运行**，然后选择 **+ 启动运行**。使用 CLI：

```bash
run="$(printf '%s\n' '{"KeyID":"<virtual-key-id>","Requests":200,"MicroUSD":5000000}' |
  delino-gateway rpc run.start --input - --json)"
run_id="$(printf '%s\n' "$run" | jq -er '.ID')"
```

| 字段                             | 含义                                                                                  |
| -------------------------------- | ------------------------------------------------------------------------------------- |
| `KeyID`                          | 该运行的虚拟密钥。你必须是该密钥的所有者，或拥有 `manage` 权限。                      |
| `ParentID`                       | 启动该运行的父运行。该运行的用量也会计入各级父运行的限额。                            |
| `Runtime`                        | 用于接收停止通知的已注册 [Webhook](/zh-Hans/guide/gateway/settings#webhooks) 的名称。 |
| `Requests`, `Tokens`, `MicroUSD` | 该运行的限额。字段值为零或省略该字段表示不设限。                                      |

你需要 `use` 权限。

## 在运行中发送请求

在每个请求的 `X-Delino-Gateway-Run` 请求头中传入运行 ID：

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H "X-Delino-Gateway-Run: $run_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

不带此请求头的请求不属于该运行。要确保智能体只能在自己的运行中工作，请为其提供设置了 `RunID` 的[临时密钥](/zh-Hans/guide/gateway/virtual-keys#ephemeral)：

```bash
printf '%s\n' "{\"KeyID\":\"<virtual-key-id>\",\"RunID\":\"$run_id\",\"ExpiresAt\":\"2027-01-15T04:00:00Z\"}" |
  delino-gateway rpc key.derive --input - --json
```

此密钥仅在请求带有对应运行的请求头时有效。如果缺少该请求头，请求将返回状态码 401。

## 记录工具调用

网关可以看到模型提出的工具调用，但看不到调用的执行情况。执行工具调用的程序可以上报每次调用的结果：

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

- `RequestID` 是该运行中某个请求的 `X-Request-ID`。
- `Outcome` 的取值为 `success`、`failed` 或 `blocked`。如果取值为 `blocked`，还需发送阻止该调用的 `Rule`。
- 对于每个请求，同一个调用 ID 只能上报一次。
- 不要发送工具参数或返回结果。网关没有用于接收这些内容的字段。

## 查看跟踪信息

在**智能体运行**中选择一个运行。跟踪视图会显示运行树、请求、尝试和回退的时间线，以及已上报的工具调用。使用 CLI 时，可通过 `run.list` 列出运行，并通过 `run.get` 配合 `RunID` 获取运行详情。结果还包含该运行及其子运行的用量。

## 停止运行 {#stop}

1. 在跟踪视图中，选择**停止运行**。使用 CLI 时，你需要 `manage` 权限：

   ```bash
   printf '%s\n' '{"RunID":"<run-id>"}' | delino-gateway rpc run.stop --input -
   ```

2. 网关会停止该运行及其所有子运行。它会拒绝新请求并返回状态码 401，移除等待中的请求，取消正在处理的请求，并吊销这些运行的临时密钥。它还会向每个已注册的运行时发送 `run.stop` 通知。
3. 确认智能体进程已结束。网关无法检查这一点。
4. 选择**确认终止**，或使用 `run.confirm`。随后，该运行会显示**已确认终止**。

已停止的运行无法重新启动。如果结果中的 `NotificationFailures` 包含某个运行，说明该运行的 Webhook 未注册，你必须自行停止对应的运行时。已取消的请求仍可能产生费用：请参阅[结算费用未确定的请求](/zh-Hans/guide/gateway/usage#settle)。

## 后续步骤

- [用量和费用](/zh-Hans/guide/gateway/usage)按运行对费用进行分组。
- [请求和监控](/zh-Hans/guide/gateway/monitoring)介绍了 Webhook。
- [使用 AI 智能体运维](/zh-Hans/guide/gateway/ai-agents)介绍如何让智能体管理网关本身。
