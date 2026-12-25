# SandRun

SandRun 在 OwnSand 组织的设备上运行 GitHub Actions 作业、编程智能体会话和开发会话。每个作业或会话都会获得一个全新的沙箱，工作结束后，SandRun 会删除该沙箱。

SandRun 适合已经拥有几台机器、希望将所有机器用于各类工作的团队。CI 作业、智能体会话和构建任务在同一个队列中等待，因此不会出现某类工作专用的设备闲置，而另一类工作仍在等待的情况。

## 工作类型

| 工作类型            | 启动方式                                                     |
| ------------------- | ------------------------------------------------------------ |
| GitHub Actions 作业 | 工作流作业使用运行器配置文件的标签。                         |
| 智能体会话          | Claude Code、Cursor 或 Devin 为会话请求运行器。              |
| 开发会话            | 成员或编程智能体创建沙箱，以便在另一个系统上进行构建和测试。 |

## 基本概念

- **组织**包含成员、设置和队列。每个组织关联一个 OwnSand 组织，设备归该 OwnSand 组织所有。
- **集成**将工作引入 SandRun。集成可以是 GitHub 应用安装实例，也可以是编程智能体供应商的账号。开发会话无需集成。
- **运行器配置文件**描述一种运行器，包括工作类型、客户机操作系统、镜像、资源、时间限制和优先级。
- **请求**是一个工作单元，即一个作业、一个智能体会话或一个开发会话。请求在队列中等待，直到有设备具备足够的可用资源。
- **运行器**是 SandRun 根据运行器配置文件创建的一个 OwnSand 沙箱。每个运行器最多处理一个请求，且不会重复使用。

所有工作都遵循以下流程：

1. 某个事件针对一个运行器配置文件创建请求，请求进入队列。
2. SandRun 向 OwnSand 请求沙箱。OwnSand 选择一台具有足够可用资源的设备。
3. SandRun 准备好沙箱并启动工作。
4. 工作结束后，SandRun 删除沙箱及其中的所有文件。

## 支持的平台

| 项目               | 支持范围                                                                             |
| ------------------ | ------------------------------------------------------------------------------------ |
| 运行器的客户机系统 | Linux 和 macOS                                                                       |
| 设备               | 所有 [OwnSand 设备](/zh-Hans/guide/ownsand)。macOS 运行器需要配备 Apple 芯片的 Mac。 |
| SandRun CLI        | `amd64` 和 `arm64` 架构的 Linux、macOS 和 Windows                                    |
| 运行器架构         | 与所在设备的架构相同                                                                 |

## 当前限制

- 运行器不能使用 Windows。控制台将 Windows 列为客户机系统选项，但你无法保存使用该系统的配置文件。
- GitHub Actions 作业需要 github.com 上的 GitHub 组织。SandRun 不支持个人账号的仓库或 GitHub Enterprise Server。
- 智能体会话需要使用包含自托管运行器的供应商套餐。目前不支持 OpenAI Codex 会话。控制台将 OpenAI Codex 列为供应商，但你无法为其保存运行器配置文件。
- CLI 使用个人 API 密钥，而此类密钥仅适用于开发会话。其他所有任务请使用控制台完成。参见 [CLI 参考](/zh-Hans/guide/sandrun/cli)。
- 开发会话不提供交互式终端，也不支持标准输入。你无法暂停开发会话或转发端口。
- SandRun 不会停止正在运行的工作来为优先级更高的工作腾出资源。
- SandRun 不发送通知，也不提供公开的 Webhook。

## 费用

当前版本的 SandRun 不收取费用。对于 SandRun 创建的沙箱，OwnSand 按其常规[用量价格](/zh-Hans/guide/accounts-billing/prices)收费。SandRun 通过 Delino 中继访问沙箱，因此开发会话的命令输出和文件传输都计入中继流量。

## 查找页面

| 任务                                            | 页面                                                    |
| ----------------------------------------------- | ------------------------------------------------------- |
| 设置 SandRun 并运行第一条命令                   | [快速入门](/zh-Hans/guide/sandrun/quickstart)           |
| 关联或更换 OwnSand 组织                         | [OwnSand 关联](/zh-Hans/guide/sandrun/ownsand-link)     |
| 构建包含工作所需工具的镜像                      | [运行器镜像](/zh-Hans/guide/sandrun/images)             |
| 设置资源、时间限制和优先级                      | [运行器配置文件](/zh-Hans/guide/sandrun/profiles)       |
| 运行 CI 作业                                    | [GitHub Actions](/zh-Hans/guide/sandrun/github-actions) |
| 运行 Claude Code、Cursor 或 Devin               | [智能体会话](/zh-Hans/guide/sandrun/agent-sessions)     |
| 从你的计算机在另一个系统上进行构建和测试        | [开发会话](/zh-Hans/guide/sandrun/dev-sessions)         |
| 让编程智能体使用开发会话                        | [MCP 服务器](/zh-Hans/guide/sandrun/mcp)                |
| 了解工作等待或结束的原因                        | [队列和运行器](/zh-Hans/guide/sandrun/queue)            |
| 管理成员、密钥和设置                            | [组织](/zh-Hans/guide/sandrun/organization)             |
| 查阅命令和选项                                  | [CLI 参考](/zh-Hans/guide/sandrun/cli)                  |
| 在 Go 程序中使用开发会话                        | [Go SDK](/zh-Hans/guide/sandrun/go-sdk)                 |
| 查看 SandRun 存储哪些数据以及谁可以读取这些数据 | [安全与数据](/zh-Hans/guide/sandrun/security)           |
| 解决问题                                        | [故障排查](/zh-Hans/guide/sandrun/troubleshooting)      |
