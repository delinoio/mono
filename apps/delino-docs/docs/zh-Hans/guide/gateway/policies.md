# 策略和预算

策略用于限制请求，可以应用于工作区、单个虚拟密钥或单个客户。所有适用的策略都必须允许该请求。

要更改策略，您需要拥有工作区的 `manage` 权限。

## 哪些策略适用

对于每个请求，网关都会检查以下范围：

1. 工作区策略。
2. 客户策略（如果请求指定了客户）。
3. 虚拟密钥的策略和上限。
4. 临时密钥和智能体运行的上限（如果请求使用了它们）。
5. 路由所用的提供商和提供商密钥的限制。

访问列表取交集，因此提供商必须出现在所有已设置的列表中。每个范围都有自己的计数器，每项限制都单独生效。任何策略都不能授予超出其他策略允许范围的访问权限。

## 查看生效的策略

在控制台中，打开**策略**。选择**工作区默认**或**虚拟密钥生效策略**，或使用**按 ID 查找**输入可选的虚拟密钥 ID 或客户 ID（两者均留空时会查看工作区策略）。页面会显示各项限制、访问规则、内容和工具规则以及继承的策略层。

使用 CLI：

```bash
printf '%s\n' '{"Key":"<virtual-key-id>"}' |
  delino-gateway rpc policy.get --input - --json
```

`Inherited` 列出外层策略，`Direct` 是密钥自身的策略，`Effective` 是各访问规则的交集。

## 替换策略

**警告：** `policy.set` 会替换整个策略。替换后，省略的字段将不再施加限制。请先读取当前策略。

在控制台中，选择**替换策略**。将两个 ID 字段均留空即可指定工作区策略，或者输入可选的虚拟密钥 ID 或客户 ID 中的一项（不能同时指定两项）。表单会填入所选策略的当前值，并且只保存您所做的更改，因此其他设置保持不变。清空某个字段会移除相应的限额或限制。

- **引导模式**表单包含预算、请求速率、并发数、请求数和 Token 数上限，以及允许的模型和提供商。如需设置预算窗口、每分钟 Token 数限制、网络规则和其他设置，请使用**高级 JSON**。
- **内容与工具规则（JSON）**字段始终为空。留空可保留已存储的规则，输入 `{}` 可删除这些规则。

要保存，请选中**替换所选策略**，然后选择**替换策略**。在 0.6.4 及更早版本中，表单不会读取当前策略，并会重置未显示在表单中的设置。

使用 CLI 时，通过 `Key` 或 `Customer` 指定范围。如果两者都不指定，则会替换工作区策略。

```bash
printf '%s\n' '{
  "Key": "<virtual-key-id>",
  "Limits": {
    "RPM": 60,
    "Concurrency": 5,
    "Windows": [
      {
        "Period": "daily",
        "Amount": 10000000,
        "Reset": "00:00",
        "TimeZone": "UTC",
        "Action": "block",
        "Thresholds": [80, 100]
      }
    ]
  }
}' | delino-gateway rpc policy.set --input -
```

## 限制 {#limits}

字段值为零或省略字段表示不设限制。

| 字段          | 限制                                                | 请求被拒绝时的代码                           |
| ------------- | --------------------------------------------------- | -------------------------------------------- |
| `RPM`         | 过去 60 秒内的请求数。                              | 429 `rate_limit`                             |
| `TPM`         | 过去 60 秒内的 Token 数，包括对进行中请求的估算值。 | 429 `rate_limit`                             |
| `Concurrency` | 进行中的请求数。流式请求在结束前始终计入。          | 429 `capacity`，或请求进入[等待](#queue)状态 |
| `Requests`    | 该范围整个生命周期内的请求数。                      | 402 `budget_exhausted`                       |
| `Tokens`      | 该范围整个生命周期内的 Token 数。                   | 402 `budget_exhausted`                       |
| `Budget`      | 该范围整个生命周期内的费用，单位为微美元。          | 402 `budget_exhausted`                       |
| `Windows`     | 按日历周期设置的[预算](#budgets)。                  | 操作为 `block` 时返回 402 `budget_exhausted` |

金额以微美元为单位：1 美元等于 1000000 微美元。生命周期计数器永不重置。要提高允许的用量，请增大相应的值。

## 日历周期预算 {#budgets}

窗口是每个周期开始时都会重置的预算。每个范围针对每种 `Period` 可以设置一个窗口。

| 字段         | 值                                                                      |
| ------------ | ----------------------------------------------------------------------- |
| `Period`     | `daily`、`weekly` 或 `monthly`。每周从星期一开始，每月从 1 日开始。     |
| `Amount`     | 预算，单位为微美元。这里的零表示预算为零，而不是预算不限。              |
| `Reset`      | 周期的开始时间，采用 24 小时制的 `HH:MM` 格式。                         |
| `TimeZone`   | IANA 时区，例如 `UTC` 或 `Asia/Seoul`。                                 |
| `Action`     | `block` 拒绝请求。`warn` 允许请求，仅记录告警。                         |
| `Thresholds` | 1 到 100 之间的百分比。已结算费用达到相应百分比时，系统会记录一条告警。 |

### 如何检查预算

发送请求前，网关会估算费用并预留相应金额。如果已用费用、已预留费用和本次预估费用之和超过预算，网关就会拒绝请求。收到响应后，网关会用实际费用替换预留金额。

- 估算时，输入按每个 Token 4 字节计算，输出最多按 256 个 Token 计算。实际响应的费用可能更高，因此总费用可能超出预算，超出金额最多为进行中请求的费用。此后的请求将被拒绝。
- 如果请求的结果不确定，其预留金额将一直保留，直到您[结算它](/zh-Hans/guide/gateway/usage#settle)。
- 模拟请求不产生费用，但会计入请求数。

要查看告警，请打开**健康状态**，然后选择**预算告警**，或使用 `budget.alerts`。告警类型包括 `threshold`、`overage` 和 `unknown_price`。要接收通知，请添加[告警规则](/zh-Hans/guide/gateway/monitoring#alerts)。

## 访问规则 {#access}

`Access` 限制请求可以使用的路由。如果没有可用的路由，请求将收到状态码 422 和错误代码 `no_eligible_route`。

| 字段               | 含义                                                                |
| ------------------ | ------------------------------------------------------------------- |
| `Providers`        | 允许的提供商名称。                                                  |
| `Models`           | 提供商处允许使用的模型 ID，而不是别名。                             |
| `Regions`          | 路由的 `Region` 字段允许的值。                                      |
| `MaxRetentionDays` | 路由的 `RetentionDays` 字段允许的最大值。未设置此值的路由将被拒绝。 |
| `LocalOnly`        | 仅允许标记为本地的提供商和模拟提供商。                              |
| `CIDRs`            | 允许的客户端网络，例如 `["10.0.0.0/8"]`。                           |

省略列表表示不增加限制。空列表表示任何值都不允许。

`CIDRs` 比对的是直接连接的地址。网关不会读取 `X-Forwarded-For`。如果网关位于反向代理之后，所有请求的地址都是代理的地址，因此请在代理处过滤客户端网络。

```bash
printf '%s\n' '{
  "Access": {"Providers": ["openai"], "MaxRetentionDays": 30},
  "Limits": {"RPM": 600}
}' | delino-gateway rpc policy.set --input -
```

## 内容和工具规则 {#guard}

`Guard` 检查请求和响应。

```json
{
  "Guard": {
    "Rules": [
      { "ID": "email", "Pattern": "[A-Za-z0-9._-]+@[A-Za-z0-9.-]+", "Action": "mask" },
      { "ID": "project-name", "Pattern": "(?i)project aurora", "Action": "block" }
    ],
    "DenyNames": ["delete_file"]
  }
}
```

- `Pattern` 是采用 Go 语法的正则表达式，最长为 4096 字节。它不能匹配空文本。每个策略最多可以有 128 条规则。
- `mask` 将每个匹配项替换为 `[REDACTED]`。`block` 拒绝请求并返回状态码 403。
- `AllowNames` 和 `DenyNames` 比对工具名称。`AllowTypes` 和 `DenyTypes` 比对工具类型，例如 `function`。比对区分大小写。空的允许列表会拒绝所有工具。
- 在高于 0.7.4 的版本中，提供商内置工具的不同版本和写法视为同一个工具。例如，列表中的 `web_search` 也匹配 Anthropic 的 `web_search_20250305` 和 OpenAI 的 `web_search_preview`。
- 规则会检查每个 JSON 字段中的文本。如果在 `model`、`name` 或 ID 等字段中发现匹配项，即使是 `mask` 规则也会阻止请求。

包含内容或工具规则的策略受以下限制：

- 网关会拒绝多部分上传、语音生成、文件和视频下载以及 Realtime 连接，因为网关无法检查这些内容。
- 网关会暂存流的各个部分，直到能够检查它们。首段文本可能会延迟到达。
- 如果规则阻止了响应，提供商此时已经完成了工作。请求的状态会变为 `uncertain`，您必须[结算其费用](/zh-Hans/guide/gateway/usage#settle)。
- 如果策略包含内容规则，在高于 0.6.4 的版本中，请求音频输出会返回状态码 403；由于网关无法检查音频，它还会拦截包含音频的响应。仅包含工具规则的策略仍可使用音频输出。
- 在高于 0.6.4 的版本中，如果 `mask` 规则匹配到的 JSON 工具参数包含重复的键或嵌套超过 128 层，网关会阻止该调用，而不是进行掩码处理。

网关从不执行工具。执行工具的程序必须自行检查授权。请求日志会记录规则 ID 和检查结果，但不会记录匹配的文本。

## 等待可用容量 {#queue}

默认情况下，超过 `Concurrency` 限制的请求会立即收到状态码 429。启用队列后，请求会等待空闲的并发名额。队列仅适用于并发限制，不适用于速率限制或预算。

在[工作区配置](/zh-Hans/guide/gateway/configuration)中设置队列：

```yaml
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
  Priorities:
    interactive: 10
    batch: 0
```

- `Depth` 是工作区内可等待的最大请求数。达到上限后，下一个请求会收到 429 `queue_full`。
- 等待时间达到 `MaxWaitSeconds` 后，等待中的请求会收到 429 `queue_expired`。
- 请求通过 `X-Delino-Gateway-Priority` 请求头选择优先级类别。其虚拟密钥的策略必须在 `Priorities` 中允许该类别，例如 `{"Key":"<virtual-key-id>","Priorities":["interactive"]}`。否则，请求会收到状态码 403。
- 数值越大，越先执行。未设置该请求头时，优先级为 0。

## 为客户设置限制 {#customers}

如果一个应用为多个客户提供服务，可以在 `X-Delino-Gateway-Customer` 请求头中指定客户。这样，用量记录中就会包含客户 ID，同时会应用客户策略。

1. 允许应用的虚拟密钥指定客户。此字段属于密钥策略：

   ```bash
   printf '%s\n' '{"Key":"<virtual-key-id>","TrustedCustomer":true}' |
     delino-gateway rpc policy.set --input -
   ```

2. 设置客户的限制：

   ```bash
   printf '%s\n' '{"Customer":"acme","Limits":{"Budget":5000000}}' |
     delino-gateway rpc policy.set --input -
   ```

如果未启用 `TrustedCustomer` 的密钥发送了该请求头，请求会收到状态码 403。网关不会检查客户是否存在：没有策略的客户不受客户级别的限制。

## 后续步骤

- [请求与监控](/zh-Hans/guide/gateway/monitoring)介绍如何发送预算告警。
- [故障排查](/zh-Hans/guide/gateway/troubleshooting)解释请求被拒绝的原因。
