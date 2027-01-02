# 用量和费用

网关会记录每个实际请求的 Token 数和费用。这些记录用于预算、报告以及与提供商发票核对。模拟请求不会被记录。

金额以微美元为单位：1 美元等于 1000000 微美元。网关负责计算和核对费用，不会向提供商付款，也不会向您开具发票。

## 查看费用

在控制台中，打开**用量**。**明细**选项卡显示指定时段内的总费用、Token 数、请求数以及各组的占比。**用量记录**选项卡中每个请求占一行。时间以您的本地时区显示。

在**明细**中，如果某个分组内所有请求的依据都是 `unknown`，该分组会显示**未定价**而不是 `$0.00`。同时包含未定价请求和已定价请求的分组会标记为部分统计；只要存在未定价请求，**总支出**也会标记为部分统计。在**请求**中，请求追踪会在请求结算前显示**未结算**而不是费用。

使用 CLI 时，`usage.get` 返回汇总数据，`usage.list` 返回各条记录：

```bash
printf '%s\n' '{
  "From": "2027-01-01T00:00:00Z",
  "To": "2027-02-01T00:00:00Z",
  "GroupBy": "model"
}' | delino-gateway rpc usage.get --input - --json |
  jq '.Groups | map_values({Requests, Tokens, MicroUSD, Unpriced})'
```

时间范围包含 `From`，不包含 `To`。您需要具备 `view` 权限。

### 分组和筛选 {#group}

`GroupBy` 支持 `workspace`、`user`、`team`、`customer`、`key`、`providerkey`、`model`、`alias`、`provider`、`account`、`run` 和 `tag:<name>`。例如，`tag:project` 按 [`X-Delino-Gateway-Tags` 请求头](/zh-Hans/guide/gateway/applications#labels)中的 `project` 标签分组。缺少对应值的记录会归入名称为空的组。控制台将该组显示为 **未记录**。

这两个操作都支持以下筛选条件：`Provider`、`Account`、`ProviderKey`、`Key`、`Customer`、`Model`、`Alias`、`Run`、`Team`、`User` 和 `Tags`。`Tags` 是一个对象，记录必须匹配其中的所有值。

## 费用的计算方式 {#basis}

网关使用请求执行时生效的价格。后续的价格变动不会影响历史记录。记录的 `Basis` 字段表示金额的来源：

| 依据        | 含义                                                                        |
| ----------- | --------------------------------------------------------------------------- |
| `measured`  | 提供商返回的 Token 数乘以路由价格。                                         |
| `provider`  | 提供商直接返回了费用（例如 OpenRouter），或有人手动结算了该请求。           |
| `estimated` | 对于非流式响应，提供商未返回 Token 数。网关使用了发送请求前自行估算的费用。 |
| `free`      | 该路由免费。                                                                |
| `unknown`   | 缺少价格或用量数据。`Unpriced` 统计此类请求的数量，其费用不计入总额。       |

估算输入 Token 数量时，使用路由的 `BytesPerToken`（默认每个 Token 4 字节）。估算输出 Token 数量时，取路由的 `ExpectedOutput`（默认 256 个 Token）与操作的输出上限中的较小值。如果操作支持，可以在请求中指定输出上限。对于较长的回答，估算费用可能远低于实际费用。兼容 OpenAI 的流式接口仅在请求明确要求时才会返回 Token 数。请在每个流式聊天请求中发送以下字段：

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

在高于 0.6.4 的版本中，对于已完成但未返回 Token 数的流式响应，网关不会进行估算。除非该路由免费，否则请求会保持[未结算](#settle)状态，在您结算之前，其依据为 `unknown`。对于 Gemini `:streamGenerateContent` JSON 数组流，当数组以结束原因或拦截原因结尾且不包含错误元素时，网关会根据最后一个累计 `usageMetadata` 摘要结算用量。

输入和输出 Token 数包含缓存 Token 和推理 Token。`CacheWrite` 是提供商写入缓存的 Token 数。如果路由和[模型目录](/zh-Hans/guide/gateway/providers#models)都没有 `CachedUSD` 或 `CacheWriteUSD`，网关会对相应的 Token 使用常规输入价格。[Anthropic 缓存写入](/zh-Hans/guide/gateway/routing#price-tiers)除外：其价格更高，并按缓存有效期计算。如果没有 `ReasoningUSD`，则使用输出价格。

对于订阅，费用是按标价计算的用量价值，而不是提供商收取的费用。[自有账号池](/zh-Hans/guide/gateway/account-pools#usage)介绍如何将其与套餐费用进行比较。

## 结算费用不确定的请求 {#settle}

如果网关无法确定请求的最终费用，该请求就处于未结算状态。可能的原因包括连接中断、请求发出后超时、流式传输被取消、响应被拦截或网关进程停止。由于上述原因时，请求的状态为 `uncertain`。在高于 0.6.4 的版本中，非免费路由上未返回 Token 数的已完成流式响应，以及尚未记录用量的[批处理任务](/zh-Hans/guide/gateway/inference-api#resources)，虽然请求并未失败，也处于未结算状态。在高于 0.7.4 的版本中，非免费路由上的[后台响应](/zh-Hans/guide/gateway/inference-api#resources)在通过读取或取消报告用量之前，也处于未结算状态。未结算的请求在所有预算中保留其预留额度。

1. 在控制台中，打开**请求**，然后选择**未结算**筛选条件。使用 CLI 时，运行：

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. 在提供商的用量记录中找到该请求。不要假定中断的请求不会产生费用。
3. 在**用量**中，选择**结算请求**。输入请求 ID 和已核实的美元费用。使用 CLI 时，`ChargeUSD` 为十进制数字字符串，`Input` 和 `Output` 为可选的 Token 数：

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

请求状态会变为 `reconciled`。费用计入请求开始时所在的预算周期。只有在提供商确认未收取任何费用时，才可输入 `0`。

## 与提供商发票核对 {#statements}

对账单记录提供商在一个时段内向一个账号收取的金额。网关会显示该金额与自身记录金额之间的差额。

1. 查找账号名称：打开**用量记录**选项卡，或使用 `usage.list`。账号名称的格式为 `<provider>/<account>`。如果提供商密钥未设置 `Account`，则第二部分为密钥名称。
2. 在**账单对账**选项卡中，选择**录入账单**。使用 CLI 时，运行：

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

3. 如需再次查看核对结果，请选择**比对账单**，或使用 `billing.get` 并指定相同的账号、提供商、时段和币种。

`DeltaMicroUSD` 为对账单金额减去网关记录的金额。如果差额为正，请检查是否存在未经过网关的请求、未定价的请求或错误的价格。仅支持 `USD` 币种。

### 每日导入 OpenAI 费用 {#openai-billing}

网关可以读取 OpenAI 项目的每日费用，并将其录入为对账单。运维人员需在每个网关进程上设置 `OPENAI_BILLING`：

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

| 字段              | 值                                                                           |
| ----------------- | ---------------------------------------------------------------------------- |
| `Provider`        | 工作区中基础 URL 为 `https://api.openai.com` 的提供商。                      |
| `Account`         | 提供商密钥的 `Account` 值或密钥名称。                                        |
| `Project`         | OpenAI 项目 ID。请使用仅供该账号使用的项目。                                 |
| `TokenEnv`        | 存储 OpenAI 管理员密钥的环境变量名称。名称必须以 `STORE_` 开头。             |
| `Days`            | 要读取的完整 UTC 天数，范围为 1 至 31 天。`USAGE_TTL` 必须比此值至少多一天。 |
| `IntervalMinutes` | 两次读取同一天数据之间的最短间隔，范围为 15 至 1440 分钟。                   |

工作区中拥有 `view` 权限的所有人都可以查看整个项目的费用。

查询单个 UTC 日的数据时，`billing.get` 还会返回 `Sync`。在最近一次尝试之后尚未成功读取时，`Sync.Failed` 为 `true`。此时会保留上次成功读取的对账单。后续读取可能会替换您为同一天手动录入的对账单。

## 数据保留期限

网关将用量记录保留 365 天，将请求详情保留 30 天。未结算的请求会一直保留到您完成结算为止。可通过 [`USAGE_TTL` 和 `REQUEST_TTL`](/zh-Hans/guide/gateway/settings) 设置更改这些保留期限。

## 后续步骤

- [策略和预算](/zh-Hans/guide/gateway/policies)介绍如何在达到预算时停止请求。
- [请求与监控](/zh-Hans/guide/gateway/monitoring)介绍如何在预算用尽前发送通知。
