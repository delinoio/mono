# 提供商和密钥

提供商是上游 API 端点。提供商密钥是你在该提供商处的账户凭据。应用程序永远不会收到提供商密钥。

要更改提供商和提供商密钥，你需要拥有工作区的 `manage_keys` 权限。[所有者和管理员角色](/zh-Hans/guide/gateway/access#roles)拥有此权限。

**警告：** 调用真实提供商可能会产生由该提供商收取的费用。将应用程序的请求路由到该提供商之前，请先设置[限额](/zh-Hans/guide/gateway/policies)。

## 在控制台中添加提供商

1. 打开**提供商**，选择**预设目录**选项卡。
2. 搜索提供商。有默认配置的提供商会显示其基础 URL 和**使用预设**按钮。对于其他条目，请选择**手动设置**。
3. 检查各字段的值，并根据需要进行更改：

   | 字段                            | 含义                                                                                                        |
   | ------------------------------- | ----------------------------------------------------------------------------------------------------------- |
   | **名称**                        | 路由使用的名称。不能包含 `/`。                                                                              |
   | **基础 URL**                    | API 源地址，不含操作路径。例如 `https://api.openai.com`。                                                   |
   | **自托管提供商**                | 将提供商标记为本地提供商。只有[仅限本地的别名](/zh-Hans/guide/gateway/routing#local-only)和策略使用此标记。 |
   | **要求提供商密钥**              | 拒绝没有提供商密钥的路由。                                                                                  |
   | **允许的 API 路径，以逗号分隔** | 网关可以发送到此提供商的操作。                                                                              |

4. 选择**添加提供商**。

预设只是一组建议值。它不能证明你的账户可以使用该 API，也不包含任何价格信息。

控制台只能添加使用新名称的提供商。如果名称已存在，控制台会显示 `That provider already exists. Choose a new name.`。要更改提供商，请使用 CLI。

## 使用 CLI 添加提供商

1. 查找默认配置：

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, BaseURL, RequiresKey, Operations}'
   ```

2. 注册提供商：

   ```bash
   printf '%s\n' '{
     "Name": "openai",
     "BaseURL": "https://api.openai.com",
     "RequiresKey": true,
     "Operations": ["/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/models"],
     "CreateOnly": true
   }' | delino-gateway rpc provider.set --input -
   ```

`provider.set` 会替换提供商的完整配置。设置 `"CreateOnly": true` 后，它会拒绝已存在的名称。更改提供商时，请省略 `CreateOnly` 并重新发送所有字段。只要提供商还有提供商密钥，就不能更改 `BaseURL`。请先撤销其密钥，或使用新名称添加提供商。

### 提供商字段 {#fields}

| 字段          | 默认值     | 含义                                                                                                                |
| ------------- | ---------- | ------------------------------------------------------------------------------------------------------------------- |
| `Name`        | 必填       | 名称最长为 512 字节，不能包含 `/`。                                                                                 |
| `BaseURL`     | 必填       | HTTPS 源地址，可带路径前缀。不能包含用户名、查询字符串或片段。                                                      |
| `RequiresKey` | `false`    | 拒绝没有提供商密钥的路由。                                                                                          |
| `Operations`  | 仅聊天补全 | 允许的[操作路径](/zh-Hans/guide/gateway/inference-api#operations)。省略此字段时，只有 `/v1/chat/completions` 可用。 |
| `Local`       | `false`    | 请求仅在你自己的系统上处理。请先确认提供商在何处处理请求，再设置此字段。                                            |
| `Limits`      | 无         | 工作区向此提供商发送的所有请求的[限额](/zh-Hans/guide/gateway/policies#limits)。                                    |
| `Mock`        | `false`    | 创建[模拟提供商](#mock)。它没有 `BaseURL`，也没有密钥。                                                             |
| `Steps`       | 无         | 模拟提供商按脚本返回的响应。                                                                                        |

只有 `localhost` 和环回 IP 地址支持明文 HTTP，例如在网关主机上运行的 Ollama、LM Studio 或 vLLM。在容器中，环回地址指向容器本身。

编写 Gemini 操作路径时，请原样写入 `{model}`，例如 `/v1beta/models/{model}:generateContent`。

网关通过原生 API 的请求头发送提供商密钥：`/v1/messages` 使用 `X-Api-Key`，Gemini 路径使用 `X-Goog-Api-Key`，所有其他路径使用 `Authorization: Bearer`。网关不支持其他身份验证方案，例如签名请求。

## 添加提供商密钥 {#keys}

在控制台中，打开**提供商密钥**，选择 **+ 保存提供商密钥**。输入提供商名称、密钥名称和密钥值，然后选择**保存提供商密钥**。

使用 CLI 时，请通过标准输入传递密钥值：

```bash
read -rs -p 'Provider key: ' secret
printf '%s' "$secret" |
  jq -Rs '{Name: "service", Provider: "openai", Secret: .}' |
  delino-gateway rpc credential.set --input -
unset secret
```

网关使用安装密钥加密密钥值。此后，任何命令或页面都不会再显示该值。

### 限制提供商密钥的使用 {#restrict}

| 字段         | 含义                                                                                      |
| ------------ | ----------------------------------------------------------------------------------------- |
| `Account`    | 上游账户的名称。在用量统计中，具有相同 `Account` 的密钥计为一个账户。此字段以后不能更改。 |
| `QuotaGroup` | 共享同一上游配额的一组密钥的名称。                                                        |
| `Users`      | 其虚拟密钥可以使用此密钥的用户和服务账户的 ID。                                           |
| `Keys`       | 可以使用此密钥的虚拟密钥的 ID。                                                           |
| `Models`     | 此密钥可以调用的上游模型。                                                                |
| `Limits`     | 此密钥的[限额](/zh-Hans/guide/gateway/policies#limits)。                                  |

省略列表表示不添加相应限制。空列表表示全部不允许。

### 使用机密存储服务 {#secret-reference}

网关可以从 Vault、Infisical、AWS Secrets Manager、Google Secret Manager 或 Azure Key Vault 读取提供商密钥。运维人员先在 [`SECRET_STORES` 设置](/zh-Hans/guide/gateway/settings#secret-stores)中注册机密。然后发送机密的引用名称，而不是密钥值：

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

网关在处理每个请求时都会读取机密存储服务。如果存储服务没有响应，网关不会使用旧值。它会在 30 秒内跳过使用此密钥的路由，如果别名还有其他路由，则尝试其他路由。

### 轮换提供商密钥 {#rotate}

1. 在提供商处创建新密钥。
2. 使用相同的名称和提供商保存新密钥。在控制台中，选择该密钥所在行的**轮换**。原有的限制保持不变，新请求会立即使用新的密钥值。
3. 在提供商处撤销旧密钥。

### 撤销提供商密钥 {#revoke}

在控制台中，选择**撤销**。使用 CLI 时，运行以下命令：

```bash
printf '%s\n' '{"Name":"service"}' |
  delino-gateway rpc credential.revoke --input -
```

**警告：** 此命令还会移除使用该密钥的所有路由。没有其他路由的别名会被删除。如果以后保存同名密钥，必须重新绑定路由。

## 同步模型目录 {#models}

工作区的模型目录保存模型的上下文大小、价格、功能和退役日期。如果路由未指定这些值，网关会使用目录中的值。

要读取提供商的模型列表，请打开**模型**并选择**同步模型**，或使用 CLI：

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- 同步时，网关使用 Bearer 令牌读取 `<BaseURL>/v1/models`，并要求返回 OpenAI 格式的列表。不支持 Anthropic 和 Gemini 的原生模型列表。
- 大多数提供商只返回模型 ID。OpenRouter 还会返回价格、上下文大小和功能。对于其他提供商，请将这些值添加到模型或路由中。
- 如果同步失败，网关会将该提供商的所有模型标记为已过期，并以 `stale_model` 为由拒绝指向这些模型的路由。请修正问题并重新同步。目录中没有的模型不受影响。

要添加或修正这些值，请选择 **+ 更新模型**，或使用 CLI。价格以美元/词元为单位，使用十进制字符串表示。例如，每百万词元 2.50 美元应写为 `0.0000025`。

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

### 模型退役 {#retirement}

模型可以设置退役日期和替代模型。从退役日期起，网关会以 `retired_model` 为由拒绝使用该模型。

打开**即将退役**选项卡，或使用 `model.retirements` 并传入 `{"Days":90}`。结果会显示使用每个模型的别名、可以调用该模型的密钥以及过去 30 天的请求。[告警规则](/zh-Hans/guide/gateway/monitoring#alerts)可以在退役日期之前发送 Webhook。

## 使用模拟提供商 {#mock}

模拟提供商按脚本返回响应。可用于测试、演示和检查回退行为。

如果没有设置步骤，它会返回内容为 `Mock` 的聊天补全响应，或以流式方式返回相同内容。对于 Anthropic 和 Gemini 格式，请提供相应格式的响应体。

以下提供商第一次请求失败，随后请求成功：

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

每个请求使用下一个步骤。执行完最后一个步骤后，提供商会重复该步骤。再次保存提供商后，它会从第一个步骤重新开始。

| 步骤字段      | 含义                                                             |
| ------------- | ---------------------------------------------------------------- |
| `Status`      | HTTP 状态码，范围为 200 到 599。默认为 200。                     |
| `Body`        | 响应体。                                                         |
| `ContentType` | 默认为 `application/json`。                                      |
| `Chunks`      | 用于流式响应的原始服务器发送事件列表。每个数据块必须以空行结尾。 |
| `Delay`       | 响应前的等待时间，单位为纳秒。                                   |
| `Ambiguous`   | 模拟发送请求后连接中断的情况。结果为 `uncertain`。               |

同一个别名不能同时包含模拟路由和真实路由。

## 删除提供商

如果提供商还有路由或提供商密钥，则无法删除。请先删除其别名或路由，撤销其密钥，然后在**提供商**中删除该提供商，或使用 `provider.delete` 并传入 `{"Name":"<provider>"}`。

## 后续步骤

- 通过[别名和路由](/zh-Hans/guide/gateway/routing)让应用程序能够使用提供商。
