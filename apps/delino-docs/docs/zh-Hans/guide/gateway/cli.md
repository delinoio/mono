# 命令参考

`delino-gateway` 将服务器和管理工具集成在一个可执行文件中。`init` 和 `service.create` 的 `ExpiresAt` 选项需要使用高于 0.2.1 的版本。其他命令在 0.2.1 版本中均可使用。

## 命令

| 命令                                                                  | 功能                                                                    |
| --------------------------------------------------------------------- | ----------------------------------------------------------------------- |
| `delino-gateway serve`                                                | 启动服务器。服务器会读取[设置](/zh-Hans/guide/gateway/settings)。       |
| `delino-gateway bootstrap <email>`                                    | 为新安装的实例创建所有者，仅可执行一次。此命令直接连接数据库。          |
| `delino-gateway init [<directory>]`                                   | 写入 [Docker Compose 安装文件](/zh-Hans/guide/gateway/docker-compose)。 |
| `delino-gateway login <email>`                                        | 登录并输出个人会话。                                                    |
| `delino-gateway rpc <action> [--input <file>]`                        | 执行一个[管理操作](#actions)。                                          |
| `delino-gateway cloud login`                                          | 登录 [Gateway Cloud](/zh-Hans/guide/gateway/cloud) 并输出访问令牌。     |
| `delino-gateway cloud rpc <action> [--input <file>]`                  | 在 Gateway Cloud 中执行一个管理操作。                                   |
| `delino-gateway cloud register <name>`                                | 注册安装实例以使用混合模式。                                            |
| `delino-gateway cloud list`                                           | 列出你的安装实例。                                                      |
| `delino-gateway cloud get <id> [<before-unix>]`                       | 显示安装实例的策略、状态和用量。                                        |
| `delino-gateway cloud publish <id> <expected-version> --input <file>` | 发布策略。                                                              |
| `delino-gateway cloud rotate <id>`                                    | 替换安装实例的凭据。                                                    |
| `delino-gateway cloud revoke <id>`                                    | 永久撤销注册。                                                          |
| `delino-gateway version`                                              | 输出版本号。                                                            |
| `delino-gateway help`                                                 | 输出命令列表。                                                          |

在命令后添加 `-h`、`--help` 或 `--version` 时，只会输出帮助信息或版本号，不会执行该命令。

## 选项

| 选项               | 默认值                                          | 含义                                                                                                               |
| ------------------ | ----------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `--input <file>`   | `{}`                                            | 包含一个 JSON 对象的文件，最大为 32 MiB。使用 `-` 从标准输入读取。仅适用于 `rpc`、`cloud rpc` 和 `cloud publish`。 |
| `--json`           | 关闭                                            | 以 JSON 格式输出结果和错误。                                                                                       |
| `--url <url>`      | `DELINO_GATEWAY_URL` 或 `http://127.0.0.1:8080` | 网关地址。对于 `cloud` 命令，默认值为 `https://gateway.api.delino.io`。                                            |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE`                      | 执行操作的工作区。对于 `cloud rpc`，只能通过此选项指定工作区。                                                     |

地址必须使用 HTTPS。只有使用环回 IP 地址（例如 `127.0.0.1`）时才能使用 HTTP。不接受主机名 `localhost`。

## 环境变量

| 变量                            | 含义                                                                |
| ------------------------------- | ------------------------------------------------------------------- |
| `DELINO_GATEWAY_URL`            | `login` 和 `rpc` 使用的网关地址。                                   |
| `DELINO_GATEWAY_TOKEN`          | `rpc` 使用的个人会话令牌或服务账号令牌。                            |
| `DELINO_GATEWAY_WORKSPACE`      | `rpc` 使用的工作区 ID。                                             |
| `DELINO_GATEWAY_PASSWORD`       | `bootstrap` 和 `login` 使用的密码。如果未设置，请通过管道传入密码。 |
| `DELINO_GATEWAY_CLOUD_TOKEN`    | `cloud` 命令使用的访问令牌。                                        |
| `DELINO_GATEWAY_LOGTO_ENDPOINT` | `cloud login` 使用的登录端点。                                      |
| `DELINO_GATEWAY_LOGTO_APP_ID`   | `cloud login` 使用的应用 ID。                                       |
| `NO_COLOR`                      | 设为任意值即可关闭错误信息的彩色显示。                              |

此命令不会在终端中提示你输入密码，也不会将会话存储在文件中。

## 在终端中保留会话 {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

会话在 12 小时后过期。`login` 会选择你的第一个工作区。要列出你的所有工作区，请使用 `delino-gateway rpc identity.list`。对于程序，请使用[服务账号](/zh-Hans/guide/gateway/access#service-accounts)的令牌。

## 输出和退出状态

- 结果写入标准输出，错误写入标准错误。
- 不使用 `--json` 时，输出以操作的 `Request ID` 开头，每行显示一个字段。列表为空时输出 `No results.`
- 成功时退出状态为 0，发生任何错误时均为 1。
- 每次调用的时限为两分钟。命令不会自动重试调用。

如果在执行更改时连接中断，请先查看当前状态或[审计日志](/zh-Hans/guide/gateway/access#audit)，再重新提交更改。

## 管理操作 {#actions}

将所有字段作为一个 JSON 对象发送。字段名以大写字母开头。列表操作会返回工作区中的所有条目。不支持分页。

**权限**列列出了在工作区中执行操作所需的[权限](/zh-Hans/guide/gateway/access#roles)。

### 提供商和模型

| 操作                | 权限          | 输入                                                                                             |
| ------------------- | ------------- | ------------------------------------------------------------------------------------------------ |
| `catalog.search`    | `view`        | `Query`                                                                                          |
| `provider.list`     | `view`        | 无                                                                                               |
| `provider.set`      | `manage_keys` | [提供商字段](/zh-Hans/guide/gateway/providers#fields)、`CreateOnly`                              |
| `provider.delete`   | `manage_keys` | `Name`                                                                                           |
| `credential.list`   | `view`        | 无                                                                                               |
| `credential.set`    | `manage_keys` | `Name`、`Provider`、`Secret` 或 `Ref`，以及[限制条件](/zh-Hans/guide/gateway/providers#restrict) |
| `credential.revoke` | `manage_keys` | `Name`                                                                                           |
| `model.sync`        | `manage_keys` | `Provider`、`Key`                                                                                |
| `model.list`        | `view`        | `Provider`                                                                                       |
| `model.status`      | `view`        | `Provider`                                                                                       |
| `model.set`         | `manage`      | `Provider`、`ID`、`InputUSD`、`OutputUSD`、`Context`、`Features`、`RetiresAt`、`Replacement`     |
| `model.compare`     | `view`        | `Models`：包含 2 到 32 个对象的列表，每个对象都有 `Provider` 和 `ID`                             |
| `model.retirements` | `view`        | `Days`（0 到 3650）、`Provider`                                                                  |

### 别名、策略和配置

| 操作                   | 权限                      | 输入                                                                                                               |
| ---------------------- | ------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `alias.list`           | `view`                    | 无                                                                                                                 |
| `alias.set`            | `manage`                  | `Name`、`Routes`、`Rules`、`Strategy`、`LocalOnly`                                                                 |
| `alias.delete`         | `manage`                  | `Name`                                                                                                             |
| `simulate`, `estimate` | `use`                     | `Key`、`Model`、`Text` 或 `Body`，以及 `Path`、`MaxTokens`、`IP`、`Task`、`Session`、`Run`、`Customer`、`Priority` |
| `policy.get`           | `view`                    | `Key`、`Customer`                                                                                                  |
| `policy.set`           | `manage`                  | `Key` 或 `Customer`、`Access`、`Limits`、`Guard`、`Priorities`、`TrustedCustomer`                                  |
| `config.get`           | `view`                    | 无                                                                                                                 |
| `config.preview`       | `manage`                  | `YAML`                                                                                                             |
| `config.apply`         | `manage` 和 `manage_keys` | `YAML`、`Confirmation`                                                                                             |
| `config.history`       | `view`                    | 无                                                                                                                 |
| `config.rollback`      | `manage` 和 `manage_keys` | `Version`、`Confirmation`                                                                                          |
| `config.import`        | `manage`                  | `YAML`                                                                                                             |
| `cache.invalidate`     | `manage`                  | 无                                                                                                                 |
| `backup.create`        | `manage_keys`             | `Password`                                                                                                         |
| `backup.restore`       | `manage` 和 `manage_keys` | `Password`、`Archive`、`Confirmation`、`SourceWorkspace`、`GrantMappings`                                          |

### 虚拟密钥和运行

| 操作                      | 权限              | 输入                                                                                  |
| ------------------------- | ----------------- | ------------------------------------------------------------------------------------- |
| `key.list`                | `view`            | 无                                                                                    |
| `key.issue`               | `manage` 和 `use` | `Name`、`Owner`、`Models`、`Providers`、`Requests`、`Tokens`、`MicroUSD`、`ExpiresAt` |
| `key.update`              | `manage`          | `KeyID` 和要更改的字段                                                                |
| `key.rotate`              | `manage` 和 `use` | `KeyID`、`OverlapSeconds`                                                             |
| `key.schedule`            | `manage` 和 `use` | `KeyID`、`At`、`Destination`、`OverlapSeconds`                                        |
| `key.cancel`              | `manage`          | `KeyID`                                                                               |
| `key.derive`              | `manage` 和 `use` | `KeyID`、`ExpiresAt`、`Name`、`RunID`，以及 `key.issue` 的限制条件                    |
| `key.revoke`              | `manage`          | `KeyID`、`VersionID`                                                                  |
| `run.start`               | `use`             | `KeyID`、`ParentID`、`Runtime`、`Requests`、`Tokens`、`MicroUSD`                      |
| `run.list`                | `view`            | 无                                                                                    |
| `run.get`                 | `view`            | `RunID`                                                                               |
| `tool.record`             | `use`             | `RunID`、`RequestID`、`CallID`、`Name`、`DurationMS`、`Outcome`、`Rule`               |
| `run.stop`, `run.confirm` | `manage`          | `RunID`                                                                               |

### 请求、用量和监控

| 操作                                         | 权限     | 输入                                                                     |
| -------------------------------------------- | -------- | ------------------------------------------------------------------------ |
| `request.list`                               | `view`   | 无                                                                       |
| `request.get`                                | `view`   | `ID`                                                                     |
| `playground`                                 | `use`    | `Token`、`Models`、`Text`、`Confirm`                                     |
| `shadow.compare`                             | `view`   | `From`、`To`                                                             |
| `video.cancel`                               | `manage` | `ID`、`Key`、`RunID`                                                     |
| `usage.get`, `usage.list`                    | `view`   | `From`、`To`、`GroupBy` 和[筛选条件](/zh-Hans/guide/gateway/usage#group) |
| `usage.reconcile`                            | `manage` | `ID`、`ChargeUSD`、`Input`、`Output`                                     |
| `billing.get`                                | `view`   | `Account`、`Provider`、`From`、`To`、`Currency`                          |
| `billing.set`                                | `manage` | `billing.get` 的字段以及 `MicroUSD`                                      |
| `budget.alerts`, `status.get`, `monitor.get` | `view`   | 无                                                                       |
| `monitor.configure`                          | `manage` | `Rules`、`Publish`                                                       |
| `monitor.replay`                             | `manage` | `ID`                                                                     |
| `audit.list`                                 | `manage` | 无。未指定工作区时，仅安装实例所有者可使用。                             |

### 账号和访问权限

这些操作无需指定工作区。网关会检查你在输入中指定的组织或团队中的角色。

| 操作                            | 可使用者                                     | 输入                                                |
| ------------------------------- | -------------------------------------------- | --------------------------------------------------- |
| `login`                         | 所有人                                       | `Email`、`Password`                                 |
| `accept`, `reset`               | 持有一次性令牌的用户                         | `Token`、`Password`                                 |
| `oidc.login`                    | 已关联账号的用户                             | `Token`                                             |
| `oidc.link`                     | 你的账号                                     | `Token`                                             |
| `identity.list`, `session.list` | 你的账号                                     | 无                                                  |
| `session.revoke`                | 你的账号                                     | `ID`                                                |
| `organization.create`           | 安装实例所有者                               | `Name`                                              |
| `team.create`                   | 在组织中拥有 `manage` 权限的用户             | `Name`、`Organization`                              |
| `workspace.create`              | 在团队中拥有 `manage` 权限的用户             | `Name`、`Team`                                      |
| `invite`                        | 在该范围内拥有 `manage_roles` 权限的用户     | `Email`、`Scope`、`Role`                            |
| `role.bind`                     | 在该范围内拥有 `manage_roles` 权限的用户     | `User`、`Scope`、`Role`                             |
| `role.remove`                   | 在该范围内拥有 `manage_roles` 权限的用户     | `User`、`Scope`                                     |
| `team.transfer`                 | 在两个团队中均拥有 `manage_roles` 权限的用户 | `User`、`Scope`、`Team`、`Role`                     |
| `service.create`                | 在该范围内拥有 `manage_roles` 权限的用户     | `Name`、`Scope`、`Role`、`Permissions`、`ExpiresAt` |
| `service.revoke`                | 创建者或拥有 `manage_roles` 权限的用户       | `ID`                                                |
| `recover`                       | 安装实例所有者                               | `User`                                              |
| `hybrid.status`                 | 安装实例所有者                               | 无                                                  |
| `hybrid.replay`                 | 安装实例所有者                               | `ID`                                                |

服务账号可以使用 `identity.list`，但不能使用此表中的其他操作。

## 直接调用管理 API {#api}

控制台和 CLI 使用相同的 API。程序可以通过 HTTP 和 JSON 调用该 API：

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` 是以 JSON 字符串表示的输入对象。每条消息最大为 16 MiB。
- 成功响应包含 `requestId` 和 `resultJson`。请将 `resultJson` 解码为 JSON。
- 出错时，`code` 包含 [Connect](https://connectrpc.com/docs/protocol/#error-codes) 错误码，`message` 包含网关错误码。`X-Request-ID` 标头包含请求 ID。

| `code`                | `message`                 | 含义                                       |
| --------------------- | ------------------------- | ------------------------------------------ |
| `invalid_argument`    | `invalid_input`           | 操作或字段未知，或值不在允许范围内。       |
| `unauthenticated`     | `authentication_required` | 令牌缺失、错误或已过期。                   |
| `permission_denied`   | `permission_denied`       | 角色不允许执行此操作，或对象属于其他范围。 |
| `already_exists`      | `conflict`                | 对象已存在，或其当前状态不允许进行此更改。 |
| `failed_precondition` | `preview_required`        | 确认信息与当前状态不匹配。                 |
| `not_found`           | `resource_unavailable`    | 对象不存在。                               |
| `unavailable`         | `provider_unavailable`    | 无法读取提供商的模型列表。                 |
| `unavailable`         | `state_unavailable`       | 数据库不可用。更改可能已保存。             |
