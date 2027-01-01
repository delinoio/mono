# BYOA

Delino 推出的 BYOA（“Bring Your Own Agent”，即“自带智能体”）让桌面应用能够使用用户自己的登录状态和订阅套餐，运行用户已有的编程智能体。它支持 Codex、Claude Code、Grok Build、Antigravity CLI 和 OpenCode。

BYOA 本身不是智能体。它不调用模型，没有工具，也没有智能体循环。它会查找已安装的智能体程序，启动该程序，把它的消息转换为统一的协议格式，并把它的权限请求转交给用户。

## 适用人群

- **应用开发者：** 无需自备智能体、模型账号或 API 密钥，即可为 Tauri 桌面应用添加编程智能体。
- **在终端中工作的用户：** 只需一个 `byoa` 命令，即可查看、登录和运行本机上的智能体。
- **Go 和 TypeScript 开发者：** 在自己的程序中使用协议或 Go 包控制智能体。

## 组成部分

| 组成部分                | 功能                                                                 | 获取方式                               |
| ----------------------- | -------------------------------------------------------------------- | -------------------------------------- |
| `byoa`                  | 用于查找、登录和运行智能体的命令。`byoa serve` 为应用提供服务。      | GitHub Releases                        |
| `tauri-plugin-byoa`     | Rust 插件，为 Tauri 应用启动 `byoa`，并设置 Web 内容可以执行的操作。 | 将 `delinoio/mono` 仓库添加为 Git 依赖 |
| `@delino/byoa-tauri`    | 连接 Web 内容与 Rust 插件。                                          | npm                                    |
| `@delino/byoa-react`    | 用于设置、登录、运行和处理权限请求的 React Hook 和组件。             | npm                                    |
| `@delino/byoa-protocol` | 消息类型和 `Transport` 接口，供您构建自己的客户端或连接。            | npm                                    |

在 Tauri 应用中，各部分按以下顺序协同工作：

```text
React components -> @delino/byoa-tauri -> tauri-plugin-byoa -> byoa serve -> agent
```

## 核心概念

- **智能体**是其他供应商提供的编程智能体程序，例如 `codex` 或 `claude`。智能体自行管理登录状态、设置和会话。
- **运行**指一轮交互，包括一条提示词、智能体产生的事件和一个结果。
- **会话**指一段对话。每次运行都会返回一个会话 ID。后续运行可以使用此 ID 继续该会话。
- **权限请求**是智能体在执行操作前向用户发出的询问，例如在运行命令前征求许可。用户负责答复。
- **策略**规定应用允许的操作，包括可以在哪些目录中启动运行，以及智能体能否在不询问用户的情况下执行操作。只有应用的原生代码才能设置策略。
- **连接**是一个为单个窗口提供服务的 `byoa serve` 进程。从启动到结束，该进程始终使用同一套策略。

## 支持的平台

- `byoa` 命令可在 Linux、macOS 12 或更高版本以及 Windows 上运行，支持 `amd64` 和 `arm64` 架构。
- Rust 插件仅支持桌面版 Tauri `3.0.0-alpha.7`，不支持 Tauri 2。
- React 包需要 React 19。其默认样式需要支持 CSS 函数 `light-dark()` 的浏览器引擎，例如 Chromium 123 或 Safari 17.5。

## 当前限制

- `byoa` 命令的当前版本为 `0.3.1`，npm 软件包的当前版本为 `0.1.7`。
- 移动应用无法使用该插件，因为它们无法启动 `byoa`。
- BYOA 不会安装或更新智能体。React 组件会向用户显示安装命令。
- BYOA 没有用于填写 API 密钥的字段。已使用 API 密钥的智能体可以正常运行，BYOA 会显示其正在使用 API 密钥。
- BYOA 无法启动 Claude Code 或 OpenCode 的登录流程。用户需要通过智能体自身的程序登录。
- 提示词仅支持文本，无法附加图片或文件。
- BYOA 只会向用户转交权限请求，不会转交智能体提出的问题。
- BYOA 不保存对话列表。应用需自行存储所需的会话 ID。

使用 BYOA 无需 Delino 账号。模型用量计入用户的订阅套餐或通过用户的 API 密钥计费。所有组成部分均采用 Apache-2.0 许可证。

BYOA 与 OpenAI、Anthropic、xAI、Google 或 OpenCode 项目均无关联。

## 按任务查找

| 任务                                           | 页面                                               |
| ---------------------------------------------- | -------------------------------------------------- |
| 构建一个可运行智能体的小型 Tauri 应用          | [快速入门](/zh-Hans/guide/byoa/quickstart)         |
| 安装 `byoa` 并在终端中使用                     | [命令行](/zh-Hans/guide/byoa/command-line)         |
| 了解各智能体的要求和允许的操作                 | [支持的智能体](/zh-Hans/guide/byoa/agents)         |
| 添加插件并设置策略                             | [Tauri 集成](/zh-Hans/guide/byoa/tauri)            |
| 将 `byoa` 打包到安装程序中                     | [发布应用](/zh-Hans/guide/byoa/distribution)       |
| 使用完整组件                                   | [React 组件](/zh-Hans/guide/byoa/react-components) |
| 构建自己的界面                                 | [React Hook](/zh-Hans/guide/byoa/react-hooks)      |
| 更改颜色、文本或标记                           | [样式和文本](/zh-Hans/guide/byoa/customization)    |
| 处理权限、取消操作和会话                       | [运行与权限](/zh-Hans/guide/byoa/runs)             |
| 不使用 Tauri 编写客户端或连接                  | [协议和传输](/zh-Hans/guide/byoa/protocol)         |
| 从 Go 程序运行智能体                           | [Go 包](/zh-Hans/guide/byoa/go)                    |
| 查阅命令或选项                                 | [命令参考](/zh-Hans/guide/byoa/command-reference)  |
| 了解哪些数据会被存储，哪些数据会发送到本机之外 | [安全与数据](/zh-Hans/guide/byoa/security)         |
| 查找错误原因                                   | [故障排查](/zh-Hans/guide/byoa/troubleshooting)    |
