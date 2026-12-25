# Gateway Cloud

Gateway Cloud 是 Delino Gateway 的托管预览版。它有两种模式：

- **托管推理：** Delino 负责运行网关。你的应用向 `https://gateway.api.delino.io` 发送请求，你需要提供自己的提供商密钥。
- **混合模式（Hybrid）：** 你自行部署的实例负责处理请求。你在 Gateway Cloud 中发布实例的策略，Gateway Cloud 接收实例的状态和总用量。

你直接向模型提供商付费。预览期间，Gateway Cloud 不收取额外费用，也不需要结算账户。

## 开始之前

- [安装归档包或镜像](/zh-Hans/guide/gateway/installation)，使用 `delino-gateway` 0.2.0 或更高版本。Gateway Cloud 没有 Web 控制台，你需要使用 `delino-gateway cloud` 命令。
- 你需要一个 Delino 账户。你可以在 [Delino Accounts](https://accounts.delino.io) 中管理账户。
- 向授予你访问权限的管理员获取预览版的登录端点和应用 ID。命令没有为这两个值设置默认值。
- 安装 `jq`。示例使用 Bash。

## 登录 {#sign-in}

1. 设置这两个值：

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. 开始登录。命令会显示一个网址和一段验证码。打开该网址，登录并输入验证码。

   ```bash
   export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
   ```

命令仅将令牌写入标准输出，因此示例不会显示令牌。令牌的有效期较短。当命令报告 `unauthenticated` 时，请重新登录。操作完成后，运行 `unset DELINO_GATEWAY_CLOUD_TOKEN`。

## 使用托管推理 {#hosted}

1. 获取工作区 ID。首次调用时，系统会为你的账户创建一个私有组织、一个团队和一个工作区。

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. 添加一个模拟提供商和一个别名：

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
   ```

3. 签发一个虚拟密钥并发送请求：

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

要使用真实提供商，请按照[提供商和密钥](/zh-Hans/guide/gateway/providers)中的说明操作，并使用 `cloud rpc` 和 `--workspace`。签发密钥之前，请先设置[限制](/zh-Hans/guide/gateway/policies)。在应用中，OpenAI SDK 使用的基础 URL 为 `https://gateway.api.delino.io/v1`，Anthropic 和 Google SDK 使用的基础 URL 为 `https://gateway.api.delino.io`。

对于 `cloud` 命令，CLI 不使用 `DELINO_GATEWAY_WORKSPACE`、`DELINO_GATEWAY_TOKEN` 或 `DELINO_GATEWAY_URL`。请始终使用 `--workspace` 指定工作区。

### 与自行部署的实例的区别 {#differences}

- 真实提供商必须要求使用密钥，且基础 URL 必须是 Delino 批准的 HTTPS 源。如果使用其他源，`provider.set` 会失败并返回 `permission_denied`。默认批准的源是 `https://api.openai.com`。
- 在 `Secret` 中提供提供商密钥。不支持引用密钥存储服务。
- 你可以创建团队、工作区和[服务令牌](#service-tokens)，但不能邀请他人或分配角色。
- 以下功能不可用：备份和恢复、智能体运行、定期密钥轮换、Webhook、公开状态、提供商对账单和 OIDC 登录。
- 你可以使用 `config.preview`、`config.apply`、`config.history` 和 `config.rollback` 更改完整的[工作区配置](/zh-Hans/guide/gateway/configuration)。配置中的每个提供商都必须是模拟提供商，或者使用已批准的源并要求使用密钥。`config.import` 会移除其他端点并发出警告。
- `Health.ProbeInterval` 必须为 0 或至少一分钟。如果不启用探测，[不健康的模型](/zh-Hans/guide/gateway/routing#health)将无法恢复。
- 监控规则不能设置 `Destination`。使用 `monitor.get` 查看[已记录的告警](/zh-Hans/guide/gateway/monitoring#recorded-alerts)，使用 `status.get` 查看提供商的健康状态。

请求详情保留 30 天。用量记录和审计条目保留 365 天。

### 为程序授予独立的访问权限 {#service-tokens}

`cloud login` 生成的令牌有效期较短。对于 AI 智能体或其他程序，请为单个工作区创建服务令牌。仅选择程序所需的权限。以下示例中的令牌有效期为 30 天：

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

在 macOS 上，请将第一行替换为 `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ`。

文件 `service.json` 包含令牌。将 `Token` 的值移至程序的密钥管理器，命名为 `DELINO_GATEWAY_CLOUD_TOKEN`，然后删除该文件。

- `Scope` 是团队或工作区的 ID。`ExpiresAt` 为可选项，最晚可设为 365 天后。
- `Permissions` 可以包含 `view`、`use`、`manage` 和 `manage_keys`。
- 该令牌仅适用于 `cloud rpc`。不能用于运行推理、更改 Hybrid 实例，也不能用于创建团队、工作区或其他服务令牌。
- `identity.list` 在 `Services` 中显示处于活动状态的服务账户。要撤销某个服务账户，请使用 `service.revoke` 并提供该账户的 `ID`。该账户为自身签发的虚拟密钥也会同时失效。

## 使用 Hybrid 管理自行部署的实例 {#hybrid}

使用 Hybrid 时，你自行部署的实例仍负责处理所有请求并保管提供商密钥。实例会主动连接 Gateway Cloud，因此无需开放入站访问。

### 连接实例

1. 在实例中配置提供商、提供商密钥和路由。将[本地管理会话](/zh-Hans/guide/gateway/cli#session)保存在 `DELINO_GATEWAY_TOKEN` 和 `DELINO_GATEWAY_WORKSPACE` 中，将云端令牌保存在 `DELINO_GATEWAY_CLOUD_TOKEN` 中。
2. 注册实例。名称用于方便用户识别。

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. 将当前配置发布为第一个版本。该文档是一个 JSON 对象，每个工作区对应一个条目。首次发布时的预期版本号为 0。

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   如果实例中配置了多个工作区，请将它们全部放在同一个对象中。发布之前，请确保名称、URL 和模拟响应中不含任何机密信息或客户数据。

4. 将 `registration` 中的两个值移至实例的密钥管理器：将 `.credentials.token` 保存为 `HYBRID_TOKEN`，将 `.credentials.signingKey` 保存为 `HYBRID_SIGNING_KEY`。Gateway Cloud 不会再次显示这些值。然后运行 `unset registration`。
5. 为实例的每个进程设置 `HYBRID`，然后重启实例。`Validity` 的单位为纳秒：此处的值表示五分钟。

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

   控制台的**访问权限**页面下的 **Hybrid** 选项卡也会显示相同的数据。只有实例所有者可以查看这些数据。

### 更改策略

1. 读取当前版本和策略：

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. 编辑完整策略，并使用当前版本号发布：

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

实例会在几秒内检查并应用新版本。如果在此期间有其他人发布了策略，命令会失败并返回 `failed_precondition`：请重新读取策略。

启用 Hybrid 后，实例会拒绝在本地更改提供商、别名、策略和配置，也会拒绝恢复操作。提供商密钥、虚拟密钥和角色仍保留在本地，你可以对其进行更改。

Gateway Cloud 无法添加或更改提供商。已发布策略中的提供商必须与实例中的提供商相同。要更改提供商，请执行以下操作：

1. 从实例中移除三个 `HYBRID` 相关设置，然后重启实例。
2. 在本地更改提供商。
3. 发布新配置。
4. 恢复这些设置，然后再次重启实例。

### 连接中断

每次同步成功后，策略的有效期都会延长至五分钟；如果 `Validity` 更短，则以该值为准。如果连接中断，实例会继续使用上次的策略，直到有效期结束。此后，实例会拒绝所有请求并返回状态码 403，`GET /readyz` 则返回 503。同步成功后，实例会恢复服务。

### 查看状态和用量

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

结果包含上次上报的状态、`reportedUnix` 中的上报时间，以及最多 168 小时的每小时用量。状态可能已过时，请检查其上报时间。要获取更早的用量，请在实例 ID 后面加上返回结果中最早一小时的 Unix 时间戳（以秒为单位）。

如果报告连续多次发送失败，实例会将其暂存。解决问题后，在 **Hybrid** 选项卡中使用**按 ID 重试发送**，或使用 `hybrid.replay` 并提供 `HeldIDs` 中的 `ID`。

### Gateway Cloud 接收的数据 {#hybrid-data}

- 已发布的配置。
- 状态：策略版本、上次同步时间、过期时间、服务状态、同步失败情况和暂存的报告数量。
- 整个实例每小时的用量：请求数、输入令牌数、输出令牌数和费用。

Gateway Cloud 不接收提示词、响应、提供商密钥、虚拟密钥，也不接收单个密钥或客户的用量。

### 轮换连接凭据或撤销连接

- `delino-gateway cloud rotate "$installation" --json` 会替换令牌和签名密钥。旧值会立即失效，因此请在当前策略过期之前为每个进程设置新值。
- `delino-gateway cloud revoke "$installation"` 会永久注销该实例。实例最多可以继续使用上次的策略五分钟。要在不使用 Gateway Cloud 的情况下运行实例，请移除 `HYBRID` 相关设置并重启实例。实例会保留上次的策略作为本地配置。

## 后续步骤

- [安全与数据](/zh-Hans/guide/gateway/security)比较了所有模式的数据存储方式。
- [命令参考](/zh-Hans/guide/gateway/cli)列出了云端命令。
