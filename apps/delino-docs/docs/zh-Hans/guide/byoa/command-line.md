# 命令行

`byoa` 命令可用于查看、登录和运行你计算机上的编程智能体。本页介绍如何在终端中使用该命令。要在应用程序中使用 `byoa`，请参阅 [Tauri 集成](/zh-Hans/guide/byoa/tauri)。

## 安装

从[发行版 `byoa@0.1.0`](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0) 下载适用于你所在平台的可执行文件。目前不提供适用于 Homebrew、npm 或其他包管理器的安装包。

| 平台              | 文件                     |
| ----------------- | ------------------------ |
| Linux，`amd64`    | `byoa-linux-amd64`       |
| Linux，`arm64`    | `byoa-linux-arm64`       |
| macOS，Intel      | `byoa-darwin-amd64`      |
| macOS，Apple 芯片 | `byoa-darwin-arm64`      |
| Windows，`amd64`  | `byoa-windows-amd64.exe` |
| Windows，`arm64`  | `byoa-windows-arm64.exe` |

在 macOS 或 Linux 上：

1. 下载可执行文件和 `SHA256SUMS`。以下示例适用于 `amd64` 架构的 Linux：

   ```sh
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-linux-amd64
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/SHA256SUMS
   ```

2. 校验下载的文件。在 Linux 上：

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

   在 macOS 上：

   ```sh
   shasum -a 256 --check --ignore-missing SHA256SUMS
   ```

   该命令会输出文件名和 `OK`。

3. 将其安装到 `PATH` 中的某个目录：

   ```sh
   mkdir -p ~/.local/bin
   install -m 0755 byoa-linux-amd64 ~/.local/bin/byoa
   ```

4. 检查安装结果：

   ```sh
   byoa version
   ```

   该命令会输出 `0.1.0`。

在 Windows 上，将文件重命名为 `byoa.exe`，然后将其移至 `PATH` 中的某个目录。macOS 版文件已经过签名和公证。Windows 版文件未签名，因此 Windows 可能会在首次启动前显示警告。

要更新 `byoa`，请用较新发行版的文件替换现有文件。要卸载它，删除该文件即可。`byoa` 不存储任何设置或数据。

## 查看你的智能体

```sh
byoa status
```

输出中每个受支持的智能体占一行：

```text
AGENT        VERSION  STATE
codex        0.179.0  ready (user@example.com, plus)
claude-code  2.1.352  logged out, run: claude auth login
grok         1.0.116  ready (API key)
antigravity  -        not installed
opencode     1.19.6   ready
```

| 状态                                | 含义和后续操作                                                                            |
| ----------------------------------- | ----------------------------------------------------------------------------------------- |
| `ready`                             | 可以运行该智能体。如果智能体提供了账号、套餐或 `API key` 信息，这些信息会显示在状态后面。 |
| `logged out`                        | 使用 `byoa login` 或该行中的命令登录。                                                    |
| `not installed`                     | `byoa` 未找到该程序。[安装智能体](/zh-Hans/guide/byoa/agents#install)。                   |
| `too old, needs <version> or later` | 更新智能体。                                                                              |
| `login state unknown`               | 智能体未响应。请直接启动智能体以查看原因。                                                |

OpenCode 始终处于 `ready` 状态，因为它提供无需登录即可使用的模型。

在脚本中，请使用 `byoa status --json`。该命令会输出一个 JSON 对象，其中包含[协议定义的字段](/zh-Hans/guide/byoa/protocol#agent-status)。

## 登录

`byoa` 会启动智能体的登录流程。凭据由智能体存储，`byoa` 从不读取凭据。

```sh
byoa login codex
byoa login --device-code codex
byoa login grok
byoa login antigravity
```

- 对于 Codex，该命令会输出登录页面的网址。请在本机上打开该页面并完成登录。使用 `--device-code` 时，该命令会输出登录页面的网址和验证码，你可以在另一台计算机上使用浏览器登录。
- 对于 Grok，登录时始终使用验证码。
- 对于 Antigravity，智能体会打开你的浏览器。该命令也会输出登录页面的网址。
- 对于 Claude Code 和 OpenCode，`byoa` 无法启动登录流程。它会输出智能体自身的登录命令：`claude auth login` 或 `opencode auth login`。

该命令会等待你完成登录，然后输出类似 `Codex is logged in.` 的消息。要停止该命令，请按 Ctrl+C。

要退出 Codex、Grok 或 Antigravity 的登录：

```sh
byoa logout codex
```

**警告：** 退出登录会影响已安装的智能体，而不仅仅是 `byoa`。该智能体也会在你的终端和所有其他应用程序中退出登录。

## 运行提示词 {#run-a-prompt}

进入项目目录，将提示词作为参数传入：

```sh
cd ~/projects/my-app
byoa run --agent claude-code "Run the tests and explain the failures"
```

如果不指定 `--agent`，`byoa` 会使用 Codex。回答会写入标准输出（stdout），操作、问题和会话 ID 会写入标准错误（stderr）：

```text
Claude Code, claude-sonnet
I will run the tests.
Run: npm test
Claude Code asks for permission: npm test
Reason: This command requires approval
  1) Allow once
  2) Always allow this action in this run
  3) Reject
Select an option: 1
All tests pass.
Session: 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10
```

输入选项编号，然后按 Enter。选项由智能体提供，可能有所不同。

要停止运行，请按 Ctrl+C。智能体已对文件所做的更改会保留。

### 继续对话

传入之前运行时的会话 ID。请使用相同的智能体和目录：

```sh
byoa run --agent claude-code --session 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10 "Now fix the first failure"
```

除非添加 `--model`，否则每次运行都会使用智能体的默认模型，而不会沿用上次运行时的模型。

### 在脚本中使用

要从文件或管道读取提示词，请使用 `-` 作为提示词参数：

```sh
byoa run --dir ~/projects/my-app - < prompt.txt > answer.txt
```

当标准输入（stdin）或标准错误（stderr）未连接到终端，或标准输入用于传入提示词时，`byoa` 无法提问。此时，它会拒绝每个权限请求并输出：

```text
Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.
```

即使某项操作被拒绝，运行仍可能以退出码 0 结束，因为智能体可以跳过该操作继续执行。请检查回答。

要让智能体无需询问即可执行操作，请添加 `--auto-approve`。

**警告：** 使用 `--auto-approve` 时，智能体可以运行你的用户账号有权运行的任何命令，并更改该账号有权更改的任何文件。对于 Codex，此选项还会关闭 Codex 的沙箱。请仅在不含重要数据的虚拟机或容器中使用此选项。

如果运行失败、模型拒绝请求或智能体因达到自身限制而停止，运行将以退出码 1 结束。请参阅[所有退出码](/zh-Hans/guide/byoa/command-reference#exit-codes)。

## 后续步骤

- [支持的智能体](/zh-Hans/guide/byoa/agents)介绍了各智能体之间的差异。
- [命令参考](/zh-Hans/guide/byoa/command-reference)列出了所有命令行选项。
