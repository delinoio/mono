# 提供商和密钥

提供商是上游 API 端点。提供商密钥是您在该提供商处的账号的凭据。应用程序永远不会收到提供商密钥。

要更改提供商和提供商密钥，您需要拥有工作区的 `manage_keys` 权限。[所有者和管理员角色](/zh-Hans/guide/gateway/access#roles)拥有此权限。

**警告：** 调用真实提供商可能会产生由该提供商收取的费用。将应用程序路由到它之前，请先设置[限额](/zh-Hans/guide/gateway/policies)。

## 在控制台中添加提供商

1. 打开**提供商**，选择**预设目录**选项卡。
2. 搜索提供商。有默认配置的提供商会显示其基础 URL 和**使用预设**按钮。对于其他条目，选择**手动设置**。
3. 检查各项值，必要时进行更改：

   | 字段                            | 含义                                                                                                          |
   | ------------------------------- | ------------------------------------------------------------------------------------------------------------- |
   | **名称**                        | 路由使用的名称。不能包含 `/`。                                                                                |
   | **基础 URL**                    | API 的源地址，不含操作路径。例如 `https://api.openai.com`。                                                   |
   | **自托管提供商**                | 将提供商标记为本地提供商。只有[仅限本地的别名](/zh-Hans/guide/gateway/routing#local-only)和策略会检查此设置。 |
   | **要求提供商密钥**              | 拒绝没有提供商密钥的路由。                                                                                    |
   | **允许的 API 路径，以逗号分隔** | 网关可以向此提供商发送的操作。                                                                                |

4. 选择**添加提供商**。

预设只是一组建议值。不代表您的账号可以使用该 API。价格由[模型目录](#models)提供。

类型为 `subscription` 的预设适用于固定费用的套餐。对于这类套餐，请先阅读提供商的规则，然后按照[自有账号池](/zh-Hans/guide/gateway/account-pools)中的说明操作。这些预设需要高于 0.3.0 的版本。

控制台只能添加名称尚未使用的提供商。如果名称已存在，控制台会显示**该提供商已存在。请使用新名称。**要更改提供商，请使用 CLI。

## 使用 CLI 添加提供商

1. 查找默认配置：

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, Kind, BaseURL, RequiresKey, Operations, Auth, SessionHeader, ForwardUserAgent, KeyURL}'
   ```

   如果 `Auth`、`SessionHeader` 或 `ForwardUserAgent` 有值，请一并复制。`KeyURL` 是创建密钥的页面。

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

`provider.set` 会替换整个提供商配置。设置 `"CreateOnly": true` 后，如果名称已存在，操作就会被拒绝。更改提供商时，请省略 `CreateOnly` 并重新发送所有字段。只要提供商仍有提供商密钥，就无法更改 `BaseURL`。请先吊销其密钥，或使用新名称添加提供商。

### 提供商字段 {#fields}

| 字段               | 默认值            | 含义                                                                                                                      |
| ------------------ | ----------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `Name`             | 必填              | 名称最长为 512 字节，不能包含 `/`。                                                                                       |
| `BaseURL`          | 必填              | HTTPS 源地址，可带路径前缀。不能包含用户名、查询字符串或片段。                                                            |
| `RequiresKey`      | `false`           | 拒绝没有提供商密钥的路由。                                                                                                |
| `Operations`       | 仅限聊天补全      | 允许的[操作路径](/zh-Hans/guide/gateway/inference-api#operations)。如果省略此字段，则只有 `/v1/chat/completions` 可用。   |
| `Local`            | `false`           | 请求始终留在您自己的系统内。请先确认提供商在哪里处理请求，再设置此字段。                                                  |
| `Limits`           | 无                | 工作区向此提供商发送的所有请求的[限额](/zh-Hans/guide/gateway/policies#limits)。                                          |
| `Auth`             | 原生 API 的请求头 | 设为 `bearer` 时，对所有操作都以 Bearer 令牌的形式发送密钥。                                                              |
| `SessionHeader`    | 无                | 设为 `x-opencode-session` 时，会发送[会话](/zh-Hans/guide/gateway/routing#sessions)的化名标识符。OpenCode Go 需要此设置。 |
| `ForwardUserAgent` | `false`           | 将客户端的 `User-Agent` 发送给提供商。                                                                                    |
| `Mock`             | `false`           | 创建[模拟提供商](#mock)。它没有 `BaseURL`，也没有密钥。                                                                   |
| `Steps`            | 无                | 模拟提供商按脚本返回的响应。                                                                                              |

仅 `localhost` 和回环 IP 地址支持明文 HTTP，例如在网关主机上运行的 Ollama、LM Studio 或 vLLM。在容器中，回环地址指向容器本身。

编写 Gemini 操作路径时，请使用字面文本 `{model}`，例如 `/v1beta/models/{model}:generateContent`。

网关通过原生 API 的请求头发送提供商密钥：`/v1/messages` 使用 `X-Api-Key`，Gemini 路径使用 `X-Goog-Api-Key`，所有其他路径使用 `Authorization: Bearer`。设置 `"Auth": "bearer"` 后，所有路径都使用 `Authorization: Bearer`。网关不支持签名请求等其他身份验证方案。

## 添加提供商密钥 {#keys}

在控制台中，打开**提供商密钥**，选择 **+ 保存提供商密钥**。输入提供商名称、密钥名称和机密，然后选择**保存提供商密钥**。

使用 CLI 时，通过标准输入发送机密：

```bash
read -rs -p 'Provider key: ' secret
printf '%s' "$secret" |
  jq -Rs '{Name: "service", Provider: "openai", Secret: .}' |
  delino-gateway rpc credential.set --input -
unset secret
```

网关使用安装实例密钥加密该机密。此后，任何命令或页面都不会再显示该机密。

### 限制提供商密钥的使用 {#restrict}

| 字段         | 含义                                                                                                                                    |
| ------------ | --------------------------------------------------------------------------------------------------------------------------------------- |
| `Account`    | 上游账号的名称。在用量统计中，`Account` 相同的密钥视为属于同一个账号。此名称之后无法更改。                                              |
| `QuotaGroup` | 共享同一上游配额的一组密钥的名称。                                                                                                      |
| `Users`      | 用户和服务账号的 ID，其虚拟密钥可以使用此密钥。                                                                                         |
| `Keys`       | 可以使用此密钥的虚拟密钥 ID。                                                                                                           |
| `Models`     | 此密钥可以调用的上游模型。                                                                                                              |
| `Limits`     | 此密钥的[限额](/zh-Hans/guide/gateway/policies#limits)。                                                                                |
| `OwnAccount` | `true` 表示您声明该账号属于您。此后只有您自己的虚拟密钥可以使用此密钥。请参阅[自有账号池](/zh-Hans/guide/gateway/account-pools#rules)。 |
| `Endpoints`  | 同一主机上接受此密钥的其他提供商，例如用于另一种 API 格式。它们共用同一配额。                                                           |

省略列表表示不增加限制。空列表表示一律不允许。

### 使用密钥存储 {#secret-reference}

网关可以从 Vault、Infisical、AWS Secrets Manager、Google Secret Manager 或 Azure Key Vault 读取提供商密钥。运维人员在 [`SECRET_STORES` 设置](/zh-Hans/guide/gateway/settings#secret-stores)中注册密钥。之后，发送其引用名称来代替机密本身：

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

网关会在每次请求时读取密钥存储。如果存储没有响应，网关不会使用旧值。它会在 30 秒内跳过使用此密钥的路由，如果别名还有其他路由，则尝试其他路由。

### 轮换提供商密钥 {#rotate}

1. 在提供商处创建新密钥。
2. 使用相同的名称和提供商保存新机密。在控制台中，选择密钥所在行的**轮换**。原有限制保持不变，新请求会立即使用新机密。
3. 在提供商处吊销旧密钥。

### 吊销提供商密钥 {#revoke}

在控制台中，选择**吊销**。使用 CLI 时，运行以下命令：

```bash
printf '%s\n' '{"Name":"service"}' |
  delino-gateway rpc credential.revoke --input -
```

**警告：** 此命令还会移除所有使用该密钥的路由。如果某个别名没有其他路由，该别名也会被删除。如果之后保存了同名密钥，则必须重新绑定路由。

## 模型目录和价格 {#models}

工作区的模型目录保存模型的上下文大小、价格、功能和停用日期。如果路由未指定这些值，网关就会使用目录中的值。

对于每个值，网关会使用以下来源中第一个提供该值的来源：

1. **您设置的值：** 您在控制台中或使用 `model.set` 设置的值。
2. **提供商：** 网关每天读取一次提供商的模型列表，在您保存新的提供商密钥后不久也会读取。提供商的 `Operations` 必须包含 `/v1/models`。
3. **models.dev：** [models.dev](https://models.dev) 的公开目录包含价格、上下文大小和功能。如果提供商的基础 URL 与某个预设相同，网关就会使用该目录。

网关每天最多下载一次 models.dev 的目录。该请求不包含有关您的安装实例的任何数据。如果无法访问互联网，网关会使用其发布版本中附带的副本。您可以通过 [`MODELS_DEV_URL` 设置](/zh-Hans/guide/gateway/settings)选择镜像或停止下载。每日更新需要高于 0.3.0 的版本。

要立即读取提供商的模型列表，请打开**模型**并选择**同步模型**，或使用 CLI：

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- 同步时，网关使用 Bearer 令牌读取 `<BaseURL>/v1/models`，并要求返回 OpenAI 格式的列表。不支持 Anthropic 和 Gemini 的原生模型列表。
- 大多数提供商只返回模型 ID。OpenRouter 还会返回价格、上下文大小和功能。对于 models.dev 中收录的提供商，网关会补充这些值。对于其他提供商，请将这些值添加到模型或路由中。
- 如果您手动启动的同步失败，网关会将该提供商的所有模型标记为已过期，并以 `stale_model` 为由拒绝指向这些模型的路由。请解决问题后重新同步。不在目录中的模型不受影响。如果每日同步失败，则继续使用最近一次的列表。
- 每日同步绝不会使用带有 `Users` 或 `Keys` 限制的共享提供商密钥。如果某个提供商只有这类密钥，请自行启动同步。

要添加或更正各项值，请选择 **+ 更新模型**，或使用 CLI。价格以每个 Token 的美元费用表示，格式为十进制字符串。例如，每百万个 Token 2.50 美元应写为 `0.0000025`。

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

您还可以设置 `CachedUSD`、`CacheWriteUSD` 和 [`Tiers`](/zh-Hans/guide/gateway/routing#price-tiers)。如果您设置了 `InputUSD`，其他来源的缓存价格将不再适用，因此请同时设置缓存价格。即使后续同步返回了不同的值，您设置的值也会保留。要恢复为下一个来源的值，请在 `Clear` 中指定字段名称：

```bash
printf '%s\n' '{"Provider":"openai","ID":"<upstream-model>","Clear":["InputUSD"]}' |
  delino-gateway rpc model.set --input -
```

`model.list` 在 `Fields` 中显示各项值的来源，在 `Hidden` 中显示当前未使用的值。此功能需要高于 0.3.0 的版本。

### 审核大幅价格变更 {#price-review}

同步时，模型的首个价格和小幅价格变更会立即生效。如果变更会使价格变为零、涨到原来的 4 倍以上或降到原来的四分之一以下，则会等待您的决定。在此之前，当前价格继续有效。

在控制台中，打开**模型**。如果有变更等待处理，**待审核的价格变更** 表格会显示每一百万 Token 的当前价格和新价格。请将新价格与提供商的价格页面进行比较，然后选择 **接受** 或 **保留当前价格**。

使用 CLI：

```bash
delino-gateway rpc model.review --json |
  jq '.[] | {Provider, Model, Current, Proposed, Source, Proposal}'
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "Proposal": "<proposal>",
  "Decision": "accept"
}' | delino-gateway rpc model.resolve --input -
```

- 选择 `keep` 后，只有当新价格再次变化时，网关才会重新询问。
- 如果新价格在您读取后发生了变化，命令会失败并返回错误码 `already_exists`。请重新读取列表。
- 您自己设置的价格会立即生效，审核也随之结束。

### 价格为零 {#zero-prices}

网关绝不会因为目录中的价格为零而将路由标记为免费。

- 对于类型为 `subscription` 的预设，来自 models.dev 的零价格是已知价格。请求可以正常执行，并计入 Token 和请求限额，但不计入预算。
- 对于类型为 `metered` 的预设，来自 models.dev 的首个价格为零也可能意味着缺少价格。此时价格仍为未知，网关会拒绝该路由。如果模型是免费的，请在路由上设置 `Free`。

### 模型停用 {#retirement}

模型可以设置停用日期和替代模型。从停用日期起，网关会以 `retired_model` 为由拒绝使用该模型。

打开**即将停用**选项卡，或使用 `model.retirements` 并传入 `{"Days":90}`。结果会显示使用各模型的别名、过去 30 天的请求，以及两个独立的密钥列表：`RecentKeys` 表示过去 30 天内调用过该模型的密钥（包括已吊销的密钥），`PotentialKeys` 表示当前静态授权允许使用已配置路由的有效密钥。[告警规则](/zh-Hans/guide/gateway/monitoring#alerts)可以在停用日期之前发送 Webhook 通知。

## 使用模拟提供商 {#mock}

模拟提供商按脚本返回响应。可用于测试、演示和检查回退行为。

如果未设置步骤，它会返回内容为 `Mock` 的聊天补全响应，或以流式方式返回相同的内容。对于 Anthropic 和 Gemini 格式，请提供相应格式的响应体。

以下提供商在首次请求时失败，之后的请求均成功：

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

每次请求都会执行下一个步骤。执行完最后一个步骤后，提供商会重复执行该步骤。重新保存提供商后，它会从第一个步骤重新开始。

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

如果提供商仍有路由或提供商密钥，就无法删除它。请先删除其别名或路由，吊销其密钥，然后在**提供商**中将其删除，或使用 `provider.delete` 并传入 `{"Name":"<provider>"}`。

## 后续步骤

- 通过[别名与路由](/zh-Hans/guide/gateway/routing)让应用程序可以使用该提供商。
- [自有账号池](/zh-Hans/guide/gateway/account-pools)介绍如何用一条命令连接多个订阅。
