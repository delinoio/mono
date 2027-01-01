# 命令参考

`delino-gateway` 将服务器和管理工具集成在一个可执行文件中。`init` 以及 `service.create` 的 `ExpiresAt` 字段在 0.3.0 版本中加入。以下功能需要 0.4.0 或更高版本：`setup`、`whoami`、`logout`，选项 `--save` 和 `--token`，用于价格审核的操作，以及 `CachedUSD`、`CacheWriteUSD`、`Tiers` 和 `Clear` 字段。`actions` 以及用于账号和账号池的操作需要 0.5.0 或更高版本。`account`、`skill` 需要 0.6.0 或更高版本。`DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` 需要 0.7.0 或更高版本。

## 命令

| 命令                                                                   | 功能                                                                                                        |
| ---------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                 | 启动服务器。服务器会读取[设置](/zh-Hans/guide/gateway/settings)。                                           |
| `delino-gateway bootstrap <email>`                                     | 为新的安装实例创建所有者，仅可执行一次。此命令直接连接数据库。                                              |
| `delino-gateway init [<directory>]`                                    | 生成 [Docker Compose 安装实例](/zh-Hans/guide/gateway/docker-compose)。                                     |
| `delino-gateway login <email>`                                         | 登录并输出个人会话。                                                                                        |
| `delino-gateway whoami`                                                | 检查[已保存的登录信息](#saved-login)，并显示对应的账号和工作区。                                            |
| `delino-gateway logout`                                                | 结束会话并删除已保存的登录信息。                                                                            |
| `delino-gateway rpc <action> [--input <file>]`                         | 执行一个[管理操作](#actions)。                                                                              |
| `delino-gateway actions [<action>]`                                    | 列出管理操作，或显示某个操作的输入架构和示例。                                                              |
| `delino-gateway setup <client> --model <alias>`                        | 将 [Claude Code、Codex 或 OpenCode](/zh-Hans/guide/gateway/applications#coding-agents) 配置为使用某个别名。 |
| `delino-gateway account connect <service> --name <name> --pool <pool>` | 连接一个[自有账号](/zh-Hans/guide/gateway/account-pools#connect)。                                          |
| `delino-gateway account list`                                          | 列出账号及其状态和后续步骤。                                                                                |
| `delino-gateway account status [<name>]`                               | 显示套餐、用量窗口和所有后续步骤。                                                                          |
| `delino-gateway account reconnect <name>`                              | 更换账号的密钥。                                                                                            |
| `delino-gateway account remove <name>`                                 | 从网关中删除账号。                                                                                          |
| `delino-gateway account help`                                          | 输出 `account` 命令的所有选项。                                                                             |
| `delino mcp [--allow <level>]`                                         | 运行供 AI 智能体使用的 [MCP 服务器](/zh-Hans/guide/gateway/ai-agents)。                                     |
| `delino mcp install <client>`                                          | 在 Claude Code、Codex 或 OpenCode 中注册 MCP 服务器。                                                       |
| `delino-gateway skill`                                                 | 输出[智能体技能](/zh-Hans/guide/gateway/ai-agents#skill)。                                                  |
| `delino-gateway skill install <client>`                                | 为一个客户端安装智能体技能。                                                                                |
| `delino-gateway cloud login`                                           | 登录 [Gateway Cloud](/zh-Hans/guide/gateway/cloud) 并输出访问令牌。                                         |
| `delino-gateway cloud whoami`                                          | 检查已保存的 Gateway Cloud 登录信息。                                                                       |
| `delino-gateway cloud logout`                                          | 吊销并删除已保存的 Gateway Cloud 登录信息。                                                                 |
| `delino-gateway cloud rpc <action> [--input <file>]`                   | 在 Gateway Cloud 中执行一个管理操作。                                                                       |
| `delino-gateway cloud register <name>`                                 | 为 Hybrid 注册一个安装实例。                                                                                |
| `delino-gateway cloud list`                                            | 列出您的安装实例。                                                                                          |
| `delino-gateway cloud get <id> [<before-unix>]`                        | 显示安装实例的策略、状态和用量。                                                                            |
| `delino-gateway cloud publish <id> <expected-version> --input <file>`  | 发布策略。                                                                                                  |
| `delino-gateway cloud rotate <id>`                                     | 更换安装实例的凭据。                                                                                        |
| `delino-gateway cloud revoke <id>`                                     | 永久终止注册。                                                                                              |
| `delino-gateway version`                                               | 输出版本号。                                                                                                |
| `delino-gateway help`                                                  | 输出命令列表。                                                                                              |

在 `delino-gateway` 命令后加上 `-h`、`--help` 或 `--version` 只会输出帮助信息或版本号，不会执行该命令。`delino mcp` 支持 `-h` 和 `--help`，但不支持 `--version`。

`<client>` 为 `claude-code`、`codex` 或 `opencode`。对于 Gateway Cloud，请在 `setup`、`account`、`delino mcp` 和 `delino mcp install` 中添加 `--cloud`。

## 选项

| 选项               | 默认值                                                                     | 含义                                                                                                                                                           |
| ------------------ | -------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--input <file>`   | `{}`                                                                       | 包含一个 JSON 对象的文件，大小上限为 64 MiB。使用 `-` 从标准输入读取。仅适用于 `rpc`、`cloud rpc` 和 `cloud publish`。网关还会限制承载它的[请求](#api)的大小。 |
| `--save`           | 关闭                                                                       | 保存登录信息。仅适用于 `login` 和 `cloud login`。                                                                                                              |
| `--token`          | 关闭                                                                       | 从标准输入读取服务账号的令牌。仅适用于 `login` 和 `cloud login`，且须与 `--save` 一起使用。                                                                    |
| `--cloud`          | 关闭                                                                       | 使用 Gateway Cloud 及其登录信息。仅适用于 `setup`、`account`、`delino mcp` 和 `delino mcp install`。                                                           |
| `--dry-run`        | 关闭                                                                       | 显示更改，但不写入任何内容。仅适用于 `init`、`setup`、`delino mcp install` 和 `skill install`。                                                                |
| `--undo`           | 关闭                                                                       | 恢复以前的状态。仅适用于 `setup`、`delino mcp install` 和 `skill install`。                                                                                    |
| `--json`           | 关闭                                                                       | 以 JSON 格式输出结果和错误信息。仅适用于 `delino-gateway` 命令；`delino mcp install` 使用 `--output json`，而 `delino mcp` 不支持 JSON 输出。                  |
| `--url <url>`      | `DELINO_GATEWAY_URL`、已保存登录信息中的服务器，或 `http://127.0.0.1:8080` | 网关地址。对于 `cloud` 命令以及使用 `--cloud` 时，默认值为 `https://gateway.api.delino.io`。                                                                   |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE`，或已保存登录信息中的工作区                     | 执行操作的工作区。`cloud` 命令不使用该变量。                                                                                                                   |

地址必须使用 HTTPS。只有使用环回 IP 地址（例如 `127.0.0.1`）时才能使用 HTTP。不接受主机名 `localhost`。

## 环境变量

| 变量                                   | 含义                                                                                                                               |
| -------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_URL`                   | `login`、`rpc` 及其他管理命令使用的自有安装实例地址。                                                                              |
| `DELINO_GATEWAY_TOKEN`                 | `rpc`、`actions`、`account`、`delino mcp` 等命令使用的个人会话或服务账号令牌。如果未设置，则使用[已保存的登录信息](#saved-login)。 |
| `DELINO_GATEWAY_WORKSPACE`             | 上述命令使用的工作区 ID。                                                                                                          |
| `DELINO_GATEWAY_PASSWORD`              | `bootstrap` 和 `login` 使用的密码。如果未设置，请通过管道传入密码。                                                                |
| `DELINO_GATEWAY_KEY`                   | 用于 `setup` 的虚拟密钥。                                                                                                          |
| `DELINO_GATEWAY_PROVIDER_KEY`          | 用于 `account connect` 和 `account reconnect` 的提供商密钥。                                                                       |
| `DELINO_GATEWAY_CLOUD_TOKEN`           | `cloud` 命令和 `--cloud` 使用的访问令牌或服务令牌。                                                                                |
| `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` | 您在 Gateway Cloud 中的组织 ID。CLI 在向 Gateway Cloud 发送请求时会附带该 ID。                                                     |
| `DELINO_GATEWAY_LOGTO_ENDPOINT`        | `cloud login` 使用的登录端点。                                                                                                     |
| `DELINO_GATEWAY_LOGTO_APP_ID`          | `cloud login` 使用的应用 ID。                                                                                                      |
| `DELINO_GATEWAY_LOGIN_STORE`           | `keychain`（默认值）或 `file`。[登录信息的保存位置](#saved-login)。                                                                |
| `NO_COLOR`                             | 设置为任意值即可关闭错误信息的彩色显示。                                                                                           |

命令不会在终端中提示您输入密码。只有使用 `--save` 时才会保存登录信息。

## 保存登录信息 {#saved-login}

使用 `--save` 后，后续命令无需设置环境变量即可使用已保存的登录信息及其对应的服务器和工作区：

```bash
read -rs -p 'Password: ' password
printf '%s\n' "$password" |
  delino-gateway login <email> --save --url https://gateway.example.org
unset password
delino-gateway whoami
delino-gateway rpc policy.get
```

个人会话在 12 小时后结束。对于 AI 智能体或其他程序，请保存[服务账号](/zh-Hans/guide/gateway/access#service-accounts)的令牌。命令会从标准输入读取令牌：

```sh
delino-gateway login --token --save --url https://gateway.example.org < <token-file>
```

- CLI 将登录信息保存在操作系统的钥匙串中。如果没有可用的钥匙串，CLI 会将令牌以未加密的形式写入配置目录（例如 `~/.config`）下的 `delino-gateway/logins.json`，并通知您。只有当前用户可以读取该文件。
- 如果计算机的钥匙串处于锁定状态（例如用于定时任务），请在登录时设置 `DELINO_GATEWAY_LOGIN_STORE=file`。
- CLI 只会将令牌发送到保存该令牌时指定的 URL。`DELINO_GATEWAY_TOKEN` 的优先级高于已保存的登录信息。
- `whoami` 检查登录信息，并显示服务器、账号、工作区和到期日期。此命令绝不会显示令牌。
- `logout` 结束服务器上的会话并删除已保存的登录信息。此命令不会吊销服务账号的令牌。
- `cloud login`、`cloud whoami` 和 `cloud logout` 对 [Gateway Cloud](/zh-Hans/guide/gateway/cloud#sign-in) 执行相同的操作。

## 在终端中保持会话 {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

会话在 12 小时后过期。`login` 会选择您的第一个工作区。要列出您的所有工作区，请使用 `delino-gateway rpc identity.list`。对于程序，请使用[服务账号](/zh-Hans/guide/gateway/access#service-accounts)的令牌。

## 输出和退出状态

- 结果写入标准输出，错误信息写入标准错误。
- 不使用 `--json` 时，输出以操作的 `Request ID` 开头，每行显示一个字段。列表为空时输出 `No results.`
- 如果输入不正确，错误中会包含 `message` 和 `field`，通常还有 `hint`。`field` 是输入中的路径，例如 `/Routes/0/Provider`。
- 成功时退出状态为 0，发生任何错误时均为 1。
- 每次调用的时限为两分钟。命令不会重复调用。

如果在执行更改时连接中断，请先查看当前状态或[审计日志](/zh-Hans/guide/gateway/access#audit)，再重新提交更改。

## 管理操作 {#actions}

将所有字段作为一个 JSON 对象发送。字段名以大写字母开头。列表操作会返回工作区中的所有条目，不支持分页。

**权限**列列出了在工作区中执行操作所需的[权限](/zh-Hans/guide/gateway/access#roles)。

网关可以描述自身的操作。两条命令都使用[已保存的登录信息](#saved-login)或 `DELINO_GATEWAY_TOKEN`。第一条命令列出所有操作及其权限，第二条命令显示某个操作的输入架构和示例：

```bash
delino-gateway actions
delino-gateway actions alias.set
```

使用 `--json` 时，说明中还会显示哪些字段包含机密，以及操作是否可用、是否具有破坏性。

### 提供商和模型

| 操作                | 权限          | 输入                                                                                                                                                                                                    |
| ------------------- | ------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                                                                                                                                 |
| `provider.list`     | `view`        | 无                                                                                                                                                                                                      |
| `provider.set`      | `manage_keys` | [提供商字段](/zh-Hans/guide/gateway/providers#fields)、`CreateOnly`                                                                                                                                     |
| `provider.delete`   | `manage_keys` | `Name`                                                                                                                                                                                                  |
| `credential.list`   | `view`        | 无                                                                                                                                                                                                      |
| `credential.set`    | `manage_keys` | `Name`、`Provider`、`Secret` 或 `Ref`，以及[限制条件](/zh-Hans/guide/gateway/providers#restrict)。对于[自有账号](/zh-Hans/guide/gateway/account-pools#plan)，还可使用 `OwnAccount`、`Plan`、`ExpiresAt` |
| `credential.revoke` | `manage_keys` | `Name`                                                                                                                                                                                                  |
| `account.connect`   | `manage_keys` | `Service`、`Name`、`Pool`、`Secret` 或 `Ref`、`OwnAccount`、`Tier`、`Plan`、`ExpiresAt`                                                                                                                 |
| `account.usage`     | `view`        | 无                                                                                                                                                                                                      |
| `pool.list`         | `view`        | 无                                                                                                                                                                                                      |
| `pool.set`          | `manage_keys` | `Name`、`Strategy`、`Members`、`Models`                                                                                                                                                                 |
| `pool.delete`       | `manage_keys` | `Name`                                                                                                                                                                                                  |
| `model.sync`        | `manage_keys` | `Provider`、`Key`                                                                                                                                                                                       |
| `model.list`        | `view`        | `Provider`                                                                                                                                                                                              |
| `model.status`      | `view`        | `Provider`                                                                                                                                                                                              |
| `model.set`         | `manage`      | `Provider`、`ID`、`InputUSD`、`OutputUSD`、`CachedUSD`、`CacheWriteUSD`、`Tiers`、`Context`、`Features`、`RetiresAt`、`Deprecated`、`Replacement`、`Clear`                                              |
| `model.review`      | `view`        | `Provider`、`All`。列出等待处理的[价格变更](/zh-Hans/guide/gateway/providers#price-review)                                                                                                              |
| `model.resolve`     | `manage`      | `Provider`、`ID`、`Proposal`、`Decision`：`accept` 或 `keep`                                                                                                                                            |
| `model.compare`     | `view`        | `Models`：包含 2 到 32 个对象的列表，每个对象包含 `Provider` 和 `ID`                                                                                                                                    |
| `model.retirements` | `view`        | `Days`（0 到 3650）、`Provider`                                                                                                                                                                         |

### 别名、策略和配置

| 操作                   | 权限                      | 输入                                                                                                               |
| ---------------------- | ------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `alias.list`           | `view`                    | 无                                                                                                                 |
| `alias.set`            | `manage`                  | `Name`、`Routes`、`Rules`、`Strategy`、`LocalOnly`                                                                 |
| `alias.delete`         | `manage`                  | `Name`                                                                                                             |
| `simulate`、`estimate` | `use`                     | `Key`、`Model`、`Text` 或 `Body`，以及 `Path`、`MaxTokens`、`IP`、`Task`、`Session`、`Run`、`Customer`、`Priority` |
| `policy.get`           | `view`                    | `Key`、`Customer`                                                                                                  |
| `policy.set`           | `manage`                  | `Key` 或 `Customer`、`Access`、`Limits`、`Guard`、`Priorities`、`TrustedCustomer`                                  |
| `config.get`           | `view`                    | 无                                                                                                                 |
| `config.preview`       | `manage`                  | `YAML`                                                                                                             |
| `config.apply`         | `manage` 和 `manage_keys` | `YAML`、`Confirmation`                                                                                             |
| `config.history`       | `view`                    | 无                                                                                                                 |
| `config.rollback`      | `manage` 和 `manage_keys` | `Version`、`Confirmation`                                                                                          |
| `config.import`        | `manage`                  | `YAML`                                                                                                             |
| `cache.invalidate`     | `manage`                  | 无                                                                                                                 |
| `backup.create`        | `view` 和 `manage_keys`   | `Password`                                                                                                         |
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
| `key.derive`              | `manage` 和 `use` | `KeyID`、`ExpiresAt`、`Name`、`RunID`，以及 `key.issue` 的限制字段                    |
| `key.revoke`              | `manage`          | `KeyID`、`VersionID`                                                                  |
| `run.start`               | `use`             | `KeyID`、`ParentID`、`Runtime`、`Requests`、`Tokens`、`MicroUSD`                      |
| `run.list`                | `view`            | 无                                                                                    |
| `run.get`                 | `view`            | `RunID`                                                                               |
| `tool.record`             | `use`             | `RunID`、`RequestID`、`CallID`、`Name`、`DurationMS`、`Outcome`、`Rule`               |
| `run.stop`、`run.confirm` | `manage`          | `RunID`                                                                               |

### 请求、用量和监控

| 操作                                         | 权限     | 输入                                                                     |
| -------------------------------------------- | -------- | ------------------------------------------------------------------------ |
| `request.list`                               | `view`   | 无                                                                       |
| `request.get`                                | `view`   | `ID`                                                                     |
| `playground`                                 | `use`    | `Token`、`Models`、`Text`、`Confirm`                                     |
| `shadow.compare`                             | `view`   | `From`、`To`                                                             |
| `video.cancel`                               | `manage` | `ID`、`Key`、`RunID`                                                     |
| `usage.get`、`usage.list`                    | `view`   | `From`、`To`、`GroupBy` 和[筛选条件](/zh-Hans/guide/gateway/usage#group) |
| `usage.reconcile`                            | `manage` | `ID`、`ChargeUSD`、`Input`、`Output`                                     |
| `billing.get`                                | `view`   | `Account`、`Provider`、`From`、`To`、`Currency`                          |
| `billing.set`                                | `manage` | `billing.get` 的字段以及 `MicroUSD`                                      |
| `budget.alerts`、`status.get`、`monitor.get` | `view`   | 无                                                                       |
| `monitor.configure`                          | `manage` | `Rules`、`Publish`                                                       |
| `monitor.replay`                             | `manage` | `ID`                                                                     |
| `audit.list`                                 | `manage` | 无。未指定工作区时，仅限安装实例所有者使用。                             |

### 账号和访问控制

这些操作无需指定工作区。网关会检查您在输入中指定的组织或团队中的角色。

| 操作                            | 可使用者                               | 输入                                                |
| ------------------------------- | -------------------------------------- | --------------------------------------------------- |
| `login`                         | 所有人                                 | `Email`、`Password`                                 |
| `accept`、`reset`               | 持有一次性令牌的人                     | `Token`、`Password`                                 |
| `oidc.login`                    | 拥有关联账号的人                       | `Token`                                             |
| `oidc.link`                     | 您的账号                               | `Token`                                             |
| `identity.list`、`session.list` | 您的账号                               | 无                                                  |
| `action.describe`               | 所有已登录的用户                       | `Action`                                            |
| `session.revoke`                | 您的账号                               | `ID`                                                |
| `organization.create`           | 安装实例所有者                         | `Name`                                              |
| `team.create`                   | 拥有组织的 `manage` 权限               | `Name`、`Organization`                              |
| `workspace.create`              | 拥有团队的 `manage` 权限               | `Name`、`Team`                                      |
| `invite`                        | 在相应范围内拥有 `manage_roles` 权限   | `Email`、`Scope`、`Role`                            |
| `role.bind`                     | 在相应范围内拥有 `manage_roles` 权限   | `User`、`Scope`、`Role`                             |
| `role.remove`                   | 在相应范围内拥有 `manage_roles` 权限   | `User`、`Scope`                                     |
| `team.transfer`                 | 在两个团队中均拥有 `manage_roles` 权限 | `User`、`Scope`、`Team`、`Role`                     |
| `service.create`                | 在相应范围内拥有 `manage_roles` 权限   | `Name`、`Scope`、`Role`、`Permissions`、`ExpiresAt` |
| `service.revoke`                | 创建者或拥有 `manage_roles` 权限的人   | `ID`                                                |
| `recover`                       | 安装实例所有者                         | `User`                                              |
| `hybrid.status`                 | 安装实例所有者                         | 无                                                  |
| `hybrid.replay`                 | 安装实例所有者                         | `ID`                                                |

服务账号可以使用 `identity.list` 和 `action.describe`，但不能使用此表中的其他操作。

## 直接调用管理 API {#api}

控制台和 CLI 使用相同的 API。程序可以通过 HTTP 和 JSON 调用该 API：

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` 是以 JSON 字符串表示的输入对象。每条消息的大小上限为 16 MiB。`backup.restore` 消息如果未压缩且来自已登录的调用方，大小上限为 64 MiB。
- 成功响应包含 `requestId` 和 `resultJson`。请将 `resultJson` 解码为 JSON。
- 发生错误时，`code` 包含 [Connect](https://connectrpc.com/docs/protocol/#error-codes) 错误码，`message` 包含网关错误码。`X-Request-ID` 响应头包含请求 ID。
- 如果输入不正确，错误详情中会包含说明和 `field`，通常还有 `hint`。

| `code`                | `message`                 | 含义                                                            |
| --------------------- | ------------------------- | --------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | 操作或字段未知，或使用了不允许的值。                            |
| `unauthenticated`     | `authentication_required` | 令牌缺失、错误或已过期。                                        |
| `permission_denied`   | `permission_denied`       | 当前角色不允许执行该操作，或对象属于其他范围。                  |
| `already_exists`      | `conflict`                | 对象已存在，或其当前状态不允许该更改。                          |
| `failed_precondition` | `preview_required`        | 确认值与当前状态不匹配。                                        |
| `resource_exhausted`  | `request_too_large`       | 请求超出了大小上限。没有任何更改。                              |
| `resource_exhausted`  | `archive_too_large`       | `backup.create` 无法返回符合大小上限的归档。                    |
| `resource_exhausted`  | `rate_limited`            | 密码、邀请或恢复尝试次数过多。请等待 `Retry-After` 指定的时间。 |
| `not_found`           | `resource_unavailable`    | 对象不存在。                                                    |
| `unavailable`         | `provider_unavailable`    | 无法读取提供商的模型列表。                                      |
| `unavailable`         | `state_unavailable`       | 数据库不可用。更改可能已保存。                                  |
