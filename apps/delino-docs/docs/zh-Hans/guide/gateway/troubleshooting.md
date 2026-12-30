# 故障排查

查找您看到的消息、状态码或错误代码。每个条目都列出了原因和解决方法。

以下两种工具可以解答大多数有关请求被拒绝的问题：

- 响应的 `X-Delino-Gateway-Code` 响应头会指明错误。[推理 API](/zh-Hans/guide/gateway/inference-api#errors) 列出了所有错误代码。
- [模拟](/zh-Hans/guide/gateway/routing#simulate)会显示每条路由被拒绝的原因。

## 网关无法启动 {#start}

对于所有问题，`serve` 都会输出同一条消息：`gateway failed. Check the installation settings, database and listener`。请按以下顺序排查原因：

1. **数据库：** 在同一台主机或同一个容器中，使用 `psql "$DATABASE_URL"` 连接数据库。数据库角色必须有权创建表。在容器中，`127.0.0.1` 指向的不是宿主机。
2. **安装实例密钥：** 以下命令必须输出 `32`：

   ```sh
   printf '%s' "$MASTER_KEY" | openssl base64 -d -A | wc -c
   ```

   此密钥还必须是创建数据库内容时使用的密钥。使用其他密钥也会出现同一条消息。

3. **监听地址：** 其他进程可能占用了 `ADDR` 指定的端口。
4. **保留时长：** `REQUEST_TTL`、`USAGE_TTL`、`AUDIT_TTL` 和 `IDEMPOTENCY_TTL` 必须为正值，单位为 `h`、`m` 或 `s`。`30d` 无效。
5. **可选设置：** 移除 `OIDC_ISSUER`、`OIDC_CLIENT_ID`、`HYBRID`、`PUBLIC_ORIGIN`、`OPENAI_BILLING`、`STOP_ATTEMPTS`、`TRUSTED_PROXY`、`MODELS_DEV_URL` 和 OTLP 端点，然后逐一添加回来。网关启动时，OIDC 签发者必须能够响应请求。

| 消息                                                                                                     | 原因和解决方法                                                                                                      |
| -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| `incompatible installation state. Use a new database for Delino Gateway`                                 | 该数据库属于另一款较早的产品。请使用空数据库。                                                                      |
| `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login` | 设置不正确、密码不足 12 字节、电子邮件地址无效，或所有者已存在。                                                    |
| `This Gateway build includes the API and CLI only.`                                                      | 构建此可执行文件时未包含控制台。请使用发布版本，或[在构建时包含控制台](/zh-Hans/guide/gateway/installation#build)。 |

如果网关无法读取数据库，`GET /readyz` 会返回 503。使用 [Hybrid](/zh-Hans/guide/gateway/cloud#hybrid) 时，如果没有有效策略，也会返回 503。

## CLI 错误

| 消息                                                                          | 原因和解决方法                                                                                                                                                                                                                                  |
| ----------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `gateway connection failed. Check the URL and action outcome before retrying` | 地址不正确、服务器未运行，或调用耗时超过两分钟。再次提交更改之前，请检查更改是否已保存。                                                                                                                                                        |
| `use HTTPS or a local HTTP URL with a loopback IP address`                    | 请使用 `http://127.0.0.1:8080`，而不是 `http://localhost:8080`。对于其他主机，请使用 HTTPS。                                                                                                                                                    |
| `pipe a password or set DELINO_GATEWAY_PASSWORD to avoid terminal echo`       | 该命令不会提示输入密码。请[通过管道传入密码](/zh-Hans/guide/gateway/cli#session)。                                                                                                                                                              |
| `sign in again or check the service account token`                            | 会话已在 12 小时后过期、`DELINO_GATEWAY_TOKEN` 为空，或令牌已被吊销。                                                                                                                                                                           |
| `access denied. Check the workspace and role grants`                          | 您的[角色](/zh-Hans/guide/gateway/access#roles)无权执行该操作，或 `DELINO_GATEWAY_WORKSPACE` 缺失或不正确。启用 Hybrid 时，在本地更改策略的操作也会被拒绝。                                                                                     |
| `check the action name and input fields`                                      | 操作不存在、字段名或值不正确，或 JSON 引用了不存在的对象。字段名以大写字母开头。同一行中的 `message`、`field` 和 `hint` 会说明问题。`field` 是输入中的路径，例如 `/Routes/0/Provider`。`delino-gateway actions <action>` 会显示允许使用的字段。 |
| `refresh the current state before submitting changes`                         | 对象已存在，或配置在预览后发生了变化。请读取当前状态，然后重试。                                                                                                                                                                                |
| `input must be one JSON object`                                               | 输入为空、不是 JSON，或是一个列表。                                                                                                                                                                                                             |

在高于 0.4.0 的版本中，如果您可以通过修改输入来解决问题，`invalid_argument` 错误会指明字段和问题。常见原因如下：

- `provider.set`：基础 URL 对非本地主机使用了 HTTP，或包含查询参数。也可能是提供商已有密钥，而您更改了基础 URL。
- `provider.delete`：仍有路由或提供商密钥在使用该提供商。
- `alias.set`：提供商不存在、提供商要求使用密钥但路由未配置密钥、提供商密钥属于其他提供商，或别名混用了模拟路由和真实路由。如果两条路由的提供商、密钥、模型和版本都相同，也会被拒绝。
- `policy.set`：某个预算窗口未设置 `TimeZone`，或 `Reset` 的格式不是 `HH:MM`。也可能是 `Priorities` 包含队列未定义的优先级类别。
- `monitor.configure`：目标地址未列在此工作区的 `WEBHOOKS` 中。
- `config.preview`：文档包含名称像机密信息的字段（例如 `api_key`）或未知字段。

## 应用程序收到错误

### 400 `invalid_request`

网关只接受各 API 定义的字段，其他字段会被拒绝。请移除原生 API 不支持的字段和查询参数。常见原因是工作区没有默认别名，而请求未指定 `model`。在 0.3.0 及更早版本中，[Anthropic SDK](/zh-Hans/guide/gateway/applications) 的 `client.beta` 方法也是原因之一。

### 401 `authentication`

- 虚拟密钥不正确、已过期或已被吊销。签发的令牌以 `dgv_` 或 `dge_` 开头。
- 应用程序发送了两份不同的凭据，例如分别放在 `Authorization` 和 `X-Api-Key` 中。
- 运行的临时密钥需要 `X-Delino-Gateway-Run` 请求头。已停止的运行不接受任何请求。
- 管理令牌（`dgs_` 或 `dgsa_`）不能用于推理。

### 401 或 403 `upstream_failure`

提供商拒绝了提供商密钥或请求，且没有其他路由可以处理该请求。请在提供商处检查密钥，并[保存新机密](/zh-Hans/guide/gateway/providers#rotate)。`credential.list` 会显示密钥是否[已被封禁](/zh-Hans/guide/gateway/routing#blocked-keys)。

### `credential_exhausted`

提供商账号的余额或配额已用尽，或账号没有订阅。这与网关的预算无关。请在提供商处解决账号问题，然后使用相同的名称重新保存提供商密钥。网关会立即使用该密钥。

### 402 `budget_exhausted`

预算已用尽，或已达到累计用量上限。请使用该密钥调用 `policy.get`，并查看**健康状态**中的**预算告警**。结果不确定的请求会占用部分预算，请[结算这些请求](/zh-Hans/guide/gateway/usage#settle)。请提高限额，或等待下一个周期。

### 403 `permission_denied`

- 虚拟密钥的所有者不再拥有工作区的 `use` 权限。
- 内容规则或工具规则阻止了请求。请求的 `Events` 会显示该规则。
- 密钥策略未为客户请求头设置 `TrustedCustomer`，或不允许使用该优先级类别。
- 使用 Hybrid 时，策略已过期。

### 422 `no_eligible_route` {#denied}

别名不存在，或没有路由可以处理该请求。请模拟请求，并在 `Denied` 中查找原因：

| 原因                                              | 解决方法                                                                                                                                                         |
| ------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Denied` 中没有条目                               | 别名不正确。                                                                                                                                                     |
| `unsupported:/v1/...`                             | 将该路径添加到提供商的 `Operations` 中。                                                                                                                         |
| `unsupported:streaming`、`unsupported:tools` 等   | 如果模型支持该功能，请将其添加到路由的 `Features` 中。                                                                                                           |
| `context_limit`                                   | 设置路由的 `Context`。如果已设置，则说明输入和最大输出的总量过大。                                                                                               |
| `model_denied`、`provider_denied`                 | 策略或虚拟密钥不允许使用该路由。`Models` 必须包含提供商的模型 ID，而不是别名。                                                                                   |
| `region_denied`、`retention_denied`、`local_only` | 访问规则与 `Region`、`RetentionDays` 或提供商不匹配。                                                                                                            |
| `ip_denied`                                       | 客户端地址不在 `CIDRs` 中。使用代理时，此地址为代理的地址。                                                                                                      |
| `credential_grant_denied`                         | 提供商密钥仅限用于其他用户、虚拟密钥或模型。                                                                                                                     |
| `credential_unavailable`                          | 提供商密钥缺失，或其密钥存储在过去 30 秒内未响应。                                                                                                               |
| `pool_owner_denied`、`account_owner_denied`       | 虚拟密钥的所有者与[账号池或账号](/zh-Hans/guide/gateway/account-pools#rules)的所有者不同。                                                                       |
| `key_holder_denied`                               | 虚拟密钥由他人签发、轮换或派生，或者由旧版本签发。请自行[轮换密钥](/zh-Hans/guide/gateway/virtual-keys#rotate)。                                                 |
| `account_owner_unavailable`                       | 所有者在工作区中没有 `use` 权限，或者进行过密码恢复。恢复后，请[重新确认账号](/zh-Hans/guide/gateway/account-pools#manage)。                                     |
| `model_not_offered`                               | 账号的提供商未列出该模型。请查看 `model.list`，或将名称添加到[账号池](/zh-Hans/guide/gateway/account-pools#pool)的 `Models` 中。                                 |
| `pool_without_accounts`                           | 账号池为空。请[连接账号](/zh-Hans/guide/gateway/account-pools#connect)。                                                                                         |
| `key_unavailable`                                 | 提供商密钥[已被封禁](/zh-Hans/guide/gateway/routing#blocked-keys)。`credential.list` 中的 `Block` 会显示原因和结束时间。                                         |
| `quota_exhausted`                                 | 提供商报告配额已用尽。请等待**提供商密钥**中显示的重置时间。                                                                                                     |
| `provider_unhealthy`                              | 模型连续多次失败。冷却时间结束后网关会再次尝试；[健康探测](/zh-Hans/guide/gateway/routing#health)成功可以让它更早恢复。在 0.7.1 及更早版本中，只能通过探测恢复。 |
| `stale_model`                                     | 上次同步模型列表失败，或模型已不在列表中。请重新[同步](/zh-Hans/guide/gateway/providers#models)。                                                                |
| `retired_model`                                   | 已过停用日期。请绑定其他模型。                                                                                                                                   |

如果模拟找到了路由，但 `Denial` 中包含 `budget exhausted` 或 `rate limit reached` 等文本，则说明请求因触及限额而被拒绝。

### 429

`rate_limit` 可能来自网关的 `RPM` 或 `TPM` 限制，也可能来自提供商。如果来自提供商，请求日志中会显示一次状态码为 429 的尝试。当所有路由都因提供商限制或[不健康的模型](/zh-Hans/guide/gateway/routing#health)而等待时，网关也会返回此代码。请按 `Retry-After` 给出的时间等待。对于 `capacity`，请提高 `Concurrency` 或启用[队列](/zh-Hans/guide/gateway/policies#queue)。对于 `queue_full` 和 `queue_expired`，请提高并发数或队列限额。

### 502 `uncertain` 和 504 `timeout`

提供商可能已经完成了处理。再次发送请求之前，请查看提供商的用量记录，并[结算该请求](/zh-Hans/guide/gateway/usage#settle)。

如果长响应总是在 120 秒后结束，请同时增大[工作区](/zh-Hans/guide/gateway/configuration#settings)和别名下每条路由的 `TimeoutSeconds` 值。

### 503 `price_unknown`

路由未设置输入或输出价格，或请求包含无法估算费用的文件。请在路由或模型目录中设置价格。对于免费模型，请参阅[价格为零](/zh-Hans/guide/gateway/providers#zero-prices)。

### 503 `verification_failed`

网关无法使用数据库，或正在关闭。请检查 `GET /readyz`。

## 控制台

| 问题                                               | 原因和解决方法                                                                                                                                               |
| -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| 重新加载后再次打开登录页面                         | 会话已过期，或浏览器阻止了 Cookie 或标签页存储。每个浏览器标签页都有独立的会话。接受邀请、重置密码或通过 OIDC 登录后，重新加载页面总会结束该标签页中的会话。 |
| `No workspace selected.`                           | 您没有任何涵盖工作区的角色。请联系管理员为您分配角色。                                                                                                       |
| `Stale data. Refresh to check for changes.`        | 页面数据已超过一分钟未更新。请选择**刷新**。                                                                                                                 |
| 看不到其他人能看到的按钮                           | 您的角色没有相应权限。                                                                                                                                       |
| 测试后**用量**页面为空                             | 模拟请求不计入用量。请查看**请求**。                                                                                                                         |
| `That provider already exists. Choose a new name.` | 控制台不会替换已有的提供商。请在 CLI 中使用 [`provider.set`](/zh-Hans/guide/gateway/providers)。                                                             |

## 收不到告警

1. 打开**健康状态**，然后打开**告警规则与 Webhook**。被保留的投递已用尽所有尝试次数。请修复接收端的问题，然后重试投递该事件。
2. 如果没有投递记录，则说明条件未发生，或规则在条件发生之后才开始生效。预算规则在每个预算周期发送一次事件。
3. 确保所有进程的 `WEBHOOKS` 设置相同。
4. 接收端必须在 10 秒内返回 200 至 299 之间的状态码。

## 自有账号和 AI 智能体 {#accounts}

| 问题                                               | 原因和解决方法                                                                                                                                 |
| -------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| 执行 `account connect` 后显示 `Result: unverified` | 密钥已保存，但尚无法确认提供商是否接受。请稍后查看 `delino-gateway account status`，或添加 `--test` 发送一个真实请求（可能会产生费用）。       |
| `Result: rejected`，或状态为 `reconnect_needed`    | 提供商拒绝了密钥，或密钥已过期。请创建新密钥，并使用 `delino-gateway account reconnect <name>`。                                               |
| 命令要求作出声明，且未保存任何内容                 | 请阅读提供商的条款。如果声明对您的账号属实，请添加 `--own-account`。                                                                           |
| 本地页面无法打开                                   | 该页面只能在运行命令的计算机上打开，有效时间为 10 分钟。在远程计算机上，请使用终端或 `--stdin`。                                               |
| 自有账号未显示金额或已用比例                       | 模型没有价格，或套餐没有费用和 `LimitUSD`。请[填写套餐信息](/zh-Hans/guide/gateway/account-pools#plan)。                                       |
| 智能体看不到网关的工具                             | 执行 `mcp install` 后请重启客户端。使用 `delino-gateway whoami` 检查登录信息。服务器使用已保存的登录信息，只有在客户端转发时才能获得环境变量。 |
| `this action needs a server with --allow <level>`  | MCP 服务器的[级别](/zh-Hans/guide/gateway/ai-agents#levels)过低。如果您同意该更改，请以此级别重新运行 `mcp install`。                          |

## 获取帮助

[在 GitHub 上提交问题](https://github.com/delinoio/mono/issues/new)。请提供版本、请求 ID、预期结果、实际结果以及使用虚构数据的简短示例。请勿包含令牌、提示词、提供商密钥或完整配置。
