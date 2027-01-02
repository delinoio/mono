# 快速入门

根据您的任务选择产品，准备好账户和硬件，然后按照相应产品的指南继续操作。

## 选择产品

| 任务                           | 产品                                                                               |
| ------------------------------ | ---------------------------------------------------------------------------------- |
| 通过一个端点发送模型请求       | [Delino Gateway](/zh-Hans/guide/gateway)                                           |
| 使用托管网关或管理混合模式网关 | [Gateway Cloud](/zh-Hans/guide/gateway/cloud)                                      |
| 在您的设备上创建隔离的沙箱     | [OwnSand](/zh-Hans/guide/ownsand)                                                  |
| 在设备上运行 CI 作业或开发会话 | 先使用 [OwnSand](/zh-Hans/guide/ownsand)，再使用 [SandRun](/zh-Hans/guide/sandrun) |
| 让编程智能体在沙箱中工作       | [SandCrew](/zh-Hans/guide/sandcrew)                                                |
| 定时执行任务或等待审批         | [SandFlow](/zh-Hans/guide/sandflow)                                                |
| 在桌面端管理智能体和设备       | [DeliDev](/zh-Hans/guide/delidev)                                                  |
| 保存个人笔记并跟踪提醒事项     | [Lino](/zh-Hans/guide/lino)（仅限有访问权限的用户）                                |
| 为桌面应用添加编程智能体       | [BYOA](/zh-Hans/guide/byoa)                                                        |

## 检查使用要求

| 产品           | Delino 账户 | 结算账户          | 其他要求                                                                                                                                                                                                    |
| -------------- | ----------- | ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | 不需要      | 不需要            | 一台 Linux 主机和一个 PostgreSQL 数据库                                                                                                                                                                     |
| Gateway Cloud  | 需要        | 托管推理需要      | 托管推理需要您自己的提供商凭据，混合模式需要本地网关                                                                                                                                                        |
| OwnSand        | 需要        | 需要              | 一台支持硬件虚拟化的 Linux、macOS 或 Windows 计算机                                                                                                                                                         |
| SandRun        | 需要        | 通过 OwnSand 结算 | 一个至少有一台设备的 OwnSand 组织。GitHub Actions 作业还需要一个 GitHub 组织和[关联服务](/zh-Hans/guide/accounts-billing#set-up-billing)。                                                                  |
| SandCrew       | 需要        | 通过 OwnSand 结算 | 供应商凭据，以及获准使用的 SandRun 开发会话配置文件或 OwnSand 沙箱（通过 CLI 或 MCP）                                                                                                                       |
| SandFlow       | 需要        | 通过 OwnSand 结算 | [关联服务](/zh-Hans/guide/accounts-billing#set-up-billing)、Linux 运行器配置文件（在 Linux 镜像中包含用于 TypeScript 工作流的 SJE JavaScript 运行时）或直接使用 OwnSand，以及用于智能体任务的 SandCrew 配置 |
| DeliDev        | 需要        | 视产品而定        | 桌面应用安装程序以及您所用产品的访问权限                                                                                                                                                                    |
| Lino           | 需要        | 用于 AI 任务      | 一个 Lino 构建版本。配置用于 AI 任务的计算机需要启用 OwnSand 结算。                                                                                                                                         |
| BYOA           | 不需要      | 不需要            | 已安装的编程智能体。构建应用还需要 Rust、Node.js 和 Tauri 3。                                                                                                                                               |

结算账户需要开通每月 10 美元的订阅。[账户与结算](/zh-Hans/guide/accounts-billing)介绍了结算账户，[价格与用量](/zh-Hans/guide/accounts-billing/prices)列出了各项价格。

如果您使用自托管的 Gateway 或 BYOA，请直接查看相应产品的指南。如果您使用托管产品，请查看 [Delino Console 访问指南](/zh-Hans/guide/getting-started/console)。仅当您的组织使用 OwnSand、SandRun、SandFlow 或 Gateway Cloud 托管推理时，才需要按照结算步骤操作。

## 登录 {#sign-in}

登录 [Delino Console](https://console.delino.io)。Delino 会自动为您创建个人组织。

登录后，控制台会打开您的个人组织。有关登录方式，请参阅 [Delino 账户](/zh-Hans/guide/accounts-billing/account)。

## 创建或加入组织 {#organization}

一个组织在所有产品中共用一份成员列表。OwnSand 管理设备和沙箱，SandRun 管理运行器配置文件和集成。产品链接默认打开您的个人组织。如需与团队协作，请先在 Delino Console 中选择团队所属的组织，然后在该组织中打开产品。

- 如需为团队创建组织，请选择**创建组织**，然后输入名称和 URL。您将成为该组织的所有者。
- 在**设置** → **成员**中，团队所有者或管理员输入成员的电子邮件地址，然后分享邀请链接。受邀者必须使用该已验证的主电子邮件地址登录，并在 7 天内接受邀请。
- 所有者拥有所有产品的管理员权限。对于其他所有成员（包括组织管理员），所有者需在**设置** → **权限**中逐一授予各产品的访问权限。

OwnSand 组织从一开始就需要结算账户。如果没有结算账户，OwnSand 将拒绝添加新设备、创建沙箱和创建快照。请按以下步骤设置结算账户：

1. 在 [Delino Accounts](https://accounts.delino.io) 中创建结算账户并开通订阅。
2. 在 Delino Accounts 的结算账户中打开**组织**，输入组织短标识符（slug），然后选择**关联服务**。

完整操作步骤请参阅[账户与结算](/zh-Hans/guide/accounts-billing#set-up-billing)。

## 安装命令行工具

您可以在 Delino Console 中完成大多数任务。请根据需要下载以下工具。

- **OwnSand 设备代理程序：**安装在每台运行沙箱的计算机上。
- **[Delino CLI](/zh-Hans/guide/getting-started/cli)：**用于脚本、文件传输、开发会话、SandCrew 会话、SandFlow 工作流以及 Delino MCP 服务器。
- **Delino Gateway：**安装在运行网关的服务器上。

[下载](/zh-Hans/guide/getting-started/downloads)页面列出了可下载的文件，并说明了如何校验、安装、更新和卸载这些工具。

## 继续使用产品指南

1. **OwnSand：**[添加设备并创建沙箱](/zh-Hans/guide/ownsand)。
2. **SandRun：**[创建运行器配置文件](/zh-Hans/guide/sandrun)。
3. **Delino Gateway：**[启动网关并发送测试请求](/zh-Hans/guide/gateway)。
4. **BYOA：**[构建一个运行智能体的小型应用](/zh-Hans/guide/byoa/quickstart)。
5. **SandCrew：**[允许使用配置文件并连接编程智能体](/zh-Hans/guide/sandcrew/setup)。
6. **SandFlow：**[运行工作流](/zh-Hans/guide/sandflow)。
7. **DeliDev：**[安装桌面应用](/zh-Hans/guide/delidev/installation)。
8. **Lino：**[保存您的第一条笔记](/zh-Hans/guide/lino)。
9. **Gateway Cloud：**[设置托管推理或混合模式](/zh-Hans/guide/gateway/cloud)。

## 获取帮助 {#get-help}

如需报告问题，请[在 GitHub 上提交议题](https://github.com/delinoio/mono/issues/new)。GitHub 议题是公开的。请提供以下信息：

- 产品名称及版本，或控制台名称。
- 如果您使用命令行工具或代理程序，请提供操作系统和处理器架构。
- 操作步骤、预期结果和实际结果。
- 完整的错误消息。

请勿包含 API 密钥、令牌、邀请链接、发票或其他私密数据。

请勿针对安全问题提交公开议题。请改为[在 GitHub 上提交私密报告](https://github.com/delinoio/mono/security/advisories/new)。
