# 别名与路由

别名是应用程序发送的模型名称。别名的路由指定网关可以使用哪些提供商和模型来响应请求、使用顺序以及相应的价格。

要更改别名，您需要拥有工作区的 `manage` 权限。

## 绑定别名 {#bind}

在控制台中：

1. 打开**别名**，选择**绑定别名**。
2. 输入**别名名称**和第一条路由的各项参数。要使用[自有账号池](/zh-Hans/guide/gateway/account-pools)，请在 **路由目标** 中选择 **账号池**，然后输入账号池的名称。
3. 要添加另一条路由，请选择 **+ 添加备用路由**。使用**上移**和**下移**调整顺序。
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

`alias.set` 会替换整个别名。控制台表单仅显示部分设置，并保留未显示的设置。如果将路由从提供商改为账号池，表单会移除账号池路由[不能包含](/zh-Hans/guide/gateway/account-pools#pool)的设置。

对于 Gemini 路径，别名是 URL 的一部分。此类名称只能使用字母、数字、`.`、`_` 和 `-`。

### 路由字段 {#route-fields}

| 字段                                           | 含义                                                                                                                                           |
| ---------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `Provider`                                     | 提供商名称。必填，带有 `Pool` 的路由除外。                                                                                                     |
| `Model`                                        | 模型在提供商处的 ID。必填。                                                                                                                    |
| `Key`                                          | 提供商密钥名称。如果提供商要求使用密钥，则为必填项。                                                                                           |
| `Pool`                                         | [自有账号池](/zh-Hans/guide/gateway/account-pools#pool)的名称。用于代替 `Provider` 和 `Key`。                                                  |
| `Context`                                      | 上下文大小，以 Token 数计。对于真实提供商，请在此处或模型目录中设置。如果未设置，网关会拒绝该路由，原因为 `context_limit`。模拟路由使用 8192。 |
| `Features`                                     | 模型支持的功能：`streaming`、`tools`、`structured_outputs`、`images`、`reasoning`。如果请求需要的功能不在列表中，网关会拒绝该路由。            |
| `InputUSD`, `OutputUSD`                        | 每个 Token 的价格，以美元计。                                                                                                                  |
| `CachedUSD`, `CacheWriteUSD`, `ReasoningUSD`   | 缓存读取、缓存写入和推理 Token 的价格。默认情况下，缓存使用输入价格（[例外](#price-tiers)除外），推理使用输出价格。                            |
| `Tiers`                                        | 针对输入量较大的请求设置的[更高价格](#price-tiers)。                                                                                           |
| `ImageUSD`, `AudioSecondUSD`, `VideoSecondUSD` | 每张图片、每秒音频和每秒视频的价格。                                                                                                           |
| `Free`                                         | 如果路由不产生费用，则设为 `true`。不能同时设置价格。                                                                                          |
| `Priority`, `KeyPriority`                      | 路由顺序。数值越小，优先级越高。默认为 0。                                                                                                     |
| `Weight`                                       | 优先级相同的路由之间的请求分配比例。                                                                                                           |
| `TimeoutSeconds`                               | 在此路由上进行单次尝试的时间限制。默认为 120 秒，同时还受工作区时间限制的约束。                                                                |
| `Region`, `RetentionDays`                      | [访问规则](/zh-Hans/guide/gateway/policies#access)可以检查的路由属性。网关不会验证这些属性。                                                   |
| `Version`                                      | 模型版本的名称。[结果缓存](/zh-Hans/guide/gateway/configuration#cache)需要此字段。                                                             |
| `ExpectedOutput`, `BytesPerToken`              | 用于估算费用的参数。默认值分别为 256 个输出 Token 和每个 Token 4 字节。                                                                        |

**价格未知的路由无法使用。** 网关在不知道价格的情况下无法检查预算，因此会返回 `price_unknown`。对于许多提供商，[模型目录](/zh-Hans/guide/gateway/providers#models)会提供价格。对于其他提供商，请设置价格或将路由标记为免费。管理员可以在[工作区配置](/zh-Hans/guide/gateway/configuration#settings)中使用 `AllowUnknownPrice` 允许未知价格。

网关直接采用您为 `Free` 和功能列表填写的值。请对照提供商的文档核实。

### 大输入量的价格 {#price-tiers}

某些模型在输入量超过一定阈值后会收取更高的费用。`Tiers` 用于描述这些价格。在此示例中，如果请求的输入 Token 数超过 200,000，则该请求的所有 Token 均按较高的价格计费：

```json
{
  "InputUSD": "0.000002",
  "OutputUSD": "0.000012",
  "CachedUSD": "0.0000002",
  "Tiers": [
    {
      "AboveInput": 200000,
      "InputUSD": "0.000004",
      "OutputUSD": "0.000018",
      "CachedUSD": "0.0000004"
    }
  ]
}
```

- 输入量包括缓存读取和缓存写入。网关会在请求超过阈值的所有价格档位中选择最高档。
- 每条路由最多可以设置 16 个价格档位，`AboveInput` 的值必须递增。
- 如果某个档位未设置 `InputUSD` 或 `OutputUSD`，则相应的输入或输出仍使用常规价格。如果某个档位设置了输入价格但未设置缓存价格，则缓存使用该档位的输入价格。
- Anthropic 在 `cache_creation_input_tokens` 中报告缓存写入，缓存有效期为 5 分钟或 1 小时。如果未设置 `CacheWriteUSD`，5 分钟写入的价格为输入价格的 1.25 倍。1 小时写入的价格为输入价格的 2 倍；如果 `CacheWriteUSD` 更高，则使用该价格。`CacheWriteUSD` 为 `0` 时，所有写入均免费。这些价格适用于以这种方式报告缓存写入的所有提供商。如果您的提供商采用其他价格，请在 `CacheWriteUSD` 中填写该价格。
- 其他缓存写入使用 `CacheWriteUSD`；如果未设置，则使用输入价格。
- `CacheWriteUSD` 和 `Tiers` 需要高于 0.3.0 的版本。按缓存有效期定价需要高于 0.6.4 的版本。

路由价格优先于模型目录中的价格。如果路由设置了 `InputUSD`，网关就不会对该路由使用模型目录中的缓存价格和价格档位。

## 在发送流量之前测试路由 {#simulate}

模拟会做出与真实请求相同的决策，但不会发送任何请求，也不会预留任何资源。

在控制台中，打开**别名**，然后打开**模拟器与费用估算**选项卡。输入虚拟密钥 ID（不是令牌）、别名和输入内容。选择**模拟路由**或**估算费用**。

使用 CLI：

```bash
printf '%s\n' '{"Key":"<virtual-key-id>","Model":"coding","Text":"Hello"}' |
  delino-gateway rpc simulate --input - --json |
  jq '{Routes: [.Routes[]? | {Provider, Model, Cost}], Denied, Denial, Selected}'
```

- `Routes` 按使用顺序列出允许使用的路由。`Cost` 是以微美元为单位的估算费用。
- `Denied` 列出每条被拒绝的路由及其[原因](/zh-Hans/guide/gateway/troubleshooting#denied)。
- `Selected` 是当前各项限制允许使用的路由的索引，如果没有可用路由，则为 `-1`。

要模拟完整请求，请发送 `Path` 和 `Body`，而不是 `Text`。例如，使用包含 `"stream": true` 的请求体可以查看路由是否支持流式传输。

## 网关如何选择路由 {#order}

对于每个请求，网关会先排除该请求无法使用的路由。然后，网关按照以下规则依次对其余路由进行排序：

1. 第一条匹配的[路由规则](#rules)指定的模型。
2. 上次处理同一[会话](#sessions)的提供商密钥。
3. 先比较 `Priority`，再比较 `KeyPriority`。
4. 别名的路由策略。
5. 提供商报告的剩余配额。
6. 权重。
7. 在列表中的顺序。

别名的路由策略由 `Strategy` 指定，可取以下值之一：

| 策略               | 优先级相同的路由之间的排序方式                   |
| ------------------ | ------------------------------------------------ |
| `priority`（默认） | 不使用额外的排序规则。                           |
| `cost`             | 估算费用最低的优先。                             |
| `latency`          | 平均延迟最低的优先。尚未测量延迟的路由排在最后。 |
| `availability`     | 成功率最高的优先。                               |

要将约 10% 的请求发送到新模型，请为两条路由设置相同的优先级，并将权重分别设为 90 和 10。

如果第一条路由已达到限制，例如其提供商的预算已用尽，网关会按顺序使用下一条路由。

指向账号池的路由可以使用多个账号。账号的顺序由[账号池的策略](/zh-Hans/guide/gateway/account-pools#pool)决定，其前后的路由保持在列表中的位置。

### 会话 {#sessions}

会话是客户端的一次对话。网关会让会话继续使用上次处理它的提供商密钥，以便提供商复用提示词缓存。如果该密钥无法处理某个请求，网关会使用另一条允许使用的路由，并将会话转移到成功处理请求的密钥上。如果连续 24 小时没有成功的请求，会话就会结束。

网关按以下顺序使用找到的第一个标识符：

| 客户端                     | 标识符                                                                     |
| -------------------------- | -------------------------------------------------------------------------- |
| 您的应用程序               | `X-Delino-Gateway-Session` 请求头                                          |
| Claude Code                | `X-Claude-Code-Session-Id` 请求头                                          |
| OpenCode                   | `X-OpenCode-Session` 请求头                                                |
| Codex                      | `Session-Id` 或 `Session_id` 请求头                                        |
| Claude Code                | `/v1/messages` 请求体中 `metadata.user_id` 的 JSON 字符串内的 `session_id` |
| Codex 和其他 OpenAI 客户端 | `/v1/responses` 或 `/v1/chat/completions` 请求体中的 `prompt_cache_key`    |

- 不同工作区、虚拟密钥和别名的会话相互隔离。网关仅存储标识符的哈希值。
- 网关会忽略超过 512 字节的标识符。纯文本形式的 `metadata.user_id` 不会用于选择会话。
- 会话绝不会绕过策略、限制或提供商密钥的封禁。
- 网关不会转发这些请求头。对于设置了 [`SessionHeader`](/zh-Hans/guide/gateway/providers#fields) 的提供商，或位于 `opencode.ai` 的提供商，网关会发送会话的化名标识符。

### 路由规则 {#rules}

当某条规则的所有条件都匹配时，网关会优先使用别名中的某个模型。其他路由仍可用于回退。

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

- `Task` 会与 `X-Delino-Gateway-Task` 请求头的值比较。
- `Keywords` 在输入中包含任一关键词时匹配，不区分大小写。
- `MinComplexity` 是以估算 Token 数表示的最小输入量，按每个 Token 4 字节估算。

网关按列表顺序评估规则。控制台表单不显示规则或策略。请使用 CLI 或在 [YAML 配置](/zh-Hans/guide/gateway/configuration)中设置它们。

### 仅限本地的别名 {#local-only}

设置 `"LocalOnly": true` 后，网关仅接受指向标记为本地的提供商或模拟提供商的路由。如果别名包含其他路由，网关会拒绝保存该别名。

## 回退 {#fallback}

发生以下故障时，网关会尝试下一条路由：

- 提供商返回状态码 401、402、403、429 或 500 至 599 之间的状态码。
- 网关无法连接到提供商。
- 网关无法从其密钥存储中读取提供商密钥。

收到 401、402 或 403 后，网关不会为该请求再次使用同一提供商密钥。如果 429 表示账号配额已用尽，也适用此规则。收到其他类型的 429 或服务器错误后，网关可以使用同一密钥尝试其他模型。

在以下情况下，网关不会尝试其他路由：

- 提供商以其他状态码（例如 400、404 或 422）拒绝请求。网关会返回该状态码和错误代码 `upstream_failure`。
- 请求引用了已存储的响应、文件、批处理任务或视频。此类请求会继续使用拥有该对象的提供商密钥。
- 响应已开始，即使只发送了一条流式注释也不例外。
- 网关已发送请求，但连接中断或超时。提供商可能已经完成了处理，因此再次请求可能导致重复计费。错误代码为 `uncertain` 或 `timeout`。请参阅[结算费用不确定的请求](/zh-Hans/guide/gateway/usage#settle)。

如果所有允许使用的路由均失败，网关会按以下优先顺序向应用程序返回最有用的故障信息：触发速率限制、服务中断、账号余额或配额不足、请求被拒绝、提供商密钥被拒绝。对于触发速率限制或账号配额不足的情况，`Retry-After` 会给出第一条路由恢复可用前的秒数。如果所有路由都只是在等待此类限制到期，网关会返回状态码 429 和 `Retry-After`，而不会调用提供商。

请求日志会显示每次尝试的状态、耗时和下一个提供商。

## 健康状态与恢复 {#health}

网关按提供商和模型记录每次实际尝试的结果。

- 连续失败 3 次（服务器错误或超时）后，模型会被标记为不健康。网关会在一段时间内拒绝该模型的路由，原因为 `provider_unhealthy`。
- 如果提供商密钥被拒绝或账号额度耗尽，网关会[暂时封禁该密钥](#blocked-keys)。原因为 `key_unavailable`。这些结果不计入模型的失败次数。
- 如果提供商在响应头中报告剩余配额，网关会拒绝配额不足的路由，直到配额重置。原因为 `quota_exhausted`。如果网关无法读取重置时间，则会在一分钟后忽略该配额信息。

**不健康的模型在冷却时间结束后会再次尝试。** 冷却时间从最后一次失败时开始，持续一分钟；如果设置了 `Health.KeyCooldown`，则使用该值。之后由一个请求试用该模型。如果试用失败，下一次冷却时间会加倍，最长为 1 小时。成功次数达到 `Health.Recoveries` 后，模型恢复健康。当所有可以处理请求的路由都在这样等待时，网关不会调用提供商，而是返回状态码 429、代码 `rate_limit` 和 `Retry-After`。在 0.7.1 及更早版本中，仅靠等待无法恢复模型，只有健康探测成功后才能恢复。

健康探测可以在请求试用之前就恢复模型。探测默认处于关闭状态。启用方法如下：

1. 将 `/v1/models` 添加到提供商的 `Operations` 中。探测会读取此路径，并在列表中查找模型 ID。
2. 在[工作区配置](/zh-Hans/guide/gateway/configuration)中设置探测间隔。时长以纳秒为单位。以下示例每 30 秒探测一次每个模型：

   ```yaml
   Health:
     Failures: 3
     Recoveries: 1
     ProbeInterval: 30000000000
     KeyCooldown: 60000000000
   ```

探测需要使用 Bearer 身份验证并返回 OpenAI 格式的模型列表，且绝不会使用设有 `Users` 或 `Keys` 限制的提供商密钥。如果工作区策略限制了 `CIDRs`，则列表必须包含 `127.0.0.1`，因为探测使用此地址。Anthropic 和 Gemini 的原生 API 不提供此类列表。对于这些提供商，请勿添加 `/v1/models`，因为探测被拒绝会导致密钥被封禁。

在 0.7.1 及更早版本中，对于无法探测的提供商，请将 `Failures` 设为较大的数值，例如 `1000000`。如果模型已处于不健康状态，而您又无法使用探测，请使用新名称将同一端点注册为提供商，添加其密钥，并将路由绑定到该提供商。

### 被封禁的提供商密钥 {#blocked-keys}

提供商返回的结果可能导致某个提供商密钥被封禁，所有请求都无法使用该密钥。`credential.list` 在 `Block.Reason` 中显示封禁原因，在 `Block.Until` 中显示封禁结束时间：

| 原因           | 提供商的响应                                                           | 持续时间                                                                                                 |
| -------------- | ---------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| `throttled`    | 429                                                                    | 使用提供商指定的时间。如果未指定，则首次为 1 分钟，此后每次再次被拒绝时翻倍，最长为 1 小时。             |
| `unauthorized` | 401                                                                    | 1 分钟。                                                                                                 |
| `exhausted`    | 402，或带有已知错误代码的 403 或 429，表示余额不足、配额用尽或订阅过期 | 使用 `Retry-After` 中指定的时间。如果未指定，则首次为 10 分钟，此后每次再次被拒绝时翻倍，最长为 6 小时。 |

- 如果提供商指定的时间更长，网关最多采用 24 小时。
- [工作区配置](/zh-Hans/guide/gateway/configuration)中的 `Health.KeyCooldown` 可更改上述 1 分钟的时长。首次因 `exhausted` 被封禁的时长为此值的 10 倍。
- 其他类型的 403 仅拒绝当前请求，不会封禁密钥。
- 请求成功后，封禁即解除。充值或续订后，使用相同的名称[重新保存提供商密钥](/zh-Hans/guide/gateway/providers#rotate)即可立即解除封禁。

### 查看健康状态

要查看健康状态，请打开**提供商**。使用 CLI 时，请运行 `provider.list`：`Status` 的值为 `healthy`（健康）、`unhealthy`（不健康）、`stale`（过去一小时内没有结果）或 `unknown`（未知）。

## 后续步骤

- [策略和预算](/zh-Hans/guide/gateway/policies)介绍如何限制谁可以使用路由。
- [虚拟密钥](/zh-Hans/guide/gateway/virtual-keys)介绍如何为应用程序授予访问权限。
