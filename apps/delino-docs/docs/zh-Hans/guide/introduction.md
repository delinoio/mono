# 简介

Delino 为在自有硬件上运行 AI 工作负载、沙箱和 CI 作业的团队开发工具。Delino Gateway、OwnSand 和 BYOA 均可独立使用。SandRun 通过 OwnSand 运行任务。

## 产品

| 产品                                          | 用途                                                                            |
| --------------------------------------------- | ------------------------------------------------------------------------------- |
| [Delino Gateway](/zh-Hans/guide/gateway)      | 为应用提供统一的模型提供商访问端点。你可以管理路由、密钥和预算。                |
| [OwnSand](/zh-Hans/guide/ownsand)             | 将你的 Linux、macOS 和 Windows 设备变成私有沙箱云。                             |
| [SandRun](/zh-Hans/guide/sandrun)             | 在你的 OwnSand 组织的设备上运行 GitHub Actions 作业、编程智能体会话和开发会话。 |
| [BYOA](/zh-Hans/guide/byoa)                   | 在桌面应用中集成编程智能体，使用用户自己的登录凭据和订阅方案。                  |
| [账户与计费](/zh-Hans/guide/accounts-billing) | 使用同一个账户访问各项托管服务，并从预付余额中支付使用费用。                    |

### Delino Gateway

如果多个应用或团队需要调用模型提供商的服务，可以使用 Delino Gateway。每个应用都会获得一个工作区密钥，并通过模型别名发起调用。你可以更改别名对应的提供商、模型或凭据，而无需修改应用。你还可以设置预算并查看每个请求。

Delino Gateway 目前处于开发预览阶段。你需要在配有 PostgreSQL 数据库的 Linux 服务器上自行托管。Delino 还提供托管预览版 [Gateway Cloud](/zh-Hans/guide/gateway)，使用该版本需要 Delino 账户。

### OwnSand

如果用户或程序需要短时间使用隔离的计算机，而你有可提供闲置资源的计算机，可以使用 OwnSand。每个沙箱都是在你的一台设备上运行的虚拟机。你可以通过控制台、命令行工具或 SDK 创建、使用和删除沙箱。

Delino 托管控制平面。控制平面为每个沙箱选择设备并控制访问权限。沙箱本身始终在你的设备上运行。

### SandRun

如果设备需要处理队列中的任务，例如 CI 作业、编程智能体任务和跨操作系统构建，可以使用 SandRun。SandRun 为每个作业或会话创建一个 OwnSand 沙箱，并在任务结束后将其删除。

### BYOA

如果你开发的桌面应用需要运行 Codex 或 Claude Code 等编程智能体，可以使用 Delino 推出的 BYOA（“Bring Your Own Agent”，即“自带智能体”）。BYOA 会在用户的计算机上查找并启动智能体，然后显示智能体的权限请求。BYOA 提供命令行工具、Tauri 插件和 React 组件。

## 各产品如何协同工作

- Delino Gateway 可独立使用。自行托管网关无需 Delino 账户。
- OwnSand 也可独立使用。你需要一个 Delino 账户、一个组织、一个计费账户和至少一台设备。
- SandRun 使用 OwnSand。所有任务共用一个队列，因此 CI 作业和智能体会话可以使用同一批设备。
- BYOA 可独立使用，无需 Delino 账户。

### 示例：一台 Linux 服务器和两台 Mac

某团队有一台 Linux 服务器和两台 Mac 电脑。团队希望用这些设备运行 CI 和编程智能体，并测试桌面应用。

1. 管理员创建一个 OwnSand 组织，关联计费账户，并将这三台计算机添加为设备。管理员为每台计算机设置沙箱可使用的资源量。
2. 管理员创建一个 SandRun 组织，将其与 OwnSand 组织关联，并连接 GitHub。
3. 管理员创建运行器配置文件，例如优先级较高的 `linux-build` 和优先级较低的 `mac-test`。
4. 开发者推送一次提交。由于工作流使用了 `sandrun-linux-build` 标签，SandRun 会在 Linux 服务器上创建一个沙箱，并在其中运行作业。
5. 笔记本电脑上的编程智能体需要在 macOS 上测试一项更改。它创建一个开发会话，将项目复制到沙箱中，然后在其中一台 Mac 上运行测试。
6. 两台 Mac 都在忙。后续请求在同一个队列中等待，SandRun 会优先启动优先级最高的请求。
7. 团队还在自己的服务器上运行 Delino Gateway。编程智能体通过同一个模型别名发起调用，管理员为它们设置预算。SandRun 和 OwnSand 不依赖网关，网关也不依赖它们。

月底，计费账户会显示所有这些任务产生的 OwnSand 用量。OwnSand 不按设备数量、成员数量或沙箱运行时长收费。请参阅[价格与用量](/zh-Hans/guide/accounts-billing/prices)。

## 数据存放位置

| 数据                             | 位置                                                                                                       |
| -------------------------------- | ---------------------------------------------------------------------------------------------------------- |
| 网关数据库、身份信息、提供商密钥 | 你部署的 Delino Gateway 实例中。                                                                           |
| BYOA 中智能体的提示词和会话      | 用户的计算机和智能体使用的模型提供商处。Delino 不会收到任何此类数据。                                      |
| 沙箱磁盘和本地快照               | 运行沙箱的设备上。                                                                                         |
| 导出的快照                       | Delino 管理的存储空间中。只有在你导出快照时，快照才会离开设备。                                            |
| 命令输出和文件内容               | 网络条件允许时，数据直接在你的计算机与设备之间传输。否则，由 Delino 中继服务转发，且该服务不存储这些数据。 |
| 组织、成员、设备和沙箱列表       | Delino 托管的 OwnSand 和 SandRun 控制平面中。                                                              |
| 计费账户、用量、余额和发票       | Delino Accounts 中。Paddle 负责处理付款并保管支付信息。                                                    |

## 源代码与许可证

源代码位于 [delinoio/mono](https://github.com/delinoio/mono) 仓库中。

| 组件                                       | 许可证                             |
| ------------------------------------------ | ---------------------------------- |
| Delino Gateway                             | Apache 许可证 2.0                  |
| OwnSand CLI、SandRun CLI 和各 SDK          | Apache 许可证 2.0                  |
| BYOA                                       | Apache 许可证 2.0                  |
| Web 控制台                                 | Apache 许可证 2.0                  |
| 托管服务端程序                             | 功能源代码许可证（`FSL-1.1-ALv2`） |
| OwnSand 设备代理及其在沙箱内运行的辅助程序 | 功能源代码许可证（`FSL-1.1-ALv2`） |

采用功能源代码许可证的每个版本都会在 Delino 发布该版本两年后改用 Apache 许可证 2.0。各发行版中的许可证文件包含完整条款。

## 后续步骤

- 前往[快速入门](/zh-Hans/guide/getting-started)，选择产品并准备好账户。
