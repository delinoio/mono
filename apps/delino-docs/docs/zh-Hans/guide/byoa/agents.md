# 支持的智能体

BYOA 可以运行五款编程智能体。本页列出了各款智能体的运行要求、用户登录方式、请求权限的时机，以及您需要了解的供应商条款。

## 概览

| 智能体          | 在 `byoa` 中的名称 | 程序       | 最低版本 | BYOA 可发起的登录方式 | 可通过 BYOA 退出登录 |
| --------------- | ------------------ | ---------- | -------- | --------------------- | -------------------- |
| Codex           | `codex`            | `codex`    | 0.160.0  | 浏览器或设备代码      | 是                   |
| Claude Code     | `claude-code`      | `claude`   | 2.1.300  | 无                    | 否                   |
| Grok Build      | `grok`             | `grok`     | 1.0.116  | 设备代码              | 是                   |
| Antigravity CLI | `antigravity`      | `agy`      | 1.6.4    | 浏览器                | 是                   |
| OpenCode        | `opencode`         | `opencode` | 1.19.0   | 无                    | 否                   |

这五款智能体都支持权限请求和继续会话。如果 BYOA 无法读取程序的版本号，也不会阻止智能体运行。

BYOA 使用智能体现有的登录状态，不会创建单独的配置文件。因此，在 BYOA 中登录后，终端中也会处于登录状态，反之亦然。

## 安装 {#install}

BYOA 不会安装或更新智能体。以下是 React 组件向用户显示的命令：

| 智能体          | macOS 和 Linux                                                 | Windows (PowerShell)                                    | 更新               |
| --------------- | -------------------------------------------------------------- | ------------------------------------------------------- | ------------------ |
| Codex           | `curl -fsSL https://chatgpt.com/codex/install.sh \| sh`        | `irm https://chatgpt.com/codex/install.ps1 \| iex`      | `codex update`     |
| Claude Code     | `curl -fsSL https://claude.ai/install.sh \| bash`              | `irm https://claude.ai/install.ps1 \| iex`              | `claude update`    |
| Grok Build      | `curl -fsSL https://x.ai/cli/install.sh \| bash`               | `irm https://x.ai/cli/install.ps1 \| iex`               | `grok update`      |
| Antigravity CLI | `curl -fsSL https://antigravity.google/cli/install.sh \| bash` | `irm https://antigravity.google/cli/install.ps1 \| iex` | `agy update`       |
| OpenCode        | `curl -fsSL https://opencode.ai/install \| bash`               | `npm install -g opencode-ai`                            | `opencode upgrade` |

## BYOA 如何查找智能体 {#search}

`byoa` 按以下顺序查找程序，并使用找到的第一个程序：

1. 通过 `--agent-path` 指定的路径，或在 Tauri 应用中通过 `agent_path` 指定的路径。指定的路径必须是绝对路径。如果该路径不可用，`byoa` 会将智能体视为未安装，不再到其他位置查找。
2. `PATH` 中的目录。`byoa` 会忽略当前目录中的程序。
3. 常用安装目录。macOS 上的桌面应用无法获取您的 shell 的 `PATH`，因此这一步在 macOS 上尤为重要。

常用目录如下：

- 用户主目录下：`.local/bin`、`.grok/bin`、`.opencode/bin`、`.bun/bin`、`.volta/bin`、`.npm-global/bin`、`.local/share/mise/shims`、`.asdf/shims`、fnm 的默认版本所在目录，以及 nvm 已安装的各版本所在目录（从最新版本开始查找）。
- macOS 和 Linux：`/opt/homebrew/bin`、`/usr/local/bin` 和 `/home/linuxbrew/.linuxbrew/bin`。
- Windows：`%APPDATA%\npm`、`%LOCALAPPDATA%\Microsoft\WinGet\Links`、`%LOCALAPPDATA%\Programs\OpenAI\Codex\bin` 和 `%LOCALAPPDATA%\agy\bin`。

## 智能体何时请求权限 {#permissions}

由智能体决定哪些操作需要请求权限。即使您在智能体自身的设置中选择了自动模式，BYOA 也会以请求权限的模式启动各款智能体。每款智能体仍会在不请求权限的情况下执行某些操作，例如读取文件。

| 智能体          | 请求权限的运行模式                                                                                              | 自动批准的运行模式                                                         |
| --------------- | --------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------- |
| Codex           | 执行每条命令前都会请求权限，已知的只读命令除外。命令在 Codex 沙箱中运行，可以写入工作目录，但无法访问网络。     | 不请求权限，不使用沙箱，拥有完全访问权限。                                 |
| Claude Code     | 使用 `default` 权限模式。您在设置中配置的允许和拒绝规则仍然生效。                                               | 保持相同模式。BYOA 对每个请求都回复 **Allow once**。您的拒绝规则仍然生效。 |
| Grok Build      | 使用 `default` 权限模式。Grok 执行固定列表中的命令时不会请求权限，例如 `ls`、`git status`、`mkdir` 和 `touch`。 | 保持相同模式，由 BYOA 回应每个请求。                                       |
| Antigravity CLI | 使用 `default` 会话模式。                                                                                       | 保持相同模式，由 BYOA 回应每个请求。                                       |
| OpenCode        | 除读取、搜索和某些内部工具外，执行每项操作前都会请求权限。读取 `.env` 文件时也会请求权限。                      | 使用您自己的 OpenCode 规则，由 BYOA 回应其余请求。                         |

[运行与权限](/zh-Hans/guide/byoa/runs)介绍了应用如何显示和回应这些请求。

## 智能体之间的差异

### Codex

- 使用 API 密钥的账号会显示 `API key`。无需登录 OpenAI 的模型提供商会显示为就绪。
- 当套餐用量耗尽时，错误信息可能会包含额度重置时间。

### Claude Code

- 会话归属于启动该会话的目录。在其他目录中运行时，无法继续该会话。
- 对权限请求回复“始终允许”仅对当前运行有效。BYOA 不会更改您的 Claude Code 设置文件。
- Claude Code 无法向用户提出带选项的问题，因为 BYOA 禁用了它的 `AskUserQuestion` 工具。
- 达到用量上限时，错误信息可能会包含额度重置时间。

### Grok Build

- 操作被拒绝后，Grok 会结束当前轮次。此次运行的结果为“已拒绝操作”。
- BYOA 无法区分达到用量上限和其他故障。运行会失败，并返回智能体的通用错误。

### Antigravity CLI

- 智能体会自行打开浏览器供用户登录。
- BYOA 无法区分达到用量上限和其他故障。

### OpenCode {#opencode}

- OpenCode 始终显示为就绪，因为它提供无需登录即可使用的模型。可通过 `opencode auth login` 添加其他提供商。
- 在请求权限的运行模式下，BYOA 会设置 OpenCode 的通用权限规则。您在通用规则中拒绝的操作会改为请求权限。针对单个 OpenCode 智能体的规则仍然生效。
- BYOA 可以让 OpenCode 1 和 OpenCode 2 请求权限。对于其他主版本，采用请求权限模式的运行会因不兼容而失败。
- 对于 OpenCode 2，BYOA 会将其规则添加到环境变量 `OPENCODE_CONFIG_CONTENT` 中。如果现有值不是有效的 JSON，运行就会失败。对于 OpenCode 1，`byoa` 0.2.5 及更早版本会替换环境变量 `OPENCODE_PERMISSION` 的值。更高版本会将 BYOA 的规则添加到您的现有值中，把其中的 `allow` 改为 `ask`，并在该值无效时使运行失败。
- BYOA 无法区分达到用量上限和其他故障。

## 供应商条款 {#vendor-terms}

用户与智能体供应商签订合同，运行智能体的应用必须遵守该供应商的条款。发布应用前，请阅读最新条款。本节仅为摘要，不构成法律建议。

### Claude Code

Anthropic 在[法律与合规](https://code.claude.com/docs/en/legal-and-compliance)中公布了相关规则。BYOA 0.1.0 发布时，这些规则包括以下几点：

- Anthropic 不允许第三方开发者在其应用中提供 Claude.ai 登录功能、使用用户的订阅套餐凭据转发请求，或处理这些凭据。因此，BYOA 不会发起、显示或完成 Claude 登录流程。它会显示 `claude auth login` 命令，由用户在终端中运行。
- 用户可以使用自己的订阅登录未经修改的 Claude Code 程序。
- 预装或运行 Claude Code 的产品必须接受 Anthropic 的商业条款，不得修改程序或其登录方式，也不得为用户的使用付费或转售用户的使用权。如需例外安排，必须与 Anthropic 达成协议。
- 您可以用纯文本说明您的产品能够运行 Claude Code。请勿将其名称或徽标用作产品、功能或公司名称的一部分。

请勿基于 BYOA 自行构建 Claude Code 登录按钮。

### Antigravity CLI

[Antigravity 条款](https://antigravity.google/terms)第 6 条禁止在官方程序之外的第三方软件中使用 Antigravity 凭据。该条款允许第三方用户界面通过官方程序支持的接口（例如 Agent Client Protocol）运行未经修改的官方程序。BYOA 使用该协议和未经修改的程序。

### 其他智能体

请阅读 OpenAI、xAI、OpenCode 项目以及用户配置的模型提供商的条款。BYOA 始终运行未经修改的程序，并以纯文本显示智能体名称，不使用徽标。

## 后续步骤

- [命令行](/zh-Hans/guide/byoa/command-line)介绍如何登录并运行智能体。
- [安全与数据](/zh-Hans/guide/byoa/security)介绍智能体可以访问哪些内容。
