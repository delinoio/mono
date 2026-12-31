# 自有账号池

账号池把属于您的多个提供商账号（例如两个订阅）合并在一起。一个别名即可使用池中的所有账号。如果某个账号达到限制，网关会改用池中的其他账号继续处理。

`account` 命令和**账号**页面需要 0.6.0 或更高版本。用于账号和账号池的操作需要 0.5.0 或更高版本。这些功能均适用于您自己的安装实例和 [Gateway Cloud](/zh-Hans/guide/gateway/cloud)。对于 Gateway Cloud，请在 `account` 命令中添加 `--cloud`，并用 `cloud rpc` 代替 `rpc`。

## 账号规则 {#rules}

账号池中的账号必须是您自己的账号。连接账号时，您需要声明以下两个条件都成立：

- 该账号属于您。
- 提供商的条款允许您通过网关使用该账号。

网关会记录声明的时间和声明人，但无法核实声明的内容，因此请先阅读条款。提供商可能会更改规则，或停用不遵守规则的账号。

- 只有您自己的虚拟密钥，以及您创建的服务账号的虚拟密钥，才能使用该账号。其他人都无法使用，包括管理员和安装实例所有者。他们只能查看账号状态和移除账号。
- 网关只使用提供商有文档说明的 API，并使用您为此创建的 API 密钥。网关绝不会使用其他工具保存的登录信息。

### 有预设的订阅 {#subscriptions}

| 服务                        | API 格式                  | 提供商的规则                                                                                   |
| --------------------------- | ------------------------- | ---------------------------------------------------------------------------------------------- |
| `opencode-go`               | Chat、Responses、Messages | 用于编程智能体的常规请求。按照 OpenCode Go 的要求，网关会发送会话 ID 和客户端的 `User-Agent`。 |
| `minimax-m-plan`            | Chat、Responses、Messages | 仅供个人在支持 OpenAI 或 Anthropic 格式的工具中交互使用。请勿共享密钥。                        |
| `kimi-code`、`kimi-code-cn` | Chat、Responses、Messages | 仅供交互使用。请勿更改客户端的 `User-Agent`，也不要让他人使用。                                |
| `synthetic`                 | Chat、Messages            | 请勿共享账号。                                                                                 |
| `stepfun-step-plan`         | Chat、Messages            | 用于编码工具和智能体。                                                                         |
| `ollama-cloud`              | Chat、Responses、Messages | 请勿为规避限制而创建多个账号。                                                                 |

Z.AI 的 GLM Coding Plan 以及阿里云的 Coding Plan 和 Token Plan 没有预设。这些提供商只允许在其列出的工具中使用套餐，或者不允许自定义应用程序。

账号池中也可以包含按 Token 付费的账号，例如 `openai` 或 `openrouter`。默认情况下，只有在没有订阅能够响应时，网关才会使用这类账号。

## 连接账号 {#connect}

`account connect` 本身只需要 `manage_keys` 权限。第 1 步的搜索、免费检查、状态显示以及其他 `account` 命令还需要 `view` 权限。别名需要 `manage` 权限，虚拟密钥需要 `manage` 和 `use` 权限。请先[保存登录信息](/zh-Hans/guide/gateway/cli#saved-login)。

1. 查找服务，并通过 `Policy` 中的地址阅读提供商的政策：

   ```bash
   printf '%s\n' '{"Query":"opencode"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.KeyURL) | {ID, Kind, KeyURL, Policy: .References.Policy}'
   ```

2. 连接账号。该命令会要求您作出声明，打开创建密钥的页面，然后读取密钥而不显示它：

   ```bash
   delino-gateway account connect opencode-go --name go-1 --pool plans --open
   ```

   该命令会添加缺少的提供商，为该服务的所有 API 格式只保存一次密钥，并将账号添加到账号池。如果某一步失败，则不会有任何更改。然后，命令会等待密钥的免费检查结果，最多 30 秒。

3. 对每个账号使用不同的 `--name` 重复第 2 步。
4. 将别名绑定到账号池。以后连接其他账号时，无需更改别名即可使用。

   ```bash
   printf '%s\n' '{"Name":"coding","Routes":[{"Pool":"plans","Model":"glm-5.3"}]}' |
     delino-gateway rpc alias.set --input -
   ```

5. 将该别名[用于编程智能体](/zh-Hans/guide/gateway/applications#coding-agents)，或[签发虚拟密钥](/zh-Hans/guide/gateway/virtual-keys)。请自己签发密钥：他人为您签发的密钥无法使用您的账号。

在控制台中，打开 **账号**，然后选择 **+ 连接账号**。表单中只提供订阅服务。对于其他服务，请使用 CLI。要将别名绑定到账号池，请在[别名表单](/zh-Hans/guide/gateway/routing#bind)的 **路由目标** 中选择 **账号池**。

### 检查结果 {#result}

| 结果         | 含义                                                                                                                            |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------- |
| `connected`  | 提供商已接受密钥。                                                                                                              |
| `unverified` | 密钥已保存，但尚无法确认提供商是否接受。请稍后查看 `account status`。如果没有 `view` 权限，命令无法检查密钥，因此会显示此结果。 |
| `rejected`   | 密钥已保存，但提供商拒绝了该密钥。请[更换密钥](#manage)。                                                                       |
| `failed`     | 网关未保存任何内容。输出中会显示原因。                                                                                          |

`--test` 会使用该账号发送一个简短的真实请求，可能会产生费用，并且需要 `view`、`manage` 和 `use` 权限。可使用 `--test-model` 选择模型。如果提供商拒绝该密钥，结果为 `rejected`，后续步骤为 `reconnect`。

输出还会列出后续步骤。`add_models` 表示网关不知道该账号有任何模型。如果提供商允许 `/v1/models`，该步骤会提供 `model.sync`。对于其他提供商，请使用 [`model.set`](/zh-Hans/guide/gateway/providers#models) 添加每个模型及其价格。

### 提供密钥的方式 {#key-input}

该命令绝不接受以参数形式传入的密钥，也不会输出密钥或将其写入文件。如果不指定选项，命令会使用下表中第一种可用的方式：

| 方式                          | 行为                                                                                                                                                                                             |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `DELINO_GATEWAY_PROVIDER_KEY` | 从环境变量读取密钥。                                                                                                                                                                             |
| 终端，或 `--open`             | 显示创建密钥的页面地址，然后读取密钥而不显示它。`--open` 还会打开该页面。                                                                                                                        |
| `--stdin`                     | 从管道读取一个密钥，例如来自密钥管理器的密钥。                                                                                                                                                   |
| `--oauth`                     | 仅适用于 `openrouter`：您在 OpenRouter 批准一个新密钥，无需复制密钥。                                                                                                                            |
| `--local-form`                | 在 `127.0.0.1` 上打开一个页面，供您粘贴密钥。页面地址是随机的，只接受一次提交，并在 10 分钟后关闭。AI 智能体无法看到其中的密钥。在 Linux 上，高于 0.7.4 的版本只允许当前用户和 root 打开该页面。 |

在终端或该页面中，您需要亲自确认有关账号的声明。使用其他方式时，请添加 `--own-account`。`--no-browser` 只输出地址而不打开它。

对于 OpenRouter，您可以为新密钥建议消费上限和到期日期：

```bash
delino-gateway account connect openrouter --name router --pool plans --oauth \
  --key-limit 20 --key-expiration 30-days
```

`--key-limit` 和 `--key-expiration` 只为 OpenRouter 登录设置值。在高于 0.7.3 的版本中，如果密钥来自其他方式，命令会拒绝这两个选项，并且不保存任何内容。

在远程计算机上，请添加 `--no-callback`，然后输入 OpenRouter 显示的代码。

### 连接多个账号 {#batch}

`--batch` 从标准输入读取同一服务的最多 64 个账号。它会先检查所有行，然后逐个连接账号。

```sh
delino-gateway account connect opencode-go --pool plans --batch --own-account < <accounts-file>
```

每一行是 `<name>=<key>` 或一个 JSON 对象：

```text
go-1=<provider-key>
{"Name":"go-2","Secret":"<provider-key>","Tier":1,"Plan":{"Name":"Go"}}
```

请在受保护的位置创建该文件，并在使用后将其删除。

在高于 0.7.3 的版本中，如果中断命令，它不会再发起调用，并将其余每个账号列为 `failed`，代码为 `not_attempted`。

## 更改账号池 {#pool}

在控制台中，打开 **账号**，然后选择 **编辑账号池**。使用 CLI 时，`pool.set` 会替换整个账号池：

```bash
printf '%s\n' '{
  "Name": "plans",
  "Strategy": "reset_soonest",
  "Members": [{"Key": "go-1"}, {"Key": "go-2"}, {"Key": "router", "Tier": 1}],
  "Models": {"glm": ["glm-5.3", "hf:zai-org/GLM-5.3"]}
}' | delino-gateway rpc pool.set --input -
```

- **层级：** 只有当较低层级的所有账号都无法响应时，网关才会使用较高层级的账号。较低层级恢复可用后，会话会切换回去。订阅的默认值为 0，按 Token 付费的账号的默认值为 1。
- **模型：** 不同提供商可能对同一模型使用不同的名称。`Models` 将路由中使用的名称映射到各提供商的名称。账号会使用其提供商所提供的第一个名称。
- **限制：** 一个账号池最多可包含 64 个账号，`Models` 中最多可包含 256 个名称。层级是 0 到 100 之间的数字。

`Strategy` 为新会话选择同一层级中的账号：

| 策略                    | 控制台标签         | 最先使用的账号                                                                       |
| ----------------------- | ------------------ | ------------------------------------------------------------------------------------ |
| `reset_soonest`（默认） | **最快重置者优先** | 仍有额度且[用量窗口](#usage)最早重置的账号。窗口额度已用尽的账号在其层级中排在最后。 |
| `balanced`              | **均衡**           | 最长时间未使用的账号。                                                               |
| `ordered`               | **按列表顺序**     | 列表中的第一个账号。                                                                 |

要在控制台中调整列表顺序，请在 **编辑账号池** 中选择 **按列表顺序**，然后使用 **上移** 和 **下移**。此功能需要 0.10.1 或更高版本。使用 CLI 时，`Members` 的顺序就是列表顺序。

只要账号仍能响应，现有[会话](/zh-Hans/guide/gateway/routing#sessions)就会一直使用该账号。[回退](/zh-Hans/guide/gateway/routing#fallback)和[被封禁的密钥](/zh-Hans/guide/gateway/routing#blocked-keys)与其他路由的处理方式相同。一个账号的所有 API 格式共用其配额和封禁状态。

一个账号可以有多个提供商，服务的每个基础 URL 对应一个。网关会使用第一个提供该模型、被虚拟密钥和限制允许且状态正常的提供商。如果该提供商发生故障，同一账号的下一个提供商可以响应该请求。

带有 `Pool` 的路由还可以设置 `Model`、`Priority`、`TimeoutSeconds`、`Context`、`Features` 和价格，但不能设置 `Provider`、`Key`、`Weight`、`KeyPriority`、`Region`、`Version` 或 `RetentionDays`。设置了 `LocalOnly` 的别名不能使用账号池。

一个别名可以包含多个人的账号池，每个人只能使用自己的账号池。只有所有者可以创建或更改账号池。管理员可以删除账号池。当您[恢复备份](/zh-Hans/guide/gateway/backup-upgrade#restore)时，其他人的账号池会保持当前状态。

## 查看套餐和用量 {#usage}

```bash
delino-gateway account list
delino-gateway account status go-1
```

控制台中的 **账号** 会显示相同的数据：可用账号、下次重置时间、每个窗口的用量以及与费用的比较。

| 状态                | 含义                                                                          |
| ------------------- | ----------------------------------------------------------------------------- |
| `active`            | 账号可以响应请求。                                                            |
| `waiting_for_reset` | 提供商的限制将在 `Until` 所示的时间结束。                                     |
| `exhausted`         | 没有剩余额度，且提供商未给出时间。网关会在 `Until` 所示的时间重试。           |
| `reconnect_needed`  | 提供商拒绝了密钥、密钥已过期，或者您必须重新确认账号。请[更换密钥](#manage)。 |
| `unknown`           | 账号尚未使用，且没有来自提供商的报告。                                        |

### 官方窗口和估算窗口 {#windows}

用量窗口是套餐在 5 小时、一天、一周或一个月内的限制。

- **官方：** 对于 OpenCode Go 和 MiniMax M Plan，网关会使用您的密钥读取提供商有文档说明的用量 API。在您使用账号期间，每 5 分钟查询一次，其他时间每 30 分钟查询一次。如果报告显示没有剩余额度，网关在重置之前不会使用该账号。
- **估算：** 对于其他套餐，网关会按标价累计自窗口开始以来的用量，并与 `LimitUSD` 比较。网关无法得知您在其他工具中的用量。估算绝不会导致账号被封禁，只会改变池中的顺序，并可能触发告警。如果没有 `LimitUSD`，则无法得知已用比例。

### 填写套餐信息 {#plan}

要比较费用与用量，网关需要知道套餐和续订日期。请在 `account connect` 中添加 `--plan Go --renews 2027-01-15`，或稍后更改套餐。此调用不需要密钥：

```bash
printf '%s\n' '{
  "Name": "go-1",
  "Provider": "opencode-go",
  "Plan": {"Name": "Go", "CycleStart": "2027-01-15T00:00:00Z"}
}' | delino-gateway rpc credential.set --input -
```

- `catalog.search` 会在 `Plans` 中显示服务的已知套餐及其费用和窗口。对于其他套餐，请使用 `--fee`；如果结算周期超过一个月，还需使用 `--cycle-months`。
- 使用 `credential.set` 时，您还可以填写 `Windows`。每个窗口都有 `Kind`（`five_hour`、`daily`、`weekly` 或 `monthly`）和 `Anchor`（`first_use`、`rolling`、`calendar` 或 `cycle`），`LimitUSD` 为可选项。
- `--key-expires` 保存提供商密钥的到期日期，用于告警。

按标价计算的金额并非提供商收取的费用。对于没有标价的套餐（例如 Kimi Code），在您使用 `model.set` 设置价格之前不会显示金额。

### 通过程序读取数据 {#data}

`account.usage` 以 JSON 形式返回相同的数据。对于其他人的账号，`Details` 为 `null`。对于其他人的账号池，`DepletedAt` 为 `null`；在高于 0.7.4 的版本中，`NextReset` 也为 `null`。

```bash
delino-gateway rpc account.usage --json
```

| 字段                   | 含义                                                                                                                                                                      |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Details.ListValueUSD` | 自 `Details.Since` 以来的用量按标价计算的金额。不包括提供商报告的费用。如果没有任何请求有标价，则为 `null`。                                                              |
| `Details.Ratio`        | `ListValueUSD` 除以套餐费用。                                                                                                                                             |
| `Details.ModelListAt`  | 提供商最近一次针对当前密钥返回模型列表的时间。如果该密钥尚未获得过列表，则为 `null`。                                                                                     |
| 账号池的 `DepletedAt`  | 如果您继续以相同速度使用，所有账号的额度都用尽的时间。如果在此之前用量窗口重置或被封禁的账号恢复，或者缺少数据，则为 `null`。如果是过去的时间，则表示额度很可能已经用尽。 |

## 接收告警 {#alerts}

以下规则会在账号池中有一半账号无法响应、额度将在 24 小时内用尽、密钥到期前 7 天和续订前 3 天时记录告警：

```bash
printf '%s\n' '{"Rules": [
  {"Name": "pool half down", "Kind": "pool", "Threshold": 50},
  {"Name": "pool runs out", "Kind": "pool", "Metric": "depletion", "Threshold": 24},
  {"Name": "keys", "Kind": "credential", "Threshold": 7},
  {"Name": "renewals", "Kind": "renewal", "Threshold": 3}
]}' | delino-gateway rpc monitor.configure --input -
```

`monitor.configure` 会替换所有规则和所有公开状态条目。请先使用 `monitor.get` 读取现有配置，并将现有的 `Rules` 和 `Publish` 条目也加入输入。可使用 `monitor.get` 读取告警，或添加 [Webhook](/zh-Hans/guide/gateway/monitoring#alerts)。当账号需要新密钥时，`credential` 类型的规则也会记录告警。

## 更换密钥或移除账号 {#manage}

```bash
delino-gateway account reconnect go-1
delino-gateway account remove go-1
```

- `reconnect` 会更换密钥并解除封禁，同时保留账号池和套餐。除 `--batch` 外，[提供密钥的方式](#key-input)相同。在控制台中，请选择 **重新连接**。
- `remove` 会从网关中删除密钥，并将账号从账号池中移除。该密钥在提供商处仍然有效，因此也请在提供商处将其删除。
- 恢复密码后，网关会要求您重新确认每个账号。请将 `reconnect` 与 `--own-account` 一起使用。

## 后续步骤

- [连接编程智能体](/zh-Hans/guide/gateway/applications#coding-agents)介绍如何在 Claude Code、Codex 或 OpenCode 中使用该别名。
- [使用 AI 智能体运维](/zh-Hans/guide/gateway/ai-agents)介绍如何让智能体在看不到密钥的情况下连接账号。
- [故障排查](/zh-Hans/guide/gateway/troubleshooting#denied)说明账号或账号池未响应请求的原因。
