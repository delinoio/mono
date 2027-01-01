# 使用 AI 智能体运维

Claude Code、Codex 或 OpenCode 等 AI 智能体可以替您运维网关。它能查明请求失败的原因、显示账号和费用、更改别名，并协助您连接账号。智能体绝不会获得提供商密钥。

本页介绍用于管理网关的智能体。要让智能体的模型请求经过网关，请[连接编程智能体](/zh-Hans/guide/gateway/applications#coding-agents)。要限制智能体的单次执行，请使用[智能体运行](/zh-Hans/guide/gateway/agent-runs)。

安装 [Delino CLI](/zh-Hans/guide/getting-started/downloads)，即可在自己的安装实例或 [Gateway Cloud](/zh-Hans/guide/gateway/cloud) 中使用 MCP。

## 连接 MCP 服务器 {#mcp}

`delino mcp` 是一个采用 Model Context Protocol（MCP）的本地服务器。它使用您[保存的登录信息](/zh-Hans/guide/gateway/cli#saved-login)，并调用与 CLI 相同的管理操作。

请用一个 `delino` 条目替换原有的服务器条目。使用 `--service gateway`、`--service ownsand`、`--service sandcrew`、`--service sandflow` 或 `--service sandrun` 限制访问范围。默认情况下，网关为只读模式，选择组织后会启用各个 Sand 服务。

客户端会显示两个工具。将 JavaScript 函数作为 `code` 传递给 `search` 来查找操作，或传递给 `execute` 来调用操作。每个脚本都在新的沙箱中运行。请单独提交需要批准的更改。

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => call('gateway_overview')"}}
```

1. 保存登录信息。如果可以，请为智能体使用[专用的服务账号](#access)。
2. 查看更改，然后注册服务器：

   ```bash
   delino mcp install claude-code --dry-run
   delino mcp install claude-code
   ```

   对于其他客户端，请使用 `codex` 或 `opencode`。对于 Gateway Cloud，请添加 `--cloud`。

3. 重启客户端，然后可以这样提问：“为什么我通过网关发送的请求会失败？”

| 客户端      | 更改的文件                          |
| ----------- | ----------------------------------- |
| Claude Code | `~/.claude.json`                    |
| Codex       | `~/.codex/config.toml`              |
| OpenCode 2  | `~/.config/opencode/opencode.jsonc` |

- `mcp install` 适用于 Linux 和 macOS。它只更改自己的条目，保留备份，并且不会将令牌写入文件。要移除该条目，请使用 `--undo`。
- 对于其他客户端，请注册命令 `delino` 并附带参数 `mcp`。服务器使用标准输入和标准输出。
- `--url` 和 `--workspace` 用于选择其他网关或工作区。条目会保留这些选项。

## 选择智能体可以执行的操作 {#levels}

`--allow` 设置服务器的级别。要更改级别，请重新运行 `mcp install`。

| 级别           | 智能体可以执行的操作                                                                 |
| -------------- | ------------------------------------------------------------------------------------ |
| `read`（默认） | 查看状态：问题及其原因、账号、账号池、别名、模型、价格变更、用量和配置。             |
| `configure`    | 还可以更改能够恢复的设置：账号池、别名、价格、告警规则、策略和配置。不能更改提供商。 |
| `manage`       | 还可以连接、重新连接和移除账号，使用新的虚拟密钥设置编程智能体，并执行其他管理操作。 |

请从 `read` 开始，仅在任务需要时选择更高的级别。

级别只限制 MCP 服务器。登录账号的[权限](/zh-Hans/guide/gateway/access#roles)会限制每次调用。如果智能体能够以您的用户身份运行命令，它也可以直接使用您保存的登录信息。

## 为智能体提供专用登录 {#access}

个人会话在 12 小时后结束，并拥有您的全部权限。请为智能体创建一个[服务账号](/zh-Hans/guide/gateway/access#service-accounts)，设置到期日期，并只授予它需要的权限：

```bash
expires="$(date -u -d '+90 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "<workspace-id>" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view"],ExpiresAt:$expires}' |
  delino-gateway rpc service.create --input - --json > service.json
```

在 macOS 上，第一行请使用 `date -u -v+90d +%Y-%m-%dT%H:%M:%SZ`。然后在运行智能体的计算机上，以智能体的用户账号保存令牌，并删除该文件：

```bash
jq -er '.Token' service.json |
  delino-gateway login --token --save --url https://gateway.example.org
```

| 级别        | 所需权限                               |
| ----------- | -------------------------------------- |
| `read`      | `view`                                 |
| `configure` | `view`、`manage`、`manage_keys`        |
| `manage`    | `view`、`use`、`manage`、`manage_keys` |

- 保存的令牌会替换您为同一网关保存的登录信息。如果两者都需要，请使用计算机上的另一个用户账号运行智能体。
- 服务账号代表创建它的人工作，因此可以使用和连接您的[自有账号](/zh-Hans/guide/gateway/account-pools)。
- 要停止访问，请使用 `service.revoke`。服务账号为自己签发的虚拟密钥会同时停用。
- 对于 Gateway Cloud，请按照[为程序授予独立的访问权限](/zh-Hans/guide/gateway/cloud#service-tokens)中的说明操作。

## 批准 {#approvals}

智能体在执行以下操作之前需要您的批准：

- 移除内容，例如账号。
- 签发虚拟密钥或授予访问权限。
- 替换策略、告警规则或整个配置。
- 执行属于 `manage` 级别的管理操作。

如果客户端可以显示对话框，它会展示更改并征求您的意见。否则，智能体会收到一份预览和一个确认值。该值仅对这一项更改有效，只能使用一次，有效期为 10 分钟。智能体必须先向您展示预览。

更改策略时，智能体通过 `execute` 调用 `set_policy` 操作，它会向您展示新策略和将被替换的策略。通用操作 `run_action` 会拒绝 `policy.set`。

**警告：** 如果没有对话框，网关无法检查智能体是否征求过您的意见。请对 `execute` 使用客户端的权限提示功能。

以下事项始终由您自己完成：

- 声明账号属于您，且提供商的条款允许通过网关使用该账号。
- 登录、购买套餐和接受条款。
- 决定是否提高限额，以及是否发送会产生费用的请求。

## 密钥如何不出现在对话中 {#keys}

智能体连接账号时，密钥会从您的浏览器直接传给网关，智能体始终看不到它：

1. 智能体选择服务、名称和账号池。您的计算机上会打开一个页面，地址是 `127.0.0.1` 上的随机地址。
2. 您在提供商处创建密钥，将其粘贴到页面中，并确认有关账号的声明。
3. 网关将密钥加密保存。智能体只会收到检查结果和后续步骤。

该页面只接受一次提交，并在 10 分钟后关闭。只有在运行 MCP 服务器的计算机上才能打开该页面。

- 对于 OpenRouter，智能体可以发起登录流程。此时您只需批准一个新密钥，无需复制。
- 智能体设置编程智能体时，虚拟密钥会写入私有文件。智能体只会收到密钥的 ID。
- 服务器会拒绝包含机密的输入，并隐藏结果中的机密。

请勿在对话中发送密钥。如果已经发送，请在提供商处删除该密钥，并创建新的密钥。

## 安装智能体技能 {#skill}

技能会告诉智能体常规流程、机密处理规则以及需要由您完成的任务。它对只使用 CLI 的智能体也有帮助。第一条命令安装技能，第二条命令输出其内容：

```bash
delino-gateway skill install claude-code
delino-gateway skill
```

使用 `--undo` 可移除技能，使用 `--dry-run` 可先查看文件。该命令不会替换同名的其他技能。

如果客户端的技能目录在安装后发生了变化，新的安装会停止并显示旧文件。请先使用 `--undo` 运行 `skill install` 以移除旧文件，然后重新安装技能。

## 使用其他程序 {#api}

- `delino-gateway actions --json` 返回所有管理操作及其权限、输入架构和示例。其他程序可以调用 [`action.describe`](/zh-Hans/guide/gateway/cli#actions)。`Destructive` 表示该操作需要由人批准。该命令使用[已保存的登录信息](/zh-Hans/guide/gateway/cli#saved-login)或 `DELINO_GATEWAY_TOKEN`。
- 网关上的 `GET /llms.txt` 是面向智能体的简短公开文本，不包含有关您的安装实例的数据。

## 后续步骤

- [自有账号池](/zh-Hans/guide/gateway/account-pools)介绍智能体可以连接的账号。
- [用户和访问权限](/zh-Hans/guide/gateway/access)介绍服务账号和审计日志。
- [命令参考](/zh-Hans/guide/gateway/cli)列出所有命令。
