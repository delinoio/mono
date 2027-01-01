# 故障排查

找到您看到的消息文本或错误代码，然后查看原因和解决方法。

## 初步检查

1. 在终端中运行 `byoa status`。它会显示 `byoa` 是否找到了各个智能体，以及它们的版本和登录状态。
2. 直接启动智能体，例如 `claude` 或 `codex`，然后发送一条简短的提示词。如果这一步失败，说明问题出在智能体上。
3. 如果在应用中使用，请查看[插件日志](/zh-Hans/guide/byoa/tauri#logs)。

如果智能体在终端中能正常工作，但在应用中不能，应用使用的 `PATH` 很可能与终端不同。请参阅[智能体的状态为“Not installed”](#not-found-in-application)。

## 应用中的消息

### BYOA is not installed（未安装 BYOA）

插件未找到 `byoa` 可执行文件。日志中有 `byoa_command_not_found` 事件。

- 如果设置了 `command_path`，请检查路径是否为绝对路径、文件是否存在且可执行。插件不会在其他位置查找。
- 检查 `tauri.conf.json` 中的 `externalBin` 是否包含您的 sidecar 名称，以及 Rust 代码是否使用相同的名称（在 Windows 上需带 `.exe` 后缀）。
- 如果未设置 `command_path`，请将 `byoa` 安装到[插件会搜索的目录](/zh-Hans/guide/byoa/tauri#search)中。

### BYOA needs an update（BYOA 需要更新）

`byoa` 和 `@delino/byoa-react` 使用的协议主版本不同。请将 `byoa`、插件和 npm 包更新到最新版本。如果应用随附 `byoa`，请检查 `command_path` 是否指向随附的文件，而不是旧版安装文件。

### BYOA stopped（BYOA 已停止）

`byoa` 未能启动或已退出。选择 **Check again** 以再次启动。如果消息再次出现，请检查是否存在以下情况：

- **允许访问的目录不存在。** 此时 `byoa serve` 会立即退出，并显示 `permitted directory: the directory does not exist`。请创建该目录，或仅允许访问已存在的目录。
- **允许访问的目录路径不是绝对路径。** 消息为 `permitted directory: the path is not absolute`。
- **Windows 拒绝访问允许目录的路径。** `byoa` 0.3.0 及更高版本会检查 Windows 报告的最终路径。对于网络共享，Windows 账户可能需要对 UNC 路径的各级父文件夹拥有列出和读取权限。消息为 `permitted directory: Windows denied access while resolving the final directory path`。如果无法获得该权限，请直接共享该目录，并使用这个共享。
- **缺少权限。** 将 `byoa:default` 添加到窗口的能力配置中。检查能力配置中的窗口标签。
- **未注册插件。** 将 `tauri_plugin_byoa::init` 添加到构建器中。
- **可执行文件适用于其他平台。** 检查[目标平台对应的文件](/zh-Hans/guide/byoa/distribution#files)。

日志中包含 `byoa` 的消息。您也可以在终端中运行相同的命令：`byoa serve --stdio --allow-dir <directory>`。

### 智能体的状态为“Not installed” {#not-found-in-application}

在 [`byoa` 会搜索的位置](/zh-Hans/guide/byoa/agents#search)中找不到该程序。macOS 上的桌面应用不会继承 shell 的 `PATH`。

- 在终端中运行 `command -v codex`，将命令中的程序名替换为您的智能体的程序名。如果程序所在的目录不在列表中，请使用官方安装程序安装智能体，或通过 `agent_path` 设置路径。
- 通过 `agent_path` 或 `--agent-path` 设置的路径必须是绝对路径。如果路径错误，`byoa` 会报告“not installed”，不会在其他位置查找。

### Version ... is too old（版本过旧）

运行[智能体的更新命令](/zh-Hans/guide/byoa/agents#install)，然后选择 **Check again**。如果安装了两个版本，`byoa` 会使用在 `PATH` 中找到的第一个版本。请更新该版本，或通过 `agent_path` 选择另一个版本。

### 已登录，但仍显示“Not logged in”

- 选择 **Check again**。列表不会自动更新。
- 检查您登录的是否为同一份智能体安装，以及使用的是否为同一个操作系统用户账号。
- 从桌面启动的应用无法获取 shell 中的环境变量，例如 API 密钥或指定其他配置目录的环境变量。

### The login state is unknown（登录状态未知）

智能体未能及时响应登录状态查询，或返回了 `byoa` 无法读取的响应。请直接启动智能体并完成初始设置，然后选择 **Check again**。

### 点击“Open login page”没有反应

在 Tauri 窗口中，`window.open` 不起作用。请向 `ByoaProvider` 传入 `openUrl`，例如使用 `@tauri-apps/plugin-opener` 提供的函数，并添加 `opener:default` 权限。BYOA 仅打开 `https` 页面。

### 组件没有样式

导入 `@delino/byoa-react/styles.css`。`Agent`、`Login`、`Setup` 和 `Run` 中的无样式组件本身不带样式。

## 错误代码 {#error-codes}

在 TypeScript 中，这些代码是枚举 `ErrorCode` 的值。在协议中，它们带有 `ERROR_CODE_` 前缀。

| 代码                       | 原因                                                                                                                                 | 解决方法                                                                                         |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------ |
| `INTERNAL`                 | BYOA 存在缺陷。                                                                                                                      | [报告问题](https://github.com/delinoio/mono/issues/new)并附上日志。                              |
| `INVALID_REQUEST`          | 字段值无效：提示词为空、目录不存在、路径为相对路径、模型未知，或会话中已有正在进行的运行。在协议中，格式错误的行也会引发此错误。     | 检查提示词、目录和模型。等待当前运行结束。                                                       |
| `UNSUPPORTED_REQUEST`      | 此版本的 `byoa` 无法识别该请求。                                                                                                     | 更新 `byoa`。                                                                                    |
| `UNSUPPORTED_PROTOCOL`     | 此版本的 `byoa` 不支持该协议主版本。                                                                                                 | 使用彼此兼容的 `byoa` 和客户端版本。                                                             |
| `UNSUPPORTED_FEATURE`      | 智能体不支持此登录方式或不支持退出登录，或者此版本的 `byoa` 无法识别该智能体。                                                       | 使用 `loginMethods` 中的登录方式。对于 Claude Code 和 OpenCode，请使用各自的命令登录。           |
| `NOT_FOUND`                | 会话、运行、权限请求或选项不存在。                                                                                                   | 如果找不到会话，请使用首次运行时的智能体和目录，或启动新会话。如果权限请求已关闭，可忽略此错误。 |
| `LOGIN_IN_PROGRESS`        | 当前连接中已有同一智能体的登录或退出登录操作正在进行。                                                                               | 完成或取消该操作。                                                                               |
| `CANCELLED`                | 用户或应用取消了请求。                                                                                                               | 无需处理。                                                                                       |
| `AGENT_NOT_INSTALLED`      | `byoa` 未找到该程序。                                                                                                                | [安装智能体](/zh-Hans/guide/byoa/agents#install)。                                               |
| `AGENT_INCOMPATIBLE`       | 程序版本低于最低要求，或 `byoa` 无法让所用版本的 OpenCode 请求权限。                                                                 | 更新智能体。如果使用的是 OpenCode 的新主版本，请更新 `byoa`。                                    |
| `LOGIN_REQUIRED`           | 智能体未登录或登录已过期。                                                                                                           | 重新登录。                                                                                       |
| `LOGIN_FAILED`             | 供应商拒绝了登录请求，或用户未在规定时间内完成登录。                                                                                 | 重试。如果再次失败，请直接使用智能体登录以查看其消息。                                           |
| `USAGE_LIMIT_REACHED`      | 套餐或 API 账号的可用额度已用完。                                                                                                    | 如果设置了 `retryTime`，请等到该时间再试，或使用其他智能体。                                     |
| `DIRECTORY_NOT_ALLOWED`    | 策略不允许访问工作目录。符号链接可能指向其他目录。在 `byoa` 0.3.0 及更高版本中，位于允许目录之外的不存在的目录或文件也会返回此代码。 | 使用 `allow_directory` 允许访问该目录，然后建立新连接。                                          |
| `AUTO_APPROVE_NOT_ALLOWED` | 策略不允许自动批准。                                                                                                                 | 启动运行时不启用自动批准，或调用 `allow_auto_approve()`。                                        |
| `AGENT_FAILED`             | 智能体进程运行失败、已退出或发送了 `byoa` 无法读取的数据。                                                                           | 请参阅[智能体运行失败](#agent-failed)。                                                          |

如果 `ByoaError` 没有错误代码，表示与 `byoa` 的连接在收到响应之前就已断开。

## 智能体运行失败 {#agent-failed}

`byoa` 会丢弃智能体的错误输出，因为其中可能包含提示词和路径。`byoa` 的消息仅指出失败的步骤：

| 消息                                                                                                                 | 原因                                                                                    |
| -------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| `<program> did not start`                                                                                            | 操作系统无法启动该程序。请检查程序的权限；如果通过 npm 安装，还需检查 `node` 是否可用。 |
| `the agent did not answer <step> in time`                                                                            | 程序已启动但未响应，例如程序正在等待完成初始设置。                                      |
| `the agent rejected <step> with error <number>`                                                                      | 智能体返回了错误。Grok、Antigravity 和 OpenCode 也会以这种方式报告用量达到上限。        |
| `the agent process ended during <step>`                                                                              | 程序已停止，例如因崩溃或更新而停止。                                                    |
| `claude ended without a result`                                                                                      | Claude Code 在本轮结束前停止了运行。可能是设置文件有误。                                |
| `codex could not complete the turn`, `claude could not complete the turn`                                            | 模型请求失败，例如因网络问题而失败。                                                    |
| `the agent ended the turn before it was complete`                                                                    | 智能体在未返回结果的情况下结束了本轮。                                                  |
| `OPENCODE_CONFIG_CONTENT is not a valid JSON configuration`, `OPENCODE_PERMISSION is not a valid JSON configuration` | 更正或移除此环境变量。                                                                  |

要找出原因，请在同一目录中使用相同的提示词直接运行智能体。

BYOA 不会自动重新运行。再次启动运行之前，请检查您的文件，因为智能体可能已经修改了其中一些文件。

## 命令行消息

| 消息                                                                                      | 解决方法                                                                                                             |
| ----------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `Claude Code has its own login; run: claude auth login`                                   | 运行消息中显示的命令。OpenCode 也有类似的消息。                                                                      |
| `unknown agent "<name>"`                                                                  | 使用 `codex`、`claude-code`、`grok`、`antigravity` 或 `opencode`。                                                   |
| `must be <agent>=<path> with a known agent`                                               | 更正 `--agent-path` 的值，例如 `claude-code=/usr/local/bin/claude`。                                                 |
| `agy does not support this login method`                                                  | 运行 `byoa login antigravity`，不加 `--device-code`。                                                                |
| `log out with the claude command`                                                         | 运行 `claude auth logout`。                                                                                          |
| `opencode does not support a logout`                                                      | 运行 `opencode auth logout`。                                                                                        |
| `Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.`        | 在终端中运行 `byoa`，将提示词作为参数传入，或阅读有关[自动批准](/zh-Hans/guide/byoa/runs#automatic-approval)的警告。 |
| `the agent asks for permission and gives no option to reject it, so byoa stopped the run` | 在终端中运行 `byoa`，以便您能响应权限请求。                                                                          |
| `serve needs --stdio and takes no argument`                                               | 启动 `byoa serve --stdio`。                                                                                          |

## 构建失败

- **Cargo 无法为 `tauri` 选择版本。** 插件要求 `tauri` 的版本必须恰好为 `3.0.0-alpha.7`。请在 `Cargo.toml` 中设置此版本。不支持 Tauri 2。
- **npm 报告 `@tauri-apps/api` 存在版本冲突。** 安装 `@tauri-apps/api@3.0.0-alpha.4`。`latest` 版本适用于 Tauri 2。
- **构建时报告 `binaries/` 中的资源路径不存在。** 获取与您的构建目标对应的 `byoa` 文件。文件名必须以构建目标名称结尾。
- **Rust 报告不支持的语言版次或版本。** 将 Rust 更新到 1.95 或更高版本。
- **TypeScript 找不到 `@delino/byoa-react`。** 将 `moduleResolution` 设置为 `bundler` 或 `nodenext`。

## 获取帮助

[在 GitHub 上提交 Issue](https://github.com/delinoio/mono/issues/new)。请附上 `byoa version` 的输出、智能体名称及版本、操作系统、错误代码和日志。请移除账号名称和隐私数据。
