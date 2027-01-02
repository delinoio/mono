# MCP 服务器

Delino CLI 内置了一个模型上下文协议（MCP）服务器。借助它，您计算机上的编程智能体可以创建[开发会话](/zh-Hans/guide/sandrun/dev-sessions)、复制您的文件，并在另一个系统上构建和测试项目。例如，Linux 上的智能体可以运行 macOS 测试。

`delino mcp` 作为智能体的本地进程运行，使用标准输入和输出。它不会打开任何网络端口。

SandRun 开发会话将继续提供兼容性支持。对于新的开发工作流，请直接使用 [OwnSand 沙箱](/zh-Hans/guide/ownsand/sandboxes)、[SandCrew 会话](/zh-Hans/guide/sandcrew)或 [SandFlow 工作流](/zh-Hans/guide/sandflow)。

请用一个 `delino` 条目替换原有的服务器条目。使用 `--service gateway`、`--service ownsand`、`--service sandcrew`、`--service sandflow` 或 `--service sandrun` 限制访问范围。默认情况下，网关为只读模式，选择组织后会启用各个 Sand 服务。

客户端会显示两个工具。将 JavaScript 函数作为 `code` 传递给 `search` 来查找操作，或传递给 `execute` 来调用操作。每个脚本都在新的沙箱中运行。请单独提交需要批准的更改。

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => (await call('list_profiles')).profiles.map(p => p.name)"}}
```

## 开始之前

1. 按照[快速入门](/zh-Hans/guide/sandrun/quickstart)中的说明安装 CLI 并创建个人 API 密钥。
2. 确保 `delino sandrun session profiles` 列出的配置中至少有一个包含项目所需的工具。
3. 在用于启动智能体的终端中设置 `SANDRUN_API_KEY`。在 Bash 中执行以下命令：

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   ```

   [快速入门](/zh-Hans/guide/sandrun/quickstart)中提供了适用于 zsh 和 PowerShell 的命令。

不要将密钥写入要提交到版本库的配置文件。

## 配置 Claude Code

在项目根目录中创建 `.mcp.json` 文件。Claude Code 会将 `${SANDRUN_API_KEY}` 替换为其环境中的变量值，因此您可以提交该文件。

```json
{
  "mcpServers": {
    "delino": {
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${SANDRUN_API_KEY}" }
    }
  }
}
```

启动 Claude Code 并批准使用该服务器。`/mcp` 会显示服务器的状态。

## 配置 Codex

将以下配置表添加到 `~/.codex/config.toml` 或项目中的 `.codex/config.toml`。`env_vars` 允许 Codex 将该变量传递给服务器。

```toml
[mcp_servers.delino]
command = "delino"
args = ["mcp", "--org", "<organization-id>"]
env_vars = ["SANDRUN_API_KEY"]
```

默认情况下，Codex 会在 60 秒后停止工具调用。SandRun 工具最多在 50 秒后返回，因此无需更改 `tool_timeout_sec`。Codex 中的 `/mcp` 会显示服务器的状态。

## 配置 Cursor

在项目中创建 `.cursor/mcp.json`，或创建适用于所有项目的 `~/.cursor/mcp.json`：

```json
{
  "mcpServers": {
    "delino": {
      "type": "stdio",
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${env:SANDRUN_API_KEY}" }
    }
  }
}
```

从已设置该变量的终端启动 Cursor，或为您的用户账号设置该变量。

## 配置其他智能体

任何能启动本地服务器的 MCP 客户端都可以使用 SandRun。启动命令为 `delino mcp`。如果您已使用 `delino sandrun org use` 保存了组织设置，则可以省略 `--org`。

在 Windows 上，如果智能体找不到该命令，请使用 `delino.exe` 的完整路径。

## 选项

| 选项                | 作用                                                                                                                                                    |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--org <id>`        | 所选 Sand 服务的组织 ID。不指定时，每个服务使用各自的组织变量（`OWNSAND_ORG`、`SANDCREW_ORG`、`SANDFLOW_ORG` 或 `SANDRUN_ORG`），然后使用已保存的组织。 |
| `--service <name>`  | 将服务器限制为单个服务（`gateway`、`ownsand`、`sandcrew`、`sandflow` 或 `sandrun`），默认为 `all`。                                                     |
| `--pass-env <name>` | 将服务器的一个环境变量传递给 SandRun 会话中的每条命令。可以多次使用此选项。                                                                             |
| `--verbose`         | 向标准错误输出写入更多日志。                                                                                                                            |

要在受支持的客户端中自动注册服务器，请运行 `delino mcp install claude-code`、`delino mcp install codex` 或 `delino mcp install opencode`。

对于构建所需的密钥等机密信息，请使用 `--pass-env`，例如 `--pass-env NPM_TOKEN`。该变量也必须存在于服务器的环境中，因此请将其添加到配置中的 `env` 或 `env_vars`。智能体无法选择其他变量，工具结果中也不包含变量值。但如果命令打印了变量值，智能体就会看到它。

## 工具

所有工具都使用服务器指定的组织。每次调用最多等待 50 秒。如果任务需要更长时间，它会继续执行，智能体会再次查询状态。

| 工具              | 参数                                                                                        | 结果                                                   |
| ----------------- | ------------------------------------------------------------------------------------------- | ------------------------------------------------------ |
| `list_profiles`   | —                                                                                           | 开发会话配置：名称、客户机系统、资源、工作区路径和时限 |
| `create_session`  | `profile`、`label`、`client_request_id`（后两项可选）                                       | 会话 ID 和状态。立即返回，不等待。                     |
| `wait_session`    | `session_id`、`wait_seconds`（可选）                                                        | 会话开始运行、结束或等待时间耗尽时的状态               |
| `list_sessions`   | `include_ended`（可选）                                                                     | 您自己的会话                                           |
| `get_session`     | `session_id`                                                                                | 单个会话                                               |
| `delete_session`  | `session_id`                                                                                | 最终状态                                               |
| `sync`            | `session_id`、`local_path`、`force`、`wait_seconds`（后 3 个参数可选）                      | 已复制、删除和跳过的文件数，或 `transfer_id`           |
| `exec`            | `session_id`、`command`、`cwd`、`env`、`timeout_seconds`、`wait_seconds`（后 4 个参数可选） | 退出码和输出，或 `running: true` 及 `exec_id`          |
| `exec_output`     | `session_id`、`exec_id`、`stdout_offset`、`stderr_offset`、`wait_seconds`（可选）           | 从指定位置开始的输出，以及命令结束后的退出码           |
| `download`        | `session_id`、`guest_path`、`local_path`、`wait_seconds`（可选）                            | 本地路径、文件数和字节数，或 `transfer_id`             |
| `transfer_status` | `transfer_id`、`wait_seconds`（可选）                                                       | `sync` 或 `download` 的进度或结果                      |

- `wait_seconds` 是 0 到 50 之间的整数。默认值为 50。
- `command` 是包含程序及其参数的列表，例如 `["npm", "test"]`。如果需要使用管道或变量，智能体会启动一个 shell：`["sh", "-c", "npm test | tail"]`。
- `client_request_id` 是 UUID v7。智能体使用相同的 ID、配置和标签再次调用 `create_session` 时，会得到最初创建的会话，而不会新建第二个会话。
- `timeout_seconds` 指定经过多长时间后停止命令。默认不设时限。
- `local_path` 是相对于服务器运行目录的路径，该目录通常是项目根目录。省略此参数时，`sync` 使用该目录。
- `exec` 返回新增输出的前 8 KiB 和后 24 KiB。`omitted` 字段给出其余输出的位置，`exec_output` 可以读取这些输出。
- 一个会话同一时间只运行一个 `sync`。在它运行期间，对同一会话再次调用 `sync` 会以 `failed_precondition` 失败，即使指定了 `force` 也是如此。错误消息会给出正在运行的 `sync` 的 `transfer_id`，智能体可以将其传给 `transfer_status`。

文件和命令的规则及限制与[开发会话](/zh-Hans/guide/sandrun/dev-sessions)相同。

## 示例：在 Linux 上修复 macOS 测试

您向 Linux 计算机上的智能体提出以下要求：

```text
The test "keychain" fails on macOS. Use the sandrun tools with the profile macos-dev.
Fix the test, run it there until it passes, and delete the session at the end.
```

智能体会执行以下步骤：

1. 使用 `macos-dev` 配置调用 `create_session`，然后调用 `wait_session`，直到状态变为 `running`。
2. 调用 `sync` 复制您的工作文件。无需先提交这些文件。
3. 使用 `["make", "test-keychain"]` 调用 `exec`。结果显示测试失败：

   ```json
   {
     "exec_id": "01a2ab47-c970-7ae1-8fbe-cc6c3912e87e",
     "running": false,
     "exit_code": 2,
     "stdout": { "text": "FAIL keychain\n", "from": 0, "to": 14 },
     "stderr": { "text": "", "from": 0, "to": 0 },
     "next_stdout_offset": 14,
     "next_stderr_offset": 0
   }
   ```

4. 智能体在您的计算机上修改代码，再次调用 `sync`，然后重新运行测试。`sync` 仅发送发生变化的文件。
5. 如果您需要某个结果，智能体会调用 `download` 复制它。
6. 测试通过后，调用 `delete_session`。

如果您经常使用此工作流程，请在项目的指令文件（例如 `CLAUDE.md` 或 `AGENTS.md`）中描述该流程。注明配置名称和命令，并要求智能体删除会话。

## 智能体停止运行时

开发会话不依赖于 MCP 服务器。如果智能体或其服务器停止运行，会话仍会继续，直到有人将其删除或达到时限。在新对话中，智能体可以使用 `list_sessions` 找到该会话。MCP 服务器没有用于暂停或恢复会话的工具。请使用 [CLI](/zh-Hans/guide/sandrun/cli) 或控制台。

仍在进行的 `sync` 或 `download` 操作会随服务器一起停止。下次执行 `sync` 时会发送缺失的文件。

## 安全性

- 智能体在组织中以您的身份执行操作，但仅限于开发会话。它无法更改配置、成员或集成。
- 智能体可以上传 `sync` 选中的所有文件，也可以将下载的文件写入您的用户账号有权写入的任意本地路径。
- 为每台计算机或每个智能体创建单独的 API 密钥，并设置到期日期。这样您就可以撤销某个密钥，而不影响其他密钥。

## 后续步骤

- [开发会话](/zh-Hans/guide/sandrun/dev-sessions)
- [故障排查](/zh-Hans/guide/sandrun/troubleshooting)
