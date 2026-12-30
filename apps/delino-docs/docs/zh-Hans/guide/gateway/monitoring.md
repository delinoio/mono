# 请求与监控

网关会记录每个请求的处理过程、每个模型的健康状态以及所有管理操作。它可以向您的系统发送告警。这些记录中绝不会存储请求的文本内容。

## 查看请求

在控制台中打开**请求**。列表提供**全部**、**失败**、**未结算**和**已缓存**筛选条件。选择一个请求即可查看各次尝试。要从应用日志中查找并打开请求，请选择**按 ID 查找**，然后输入该请求的 `X-Request-ID`。

使用 CLI：

```bash
printf '%s\n' '{"ID":"<request-id>"}' |
  delino-gateway rpc request.get --input - --json
```

| 字段                         | 含义                                                         |
| ---------------------------- | ------------------------------------------------------------ |
| `Alias`, `Provider`, `Model` | 请求的名称和选定的路由。                                     |
| `Status`                     | 见下表。                                                     |
| `Attempts`                   | 每次尝试所用的提供商密钥、状态、代码、耗时以及下一个提供商。 |
| `Attempts[].Reason`          | 选择该路由的原因：`eligible`、`session` 或路由规则的名称。   |
| `Events`                     | 执行了遮蔽或拦截操作的内容规则和工具规则。                   |
| `Estimated`, `MicroUSD`      | 预估费用和结算费用，单位为微美元。                           |
| `FirstMS`, `DurationMS`      | 首次输出耗时和总耗时。                                       |
| `Hit`, `Shadow`, `Mock`      | 分别表示响应来自缓存、请求是影子副本或提供商是模拟提供商。   |

| 状态                   | 含义                                                      |
| ---------------------- | --------------------------------------------------------- |
| `queued`, `running`    | 请求正在等待可用容量，或正在处理中。                      |
| `completed`            | 提供商已响应。                                            |
| `failed`               | 所有允许的尝试均失败。                                    |
| `denied`               | 网关拒绝了请求。没有提供商收到该请求。                    |
| `cancelled`, `expired` | 请求未经任何尝试便离开了队列。                            |
| `uncertain`            | 结果未知。[结算它](/zh-Hans/guide/gateway/usage#settle)。 |
| `reconciled`           | 已有人结算了结果不确定的请求。                            |

被拒绝的请求不会显示各条路由被拒绝的原因。要查看原因，请[模拟](/zh-Hans/guide/gateway/routing#simulate)同一请求。使用未知虚拟密钥或格式无效的请求不会出现在列表中。

## 监控模型的健康状态

打开**健康状态**。**服务健康状态**选项卡会为过去 30 天内有实际流量的每个提供商和模型组合显示一行，其中包含每天的可用性和故障事件。使用 CLI 时，请调用 `status.get`。

| 健康状态   | 含义                                   |
| ---------- | -------------------------------------- |
| `healthy`  | 上一次请求成功。                       |
| `degraded` | 上一次请求失败。有尚未解决的故障事件。 |
| `stale`    | 过去一小时内没有请求。                 |

这里只有服务器错误、连接中断和超时才计为失败。请求被拒绝或提供商密钥出现问题均不计为失败。

**健康状态**页面反映实际请求的结果。网关根据另外的规则决定是否停用某条路由，详见[健康状态与恢复](/zh-Hans/guide/gateway/routing#health)。**提供商**页面会显示该状态。

## 向 Webhook 发送告警 {#alerts}

1. 由运维人员在 [`WEBHOOKS` 设置](/zh-Hans/guide/gateway/settings#webhooks)中注册目标地址。
2. 在**健康状态**中选择 **+ 配置监控**，然后以 JSON 格式输入规则。使用 CLI：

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

此操作会替换所有规则和所有公开状态条目。请先使用 `monitor.get` 读取现有配置。您需要拥有 `manage` 权限。

| 类型         | `Threshold`                                                                                       |
| ------------ | ------------------------------------------------------------------------------------------------- |
| `budget`     | 预算百分比，最高为 100。适用于每项预算和每个预算窗口。                                            |
| `incident`   | 模型连续失败的次数。此规则会为每起故障发送一个事件。                                              |
| `retirement` | 距别名所用模型的停用日期还有多少天。                                                              |
| `anomaly`    | 大于 1 的倍数。将当前小时的数据与过去四周同一时段的数据进行比较。                                 |
| `pool`       | 账号池中无法响应的账号所占的百分比。使用 `"Metric": "depletion"` 时，为距账号池额度用尽的小时数。 |
| `credential` | 距提供商密钥到期的天数。当账号需要新密钥时，该规则也会发送事件。                                  |
| `renewal`    | 距结算周期结束的天数。每个周期发送一个事件。                                                      |

对于 `anomaly`，还需设置 `Dimension`（`workspace`、`key`、`provider` 或 `model`）和 `Metric`（`requests`、`tokens`、`cost` 或 `error_rate`）。如果没有前几周的数据，此规则不会发送任何告警。

`pool`、`credential` 和 `renewal` 类型用于监控您的[自有账号](/zh-Hans/guide/gateway/account-pools#alerts)，需要高于 0.4.0 的版本。

### 接收 Webhook {#receive}

网关会发送 HTTPS `POST` 请求，请求体为 JSON 格式：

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

- `X-Delino-Gateway-Signature` 由 `sha256=` 和十六进制编码的 HMAC-SHA256 值组成，该值使用 Webhook 密钥对原始请求体计算得出。解析或使用请求体之前，请先验证原始请求体的签名。
- 签名验证通过后，请使用已签名请求体中的 `ID` 字段对投递去重。`X-Delino-Gateway-Event-ID` 标头为路由和日志传递相同的值，但该标头不在签名覆盖范围内。请勿将该标头用作去重键。
- 请在 10 秒内返回 200 至 299 之间的状态码。网关不会跟随重定向。

如果投递失败，网关会先等待 1 秒，再等待 2 秒，然后等待 4 秒，以此类推。达到 `MaxAttempts` 后，网关会保留该事件。要使用相同的 ID 重新发送事件，请在**健康状态**中打开**告警规则与 Webhook**，然后选择**按事件 ID 重试**，或调用 `monitor.replay` 并传入 `ID`。

在高于 0.6.4 的版本中，网关会将保留的事件保存 30 天。之后会丢弃该事件，您无法再次发送。`monitor.get` 的 `Discarded` 字段统计这些事件。

### 不使用 Webhook 记录告警 {#recorded-alerts}

省略 `Destination` 和 `MaxAttempts`，即可将该规则的告警保留在网关中。此时，网关不会为该规则发起任何出站调用。此功能需要 0.3.0 或更高版本。

```bash
printf '%s\n' '{"Rules":[{"Name":"budget","Kind":"budget","Threshold":80}]}' |
  delino-gateway rpc monitor.configure --input -
```

可在 `monitor.get` 的 `Alerts` 字段中读取告警。网关会将告警保留 30 天，每个工作区最多保留最新的 1,000 条告警。控制台不会显示这些告警。

## 发布状态 {#public-status}

`GET /status` 无需身份验证，仅显示您发布的条目。默认情况下，列表为空。请在监控配置中为每个模型添加一个条目：

```json
{
  "Provider": "openai",
  "Model": "<upstream-model>",
  "Label": "Chat",
  "Fields": ["health", "availability", "incidents", "updated"]
}
```

响应中包含标签和所选字段。请勿在标签中使用内部名称。

在高于 0.7.4 的版本中，每天的 `availability` 百分比向下舍入到两位小数。

在高于 0.6.4 的版本中，如果新设置的 `Label` 已由另一个工作区发布，`monitor.configure` 会拒绝该请求。

## 收集指标和追踪数据 {#metrics}

- `GET /metrics` 返回 Prometheus 格式的计数器。计数器从单个网关进程启动时开始计数，因此请抓取每个进程的指标。

  | 指标                                            | 含义                   |
  | ----------------------------------------------- | ---------------------- |
  | `delino_gateway_requests_total`                 | 已结束的请求数。       |
  | `delino_gateway_errors_total`                   | 已结束且失败的请求数。 |
  | `delino_gateway_request_duration_seconds_total` | 请求耗时总和。         |

  标签 `traffic` 的值为 `live` 或 `mock`。没有工作区、密钥或模型标签。

- 要为每个请求导出一个追踪跨度（span），请设置 [OTLP 端点](/zh-Hans/guide/gateway/settings#telemetry)。跨度包含请求 ID，服务名称为 `delino-gateway`。
- 服务器将日志写入标准错误输出，每个请求和每项管理操作各占一行。日志行包含请求 ID 和代码，不包含请求内容或凭据。

`/metrics` 无需身份验证。请勿将其暴露在公共网络上。

## 后续步骤

- [用量和费用](/zh-Hans/guide/gateway/usage)介绍各项金额的含义。
- [故障排查](/zh-Hans/guide/gateway/troubleshooting)介绍各错误代码的含义。
