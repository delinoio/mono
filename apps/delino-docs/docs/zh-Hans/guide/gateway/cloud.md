# Gateway Cloud

Gateway Cloud 是 Delino Gateway 的托管预览版，提供两种模式：

- **托管推理：** 由 Delino 运行网关。您的应用向 `https://gateway.api.delino.io` 发送请求，您提供自己的提供商密钥。
- **Hybrid：** 由您自己的安装实例处理请求。您在 Gateway Cloud 中发布实例的策略，Gateway Cloud 接收实例的状态和总用量。

您直接向模型提供商付费。在托管推理中，Gateway Cloud 还会对每次成功的模型请求收取 0.1 个积分，因此请在向提供商发送请求前[关联结算账户](/zh-Hans/guide/accounts-billing#set-up-billing)。模拟请求和 Hybrid 不收费。

您需要一个 [Delino 账号](/zh-Hans/guide/accounts-billing/account)。

## 使用 Web 控制台 {#console}

1. 请登录 [Delino Console](https://console.delino.io)。系统会自动创建您的个人组织。打开 [Gateway Cloud](https://console.delino.io/products/gateway)，您会看到个人组织的**概览**页面。如需团队协作，请先在 Delino Console 中选择团队组织，再在该组织中打开 Gateway Cloud。打开 Gateway Cloud 不会创建工作区，因此需要先由 Gateway 管理员在**访问管理**中创建团队，创建团队时会自动创建其 `Default` 工作区。
2. 添加提供商、提供商密钥和别名。各页面与您自己的安装实例的控制台相同，但不包含 [Gateway Cloud 不支持的功能](#differences)。
3. 签发虚拟密钥。**概览** 页面会显示供各 SDK 使用的基础 URL。
4. 要使用自己的多个订阅，请打开 **账号**。**模型** 会显示等待您决定的大幅价格变更。

**安装实例** 页面用于注册和管理 [Hybrid](#hybrid) 的安装实例。

控制台目前没有**健康状态**和**配置**页面，也无法创建服务令牌。如需处理告警、审计日志、[工作区配置](/zh-Hans/guide/gateway/configuration)和[服务令牌](#service-tokens)，请使用命令行工具。

以下各节介绍如何使用命令行完成相同的任务。

## 准备命令行工具 {#before-you-start}

- [安装归档包或镜像](/zh-Hans/guide/gateway/installation)，`delino-gateway` 版本需为 0.7.0 或更高版本。
- 向授予您访问权限的管理员获取预览版的登录端点和应用 ID。命令行工具没有为这两个值设置默认值。
- 安装 `jq`。示例使用 Bash。

## 使用命令行登录 {#sign-in}

1. 请设置 Gateway Cloud 登录参数和组织 ID。

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_CLOUD_ORGANIZATION_ID=<organization-id>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. 开始登录。命令会显示一个网址和一个验证码。打开该网址，登录并输入验证码。

   ```bash
   delino-gateway cloud login --save
   delino-gateway cloud whoami
   ```

命令会[保存登录信息](/zh-Hans/guide/gateway/cli#saved-login)和您的第一个工作区，供后续 `cloud` 命令使用。命令行工具会自动续期访问令牌。要吊销并删除登录信息，请运行 `delino-gateway cloud logout`。

对于早期版本保存在操作系统钥匙串中的登录信息，高于 0.7.4 的版本无法续期。升级后请重新运行 `delino-gateway cloud login --save`。

如果只想在当前终端中保留令牌，请改用以下命令：

```bash
export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
```

此令牌的有效期较短。如果命令报告 `unauthenticated`，请重新登录。使用完毕后，运行 `unset DELINO_GATEWAY_CLOUD_TOKEN`。

## 使用托管推理 {#hosted}

1. 请获取在 Gateway Cloud 中创建的工作区的 ID。

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. 添加模拟提供商和别名：

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
   ```

3. 签发虚拟密钥并发送请求：

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

要使用真实提供商，请按照[提供商和密钥](/zh-Hans/guide/gateway/providers)中的说明操作，并使用 `cloud rpc` 和 `--workspace`。签发密钥前，请先设置[限额](/zh-Hans/guide/gateway/policies)。在应用中，OpenAI SDK 的基础 URL 使用 `https://gateway.api.delino.io/v1`，Anthropic 和 Google SDK 的基础 URL 使用 `https://gateway.api.delino.io`。

以下命令也适用于 Gateway Cloud：

- `delino-gateway account connect <service> --name <name> --pool <pool> --cloud` 用于连接[您自己的订阅](/zh-Hans/guide/gateway/account-pools)。
- `delino-gateway setup <client> --model <alias> --issue-key --cloud` 用于配置 [Claude Code、Codex 或 OpenCode](/zh-Hans/guide/gateway/applications#coding-agents)。
- `delino mcp install <client> --cloud` 让 [AI 智能体](/zh-Hans/guide/gateway/ai-agents)运维您的工作区。

CLI 执行 `cloud` 命令时不使用 `DELINO_GATEWAY_WORKSPACE`、`DELINO_GATEWAY_TOKEN` 或 `DELINO_GATEWAY_URL`。请使用 `--workspace` 指定工作区，或使用已保存的登录信息中的工作区。

### 与自己的安装实例有何不同 {#differences}

- 真实提供商必须要求使用密钥，且其基础 URL 必须使用 Delino 批准的 HTTPS 源。如果使用其他源，`provider.set` 会失败并报告 `permission_denied`。默认情况下，凡是具有公开基础 URL 的预设，其源均已获批准。无法使用您自己网络中的提供商。
- 在 `Secret` 中提供提供商密钥。不支持引用密钥存储。
- 您可以创建团队、工作区和[服务令牌](#service-tokens)。 所有者拥有所有产品的管理权限。对于包括组织管理员在内的其他成员，所有者需在**设置** → **权限**中逐个授予产品访问权限。
- 不支持以下功能：备份和恢复、智能体运行、定期轮换密钥、Webhook、公开状态、提供商对账单和 OIDC 登录。
- 您可以使用 `config.preview`、`config.apply`、`config.history` 和 `config.rollback` 更改整个[工作区配置](/zh-Hans/guide/gateway/configuration)。其中的每个提供商必须是模拟提供商，或者使用已批准的源并要求使用密钥。`config.import` 会移除其他端点并发出警告。
- `Health.ProbeInterval` 必须为 0 或至少一分钟。如果不启用探测，[不健康的模型](/zh-Hans/guide/gateway/routing#health)只能通过之后的请求恢复。
- `CIDRs` [访问规则](/zh-Hans/guide/gateway/policies#access)比对客户端的 IP 地址。
- 监控规则不能包含 `Destination`。使用 `monitor.get` 查看[已记录的告警](/zh-Hans/guide/gateway/monitoring#recorded-alerts)，使用 `status.get` 查看提供商的健康状态。

请求详情保留 30 天。用量记录和审计条目保留 365 天。

### 为程序授予独立的访问权限 {#service-tokens}

`cloud login` 获取的令牌有效期较短。对于 AI 智能体或其他程序，请为单个工作区创建服务令牌。只包含程序所需的权限。以下示例中的令牌有效期为 30 天：

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

在 macOS 上，第一行请使用 `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ`。

文件 `service.json` 包含令牌。将 `Token` 的值移至程序的密钥管理器中，命名为 `DELINO_GATEWAY_CLOUD_TOKEN`，然后删除该文件。

- 如果程序在计算机上有自己的用户账号，也可以使用 `delino-gateway cloud login --token --save` [保存令牌](/zh-Hans/guide/gateway/cli#saved-login)。
- `Scope` 是团队或工作区的 ID。`ExpiresAt` 为可选项，到期时间最晚为 365 天后。
- `Permissions` 可以包含 `view`、`use`、`manage` 和 `manage_keys`。连接账号或更改账号池的程序需要 `manage_keys`。要检查新账号并显示其状态，还需要 `view`。要签发虚拟密钥，则需要 `manage` 和 `use`。
- 令牌适用于 `cloud rpc`，也适用于带有 `--cloud` 选项的 `account`、`setup` 和 `delino mcp` 命令。它不能用于执行推理、更改 Hybrid 的安装实例，也不能用于创建团队、工作区或其他服务令牌。
- `identity.list` 会在 `Services` 中显示活跃的服务账号。要吊销某个账号，请使用 `service.revoke` 并指定该账号的 `ID`。该账号为自己签发的虚拟密钥也会同时失效。

## 使用 Hybrid 管理您的安装实例 {#hybrid}

在 Hybrid 模式下，您的安装实例仍然处理所有请求并保管提供商密钥。实例主动连接 Gateway Cloud，因此无需开放入站访问。

### 连接安装实例

1. 在安装实例中配置提供商、提供商密钥和路由。将[本地管理会话](/zh-Hans/guide/gateway/cli#session)保存在 `DELINO_GATEWAY_TOKEN` 和 `DELINO_GATEWAY_WORKSPACE` 中，将云端令牌保存在 `DELINO_GATEWAY_CLOUD_TOKEN` 中。
2. 注册该安装实例。名称用于让人识别该实例，最长 128 字节。在撤销之前，您的每个安装实例都需要有自己的名称。Gateway Cloud 还会限制每个账号的安装实例数量，其中包括已撤销的实例。

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. 将当前配置发布为第一个版本。配置文档是一个 JSON 对象，每个工作区对应一个条目。首次发布时，预期版本号为 0。

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   如果安装实例中有多个已配置的工作区，请将它们全部放在同一个对象中。发布前，请确保名称、URL 和模拟响应中不包含任何机密信息或客户数据。

4. 将 `registration` 中的两个值移至安装实例的密钥管理器：将 `.credentials.token` 保存为 `HYBRID_TOKEN`，将 `.credentials.signingKey` 保存为 `HYBRID_SIGNING_KEY`。Gateway Cloud 不会再次显示这些值。然后运行 `unset registration`。
5. 为安装实例的每个进程设置 `HYBRID`，然后重启实例。`Validity` 的单位是纳秒，以下数值表示五分钟。

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. 检查连接。`Serving` 必须为 `true`。

   ```bash
   delino-gateway rpc hybrid.status
   ```

   控制台的 **访问管理** 页面下的 **Hybrid** 选项卡会显示相同的数据。只有安装实例的所有者可以查看这些数据。

### 更改策略

1. 读取当前版本和策略：

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. 编辑完整的策略，使用当前版本号发布：

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

安装实例会在几秒内检查并应用新版本。如果在此期间其他人发布了策略，命令会失败并报告 `failed_precondition`，此时请重新读取策略。

启用 Hybrid 模式后，安装实例会拒绝在本地更改提供商、别名、策略和配置，也会拒绝恢复操作。提供商密钥、虚拟密钥和角色仍由本地管理，您可以更改它们。

Gateway Cloud 无法添加或更改提供商。已发布策略中的提供商必须与安装实例中的提供商一致。要更改提供商，请按以下步骤操作：

1. 从安装实例中移除三个 `HYBRID` 设置，然后重启实例。
2. 在本地更改提供商。
3. 发布新配置。
4. 恢复这些设置，然后再次重启安装实例。

### 连接中断

每次同步成功都会将策略延长五分钟；如果 `Validity` 更短，则延长该时长。如果连接中断，安装实例会继续使用上次的策略，直到有效期结束。之后，实例会拒绝所有请求并返回状态码 403，`GET /readyz` 则返回 503。同步成功后，实例会恢复服务。

### 查看状态和用量

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

结果包含上次上报的状态、`reportedUnix` 中的上报时间以及最多 168 小时的逐小时用量。状态可能已过时，因此请检查上报时间。要查看更早的用量，请在安装实例 ID 后加上返回结果中最早一小时的 Unix 时间（秒）。

如果某份报告多次发送失败，安装实例会暂存该报告。解决问题后，在 **Hybrid** 选项卡中使用 **按 ID 重试投递**，或使用 `hybrid.replay` 并指定 `HeldIDs` 中的 `ID`。

### Gateway Cloud 接收哪些数据 {#hybrid-data}

- 已发布的配置。
- 状态：策略版本、上次同步时间、到期时间、服务状态、同步失败信息和暂存的报告数量。
- 整个安装实例每小时的用量：请求数、输入 Token 数、输出 Token 数和费用。在高于 0.7.4 的版本中，安装实例在某个小时结束至少五分钟后才发送该小时的用量。

Gateway Cloud 不会接收提示词、响应、提供商密钥、虚拟密钥，也不会接收单个密钥或客户的用量。

### 轮换连接凭据或吊销连接

- `delino-gateway cloud rotate "$installation" --json` 会替换令牌和签名密钥。旧值会立即失效，因此请在当前策略到期前为每个进程设置新值。
- `delino-gateway cloud revoke "$installation"` 会永久终止注册。实例可以继续使用上次的策略，最长五分钟。要在不连接 Gateway Cloud 的情况下使用安装实例，请移除 `HYBRID` 设置并重启实例。实例会保留上次的策略作为本地配置。

## 后续步骤

- [安全与数据](/zh-Hans/guide/gateway/security)对比了各模式存储的内容。
- [命令参考](/zh-Hans/guide/gateway/cli)列出了云端命令。
