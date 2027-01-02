# 简介

使用 Delino，您可以连接模型提供商，在自己的硬件上运行构建任务和编程智能体，也可以记录个人笔记并跟进任务。请先选择适合您任务的产品。

## 产品

| 产品                                          | 用途                                                                             |
| --------------------------------------------- | -------------------------------------------------------------------------------- |
| [Delino Gateway](/zh-Hans/guide/gateway)      | 为应用程序提供一个统一的端点，用于访问各个模型提供商。路由、密钥和预算由您管理。 |
| [OwnSand](/zh-Hans/guide/ownsand)             | 将您的 Linux、macOS 和 Windows 设备组成私有沙箱云。                              |
| [SandRun](/zh-Hans/guide/sandrun)             | 在您的 OwnSand 组织的设备上运行 GitHub Actions 作业和开发会话。                  |
| [SandCrew](/zh-Hans/guide/sandcrew)           | 在沙箱中与编程智能体协作，并在聊天中审查更改。                                   |
| [SandFlow](/zh-Hans/guide/sandflow)           | 将命令、智能体和审批组合成可重复执行的工作流。                                   |
| [DeliDev](/zh-Hans/guide/delidev)             | 从桌面管理会话、运行和环境。                                                     |
| [Lino](/zh-Hans/guide/lino)                   | 存储记忆并跟踪任务（仅限有权访问 Lino 的用户）。                                 |
| [BYOA](/zh-Hans/guide/byoa)                   | 为桌面应用程序添加编程智能体。智能体使用用户的登录身份和套餐运行。               |
| [账户与结算](/zh-Hans/guide/accounts-billing) | 使用同一个账户访问各项托管服务，并用预付余额支付使用费。                         |

### Delino Gateway

如果有多个应用程序或团队需要调用模型提供商的服务，请使用 Delino Gateway。每个应用程序都会获得一个工作区密钥，并通过模型别名调用模型。您可以更改别名对应的提供商、模型或凭据，而无需修改应用程序。您还可以设置预算并查看每个请求。

Delino Gateway 目前处于开发预览阶段。您需要在配有 PostgreSQL 数据库的 Linux 服务器上自行托管。Delino 还提供托管预览版 [Gateway Cloud](/zh-Hans/guide/gateway/cloud)，使用该版本需要 Delino 账户。

### OwnSand

如果用户或程序需要短期使用隔离的机器，而您的计算机有闲置资源，请使用 OwnSand。每个沙箱都是在您某台设备上运行的虚拟机。您可以通过控制台、命令行工具或 SDK 创建、使用和删除沙箱。

Delino 托管控制平面，负责为每个沙箱选择设备并控制访问权限。沙箱本身始终在您的设备上运行。

### SandRun

如果您的设备需要按队列处理 CI 作业，并在其他操作系统上执行构建任务，请使用 SandRun。SandRun 会为每个作业或会话创建一个 OwnSand 沙箱，并在工作结束时将其删除。

### SandCrew 和 SandFlow

如果您想与一个智能体对话，请使用 SandCrew。如果流程可能需要多个智能体、多条命令或多次决策，请使用 SandFlow。例如，您可以安排工作流定时执行检查，如果检查失败，先请求审批，再让智能体调查失败原因。

### DeliDev 和 Lino

使用 DeliDev，您可以通过桌面应用管理团队的工作。Lino 是一款独立的个人助理。它可以只保存资料，不执行任何操作。如果您希望 Lino 执行任务，请先设置一台计算机。

### BYOA

如果您正在开发一款需要运行 Codex 或 Claude Code 等编程智能体的桌面应用程序，请使用 Delino 推出的 BYOA（“Bring Your Own Agent”，即“自带智能体”）。BYOA 会在用户的计算机上查找智能体，启动智能体并显示其权限请求。它提供命令行工具、Tauri 插件和 React 组件。

## 产品如何协同工作

- Delino Gateway 可以独立使用。自行托管的网关不需要 Delino 账户。
- OwnSand 也可以独立使用。您需要一个 Delino 账户、一个组织、一个结算账户和至少一台设备。
- SandRun 使用 OwnSand。所有工作共用一个队列，因此 CI 作业和开发会话可以使用同一批设备。
- SandCrew 在 OwnSand 沙箱或 SandRun 开发会话中运行。SandFlow 可以在 OwnSand 上或通过 SandRun 运行命令和脚本，并请求 SandCrew 智能体。要查看工作进度，请打开最初发起该工作的产品。
- [Delino Console](/zh-Hans/guide/getting-started/console) 用于管理团队访问权限。[Delino CLI](/zh-Hans/guide/getting-started/cli) 让脚本可以访问 OwnSand、SandRun、SandCrew、SandFlow 以及共享的 MCP 服务器。
- BYOA 可以独立使用，不需要 Delino 账户。

### 示例：一台 Linux 服务器和两台 Mac

一个团队有一台 Linux 服务器和两台 Mac，希望用它们运行 CI 作业和编程智能体，以及测试桌面应用。

1. 所有者在 Delino Console 中创建团队，为 OwnSand 和 SandRun [关联结算账户](/zh-Hans/guide/accounts-billing#set-up-billing)，然后添加这三台计算机，并分别为其设置资源限制。
2. 所有者授予一名团队成员 SandRun 管理员权限。该管理员在同一组织中连接 GitHub。
3. 管理员创建运行器配置文件，例如优先级较高的 `linux-build` 和优先级较低的 `mac-test`。
4. 一名开发者推送了一次提交。由于工作流使用了 `sandrun-linux-build` 标签，SandRun 会在 Linux 服务器上创建沙箱，并在其中运行作业。
5. 笔记本电脑上的编程智能体需要在 macOS 上测试一项更改。它会创建开发会话，将项目复制到沙箱中，然后在其中一台 Mac 上运行测试。
6. 两台 Mac 都处于忙碌状态，因此后续请求会在同一个队列中等待。SandRun 会优先处理优先级最高的请求。
7. 团队还在自己的服务器上运行 Delino Gateway。编程智能体通过同一个模型别名调用模型，管理员为这些智能体设置预算。SandRun 和 OwnSand 不依赖网关，网关也不依赖它们。

月底，结算账户会显示上述所有工作产生的 OwnSand 用量，以及 CI 作业的 SandRun 费用。OwnSand 不按设备数量、成员数量或沙箱运行时长收费。请参阅[价格与用量](/zh-Hans/guide/accounts-billing/prices)。

## 数据存放位置

| 数据                                              | 位置                                                                                                               |
| ------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| 自行托管的 Gateway 的数据库、身份信息和提供商密钥 | 您的 Delino Gateway 安装实例。有关托管模式和混合模式的信息，请参阅 [Gateway Cloud](/zh-Hans/guide/gateway/cloud)。 |
| BYOA 智能体的提示词和会话                         | 用户的计算机和智能体使用的模型提供商。Delino 不会收到任何数据。                                                    |
| 沙箱磁盘和本地快照                                | 运行沙箱的设备。                                                                                                   |
| 已导出的快照                                      | 由 Delino 管理的存储空间。只有在您导出快照时，快照才会离开设备。                                                   |
| OwnSand 交互式命令的输出和文件                    | 网络条件允许时，数据直接在您的计算机和设备之间传输。否则，Delino 中继服务会转发数据，但不会存储数据。              |
| SandCrew 对话和聊天中显示的文件更改               | 沙箱结束后，SandCrew 会保留[对话记录](/zh-Hans/guide/sandcrew/sessions)。智能体还会将上下文发送给模型提供商。      |
| SandFlow 工作流定义、记忆和步骤结果               | SandFlow 为工作流所有者保留[运行历史记录](/zh-Hans/guide/sandflow/runs)。                                          |
| Lino 原始资料和生成的文档                         | Lino 将这些内容存储在您的账户中。每轮模型交互都可能将[摘录](/zh-Hans/guide/lino/memories)发送给提供商。            |
| 组织、成员、设备和沙箱列表                        | Delino Accounts 以及您使用的产品服务（OwnSand、SandRun、SandCrew、SandFlow、Gateway Cloud）                        |
| 结算账户、用量、余额和发票                        | Delino Accounts。Paddle 负责处理付款并保存付款详情。                                                               |

## 源代码和许可证

源代码位于 [delinoio/mono](https://github.com/delinoio/mono) 仓库中。

| 组件                                           | 许可证                                     |
| ---------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                 | Apache License 2.0                         |
| Delino CLI 和各 SDK                            | Apache License 2.0                         |
| BYOA                                           | Apache License 2.0                         |
| Web 控制台、DeliDev 和 Lino 应用               | Apache License 2.0                         |
| 托管服务端程序                                 | Functional Source License (`FSL-1.1-ALv2`) |
| OwnSand 设备代理程序及其在沙箱内运行的辅助程序 | Functional Source License (`FSL-1.1-ALv2`) |

对于采用 Functional Source License 的每个版本，自 Delino 发布该版本之日起两年后，其许可证将变更为 Apache License 2.0。完整条款请参阅各版本中的许可证文件。

## 后续步骤

- 前往[快速入门](/zh-Hans/guide/getting-started)，选择产品并准备好您的账户。
- 如需报告问题或寻求帮助，请发送电子邮件至 [support@delino.io](mailto:support@delino.io)，或参阅[获取帮助](/zh-Hans/guide/getting-started#get-help)。
