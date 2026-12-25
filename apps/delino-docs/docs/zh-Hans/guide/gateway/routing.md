# 别名和路由

别名是应用程序发送的模型名称。别名的路由告诉网关哪些提供商和模型可以响应请求、按什么顺序使用它们，以及各自的价格。

要更改别名，你需要工作区的 `manage` 权限。

## 绑定别名

在控制台中：

1. 打开**别名**，选择**绑定别名**。
2. 输入**别名名称**和第一条路由的各项参数。
3. 要添加另一条路由，选择 **+ 添加备用路由**。使用**上移**和**下移**调整顺序。
4. 选择**绑定别名**。

使用 CLI：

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

`alias.set` 会替换别名的完整配置。控制台表单仅显示部分设置，并保留未显示的设置。

对于 Gemini 路径，别名是 URL 的一部分。此类别名只能使用字母、数字、`.`、`_` 和 `-`。

### 路由字段 {#route-fields}

| 字段                                           | 含义                                                                                                                                             |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| `Provider`                                     | 提供商名称。必填。                                                                                                                               |
| `Model`                                        | 提供商端的模型 ID。必填。                                                                                                                        |
| `Key`                                          | 提供商密钥名称。如果提供商要求使用密钥，则必填。                                                                                                 |
| `Context`                                      | 上下文大小，以 token 为单位。对于真实提供商，请在此处或模型目录中设置。如果未设置，网关会拒绝该路由，原因为 `context_limit`。模拟路由使用 8192。 |
| `Features`                                     | 模型支持的功能：`streaming`、`tools`、`structured_outputs`、`images`、`reasoning`。如果请求需要的功能不在列表中，网关会拒绝该路由。              |
| `InputUSD`、`OutputUSD`                        | 每个 token 的价格，以美元为单位。                                                                                                                |
| `CachedUSD`、`ReasoningUSD`                    | 缓存输入 token 和推理 token 的价格。默认分别采用输入价格和输出价格。                                                                             |
| `ImageUSD`、`AudioSecondUSD`、`VideoSecondUSD` | 每张图片、每秒音频和每秒视频的价格。                                                                                                             |
| `Free`                                         | 如果路由不产生费用，则设为 `true`。不能同时设置价格。                                                                                            |
| `Priority`、`KeyPriority`                      | 路由的使用顺序。数值越小越优先。默认值为 0。                                                                                                     |
| `Weight`                                       | 优先级相同的路由之间的请求分配比例。                                                                                                             |
| `TimeoutSeconds`                               | 在此路由上单次尝试的时间限制。默认为 120 秒，同时也受工作区时间限制的约束。                                                                      |
| `Region`、`RetentionDays`                      | [访问规则](/zh-Hans/guide/gateway/policies#access)可以检查的路由属性。网关不会验证这些属性。                                                     |
| `Version`                                      | 模型版本名称。[结果缓存](/zh-Hans/guide/gateway/configuration#cache)需要此字段。                                                                 |
| `ExpectedOutput`、`BytesPerToken`              | 用于估算费用的参数。默认值为 256 个输出 token 和每个 token 4 字节。                                                                              |

**价格未知的路由无法使用。** 没有价格，网关就无法检查预算，因此会返回 `price_unknown`。请设置价格，或将路由标记为免费。管理员可以在[工作区配置](/zh-Hans/guide/gateway/configuration#settings)中通过 `AllowUnknownPrice` 允许使用价格未知的路由。

`Free` 和功能列表均由你自行声明。请对照提供商的文档进行核实。

## 发送流量前测试路由 {#simulate}

模拟会做出与真实请求相同的决策，但不会发送任何请求，也不会预留任何资源。

在控制台中，打开**别名**，然后打开**模拟器和费用估算器**选项卡。输入虚拟密钥 ID（不是令牌）、别名和输入内容。选择**模拟路由**或**估算费用**。

使用 CLI：

```bash
printf '%s\n' '{"Key":"<virtual-key-id>","Model":"coding","Text":"Hello"}' |
  delino-gateway rpc simulate --input - --json |
  jq '{Routes: [.Routes[]? | {Provider, Model, Cost}], Denied, Denial, Selected}'
```

- `Routes` 按使用顺序列出允许使用的路由。`Cost` 是以微美元为单位的估算费用。
- `Denied` 列出每条被拒绝的路由及其[原因](/zh-Hans/guide/gateway/troubleshooting#denied)。
- `Selected` 是当前限制下允许使用的路由索引，或 `-1`。

要模拟完整请求，请发送 `Path` 和 `Body`，而不是 `Text`。例如，在请求体中包含 `"stream": true` 可以查看路由是否支持流式传输。

## 网关如何选择路由 {#order}

对于每个请求，网关会移除该请求无法使用的路由，然后按以下规则依次对其余路由进行排序：

1. 第一条匹配的[路由规则](#rules)指定的模型。
2. 上次为同一[会话](#sessions)提供服务的提供商密钥。
3. 先按 `Priority`，再按 `KeyPriority`。
4. 别名的策略。
5. 提供商报告的剩余配额。
6. 权重。
7. 列表中的顺序。

别名的策略由 `Strategy` 指定，可取以下值之一：

| 策略               | 优先级相同的路由之间的排序方式               |
| ------------------ | -------------------------------------------- |
| `priority`（默认） | 不应用额外规则。                             |
| `cost`             | 估算费用最低的优先。                         |
| `latency`          | 平均延迟最低的优先。尚未测量的路由排在最后。 |
| `availability`     | 成功率最高的优先。                           |

要将约 10% 的请求发送到新模型，请为两条路由设置相同的优先级，并将权重分别设为 90 和 10。

如果第一条路由已达到限制，例如其提供商的预算已用尽，网关会按顺序使用下一条路由。

### 会话 {#sessions}

一个会话是客户端的一次对话。网关会让会话继续使用上次为其提供服务的提供商密钥，以便提供商复用提示词缓存。如果该密钥无法处理某个请求，网关会使用另一条允许使用的路由，并将会话转移到成功处理请求的密钥。如果连续 24 小时没有成功的请求，会话就会结束。

网关按以下顺序使用找到的第一个标识符：

| 客户端                     | 标识符                                                                     |
| -------------------------- | -------------------------------------------------------------------------- |
| 你的应用程序               | `X-Delino-Gateway-Session` 请求头                                          |
| Claude Code                | `X-Claude-Code-Session-Id` 请求头                                          |
| OpenCode                   | `X-OpenCode-Session` 请求头                                                |
| Codex                      | `Session-Id` 或 `Session_id` 请求头                                        |
| Claude Code                | `/v1/messages` 请求体中 `metadata.user_id` 的 JSON 字符串里的 `session_id` |
| Codex 和其他 OpenAI 客户端 | `/v1/responses` 或 `/v1/chat/completions` 请求体中的 `prompt_cache_key`    |

- 会话按工作区、虚拟密钥和别名分别隔离。网关仅存储标识符的哈希值。
- 网关会忽略超过 512 字节的标识符。普通的 `metadata.user_id` 值不能用于选择会话。
- 会话绝不会绕过策略、限制或提供商密钥的封锁。
- 网关不会转发这些请求头。对于要求提供会话请求头的 `opencode.ai` 提供商，网关会发送会话的化名。

### 路由规则 {#rules}

当一条规则的所有条件都匹配时，网关会优先使用该规则指定的别名下的某个模型。其他路由仍可用于回退。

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

- `Task` 将指定值与 `X-Delino-Gateway-Task` 请求头的值进行比较。
- `Keywords` 在输入包含其中任一关键词时匹配，不区分大小写。
- `MinComplexity` 是以估算 token 数表示的最小输入长度，每个 token 按 4 字节计算。

网关按列表顺序评估规则。控制台表单不显示规则或策略。请使用 CLI 或在 [YAML 配置](/zh-Hans/guide/gateway/configuration)中设置它们。

### 仅限本地的别名 {#local-only}

设置 `"LocalOnly": true` 后，网关仅接受指向标记为本地的提供商和模拟提供商的路由。如果别名包含其他路由，网关会拒绝保存该别名。

## 回退 {#fallback}

出现以下故障后，网关会尝试下一条路由：

- 提供商返回状态码 401、402、403、429 或 500 至 599 之间的状态码。
- 网关无法连接到提供商。
- 网关无法从其密钥存储中读取提供商密钥。

收到 401、402 或 403 后，网关不会再为该请求使用同一个提供商密钥。如果 429 表示账户配额已用尽，也会采用相同的处理方式。收到其他类型的 429 或服务器错误后，网关可以使用同一密钥调用其他模型。

在以下情况下，网关不会尝试其他路由：

- 提供商以其他状态码拒绝请求，例如 400、404 或 422。网关会返回该状态码以及错误代码 `upstream_failure`。
- 请求引用已存储的响应、文件、批处理任务或视频。该请求会继续使用拥有此对象的提供商密钥。
- 响应已经开始，即使只发送了一条流式注释也是如此。
- 网关已发送请求，但连接中断或超时。提供商可能已经完成了处理，因此再次发送请求可能导致重复收费。错误代码为 `uncertain` 或 `timeout`。请参阅[结算状态不确定的请求](/zh-Hans/guide/gateway/usage#settle)。

如果所有允许使用的路由均失败，应用程序会按以下优先顺序收到最有用的故障信息：触发速率限制、服务中断、账户余额或配额不足、请求被拒绝、提供商密钥被拒绝。对于速率限制或账户配额不足的情况，`Retry-After` 会给出距离最早有路由恢复可用还需等待的秒数。如果所有路由都只需等待相应时间即可恢复，网关会返回状态码 429 和 `Retry-After`，而不会调用提供商。

请求日志会显示每次尝试的状态、耗时和下一个提供商。

## 健康状态与恢复 {#health}

网关会为每个提供商和模型记录每次真实尝试的结果。

- 连续失败 3 次（服务器错误或超时）后，模型会被标记为不健康。网关会拒绝该模型的路由，原因为 `provider_unhealthy`。
- 如果提供商密钥被拒绝或账户余额或配额耗尽，网关会暂时[封锁该密钥](#blocked-keys)。原因为 `key_unavailable`。这些结果不计入模型的失败次数。
- 如果提供商在响应头中报告剩余配额，网关会拒绝配额不足的路由，直到配额重置。原因为 `quota_exhausted`。如果网关无法读取重置时间，则会在一分钟后忽略该配额信息。

**不健康的模型只有通过成功的健康探测才能恢复。** 仅靠等待无法使模型恢复，如果不进行探测，模型将一直不可用。探测默认关闭。请在生产环境中使用别名之前开启探测：

1. 将 `/v1/models` 添加到提供商的 `Operations` 中。探测会读取此路径，并在列表中查找模型 ID。
2. 在[工作区配置](/zh-Hans/guide/gateway/configuration)中设置探测间隔。时长以纳秒为单位。以下示例每 30 秒探测一次每个模型：

   ```yaml
   Health:
     Failures: 3
     Recoveries: 1
     ProbeInterval: 30000000000
     KeyCooldown: 60000000000
   ```

探测需要采用 OpenAI 格式且使用 Bearer 身份验证的模型列表，并且绝不会使用设有 `Users` 或 `Keys` 限制的提供商密钥。如果工作区策略限制了 `CIDRs`，则列表必须包含 `127.0.0.1`，因为探测使用此地址。Anthropic 和 Gemini 的原生 API 不提供这样的列表。对于这些提供商，请勿添加 `/v1/models`，因为探测被拒绝会导致密钥停用。请改为将 `Failures` 设为较大的数值，例如 `1000000`。

如果模型已经处于不健康状态且无法使用探测，请用新名称将同一端点注册为提供商，添加其密钥，并将路由绑定到该提供商。

### 被封锁的提供商密钥 {#blocked-keys}

提供商返回的结果可能导致某个提供商密钥对所有请求都被封锁。`credential.list` 在 `Block.Reason` 中显示封锁原因，在 `Block.Until` 中显示封锁结束时间：

| 原因           | 提供商的响应                                                               | 持续时间                                                                                     |
| -------------- | -------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| `throttled`    | 429                                                                        | 采用提供商给出的时间。如果未提供，则为 1 分钟，此后每次被拒绝时翻倍，最长为 1 小时。         |
| `unauthorized` | 401                                                                        | 1 分钟。                                                                                     |
| `exhausted`    | 402，或带有表示余额不足、配额已用尽或订阅已过期的已知错误代码的 403 或 429 | 采用 `Retry-After` 中的时间。如果未提供，则为 10 分钟，此后每次被拒绝时翻倍，最长为 6 小时。 |

- 网关采用提供商给出的时间时，最长不超过 24 小时。
- [工作区配置](/zh-Hans/guide/gateway/configuration)中的 `Health.KeyCooldown` 可以更改上述 1 分钟的时长。首次 `exhausted` 封锁的时长为该值的 10 倍。
- 其他类型的 403 状态码只会导致当前请求被拒绝，不会封锁密钥。
- 请求成功后，封锁即结束。充值或续订后，使用相同名称[重新保存提供商密钥](/zh-Hans/guide/gateway/providers#rotate)即可立即解除封锁。

### 查看健康状态

要查看健康状态，请打开**提供商**。使用 CLI 时，运行 `provider.list`：`Status` 的值为 `healthy`（健康）、`unhealthy`（不健康）、`stale`（过去一小时内没有结果）或 `unknown`（未知）。

## 后续步骤

- [策略和预算](/zh-Hans/guide/gateway/policies)限制谁可以使用这些路由。
- [虚拟密钥](/zh-Hans/guide/gateway/virtual-keys)为应用程序提供访问权限。
