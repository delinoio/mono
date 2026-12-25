# 用量和费用

网关会记录每个真实请求的令牌数和费用。这些记录用于预算管理、报表生成以及与提供商的账单进行核对。模拟请求不会被记录。

金额以微美元为单位：1 美元等于 1000000 微美元。网关负责计算和比较费用，不会向提供商付款，也不会向你开具账单。

## 查看费用

在控制台中，打开**用量**。**明细**选项卡显示某一时间段内的总费用、令牌数和请求数，以及各组所占的比例。**用量记录**选项卡中，每个请求占一行。时间以你的本地时区显示。

使用 CLI 时，`usage.get` 返回汇总数据，`usage.list` 返回用量记录：

```bash
printf '%s\n' '{
  "From": "2027-01-01T00:00:00Z",
  "To": "2027-02-01T00:00:00Z",
  "GroupBy": "model"
}' | delino-gateway rpc usage.get --input - --json |
  jq '.Groups | map_values({Requests, Tokens, MicroUSD, Unpriced})'
```

时间范围包含 `From`，不包含 `To`。你需要具备 `view` 权限。

### 分组和筛选 {#group}

`GroupBy` 接受 `workspace`、`user`、`team`、`customer`、`key`、`providerkey`、`model`、`alias`、`provider`、`account`、`run` 和 `tag:<name>`。例如，`tag:project` 按 [`X-Delino-Gateway-Tags` 请求头](/zh-Hans/guide/gateway/applications#labels)中的 `project` 标签分组。没有对应值的记录会归入名称为空的组。控制台将该组显示为 `unknown`。

以下筛选条件适用于这两个操作：`Provider`、`Account`、`ProviderKey`、`Key`、`Customer`、`Model`、`Alias`、`Run`、`Team`、`User` 和 `Tags`。`Tags` 是一个对象，记录必须匹配其中的所有值。

## 费用的计算方式 {#basis}

网关使用请求执行时有效的价格。之后的价格变动不会影响已有记录。记录的 `Basis` 字段表明金额的来源：

| 计费依据    | 含义                                                                  |
| ----------- | --------------------------------------------------------------------- |
| `measured`  | 提供商报告的令牌数乘以路由价格。                                      |
| `provider`  | 提供商报告了费用（例如 OpenRouter），或有人手动结算了该请求。         |
| `estimated` | 提供商未报告令牌数。网关使用了请求前自行估算的费用。                  |
| `free`      | 该路由免费。                                                          |
| `unknown`   | 缺少价格或用量数据。`Unpriced` 统计这类请求的数量，其费用不计入总额。 |

估算时，每个输入令牌按 4 字节计算，输出令牌最多按 256 个计算，因此对于较长的回答，估算费用可能远低于实际费用。兼容 OpenAI 的流式响应仅在请求明确要求时才会报告令牌数。请在每个流式聊天请求中发送以下字段：

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

输入和输出令牌数包括缓存令牌和推理令牌。如果路由未设置 `CachedUSD` 或 `ReasoningUSD`，网关将按常规价格计算相应令牌的费用。

## 结算费用不确定的请求 {#settle}

如果网关无法确定请求的最终费用，该请求就处于未结算状态。可能的原因包括连接中断、请求发出后超时、流式传输被取消、响应被拦截或网关进程停止。此时，请求的状态为 `uncertain`，其在所有预算中的预留额度都会保留。

1. 在控制台中，打开**请求**，并选择**未结算**筛选条件。使用 CLI 时，运行以下命令：

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. 在提供商的用量记录中找到该请求。不要假定中断的请求不会产生费用。
3. 在**用量**中，选择**结算请求**。输入请求 ID 和已核实的费用（以美元为单位）。使用 CLI 时，`ChargeUSD` 是十进制数字字符串，`Input` 和 `Output` 是可选的令牌数：

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

请求状态会变为 `reconciled`。费用计入请求开始时所在的预算周期。只有在提供商确认未收费时，才输入 `0`。

## 与提供商账单核对 {#statements}

对账单记录提供商在某一时间段内向某个账户收取的金额。网关会显示该金额与自身记录的金额之间的差额。

1. 查找账户名称：打开**用量记录**选项卡，或使用 `usage.list`。账户名称的格式为 `<provider>/<account>`。如果提供商密钥未设置 `Account`，则第二部分为密钥名称。
2. 在**账单核对**选项卡中，选择**录入对账单**。使用 CLI 时，运行以下命令：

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

3. 如需再次查看核对结果，请选择**核对对账单**，或使用 `billing.get` 并指定相同的账户、提供商、时间段和币种。

`DeltaMicroUSD` 是对账单金额减去网关记录的金额。如果差额为正，请检查是否存在未经过网关的请求、未计价的请求或错误的价格。仅支持 `USD` 币种。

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

| 字段              | 值                                                                          |
| ----------------- | --------------------------------------------------------------------------- |
| `Provider`        | 工作区中基础 URL 为 `https://api.openai.com` 的提供商。                     |
| `Account`         | 提供商密钥的 `Account` 值或密钥名称。                                       |
| `Project`         | OpenAI 项目 ID。请使用仅供此账户使用的项目。                                |
| `TokenEnv`        | 存储 OpenAI 管理员密钥的环境变量名称。名称必须以 `STORE_` 开头。            |
| `Days`            | 要读取的完整 UTC 日数，范围为 1 至 31。`USAGE_TTL` 必须比该时长至少多一天。 |
| `IntervalMinutes` | 两次读取同一天数据之间的最短间隔，范围为 15 至 1440 分钟。                  |

工作区中所有具备 `view` 权限的人都可以查看整个项目的费用。

查询单个 UTC 日时，`billing.get` 还会返回 `Sync`。如果最近一次尝试读取后尚未成功读取数据，`Sync.Failed` 就为 `true`。此时会保留上一次正确的对账单。后续读取可能会覆盖你为同一天手动录入的对账单。

## 数据保留

网关将用量记录保留 365 天，将请求详情保留 30 天。未结算的请求会一直保留，直到你完成结算。可以通过 [`USAGE_TTL` 和 `REQUEST_TTL`](/zh-Hans/guide/gateway/settings) 设置更改这些保留期限。

## 后续步骤

- [策略和预算](/zh-Hans/guide/gateway/policies)介绍如何在达到预算上限时阻止请求。
- [请求和监控](/zh-Hans/guide/gateway/monitoring)介绍如何在预算用尽前发送通知。
