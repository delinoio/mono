# 入门指南

根据任务选择产品，准备好账户和硬件，然后继续阅读相应产品的指南。

## 选择产品

| 任务                           | 产品                                                                               |
| ------------------------------ | ---------------------------------------------------------------------------------- |
| 通过一个端点发送模型请求       | [Delino Gateway](/zh-Hans/guide/gateway)                                           |
| 在自己的设备上创建隔离沙箱     | [OwnSand](/zh-Hans/guide/ownsand)                                                  |
| 在设备上运行 CI 作业或开发会话 | 先使用 [OwnSand](/zh-Hans/guide/ownsand)，再使用 [SandRun](/zh-Hans/guide/sandrun) |
| 为桌面应用添加编程智能体       | [BYOA](/zh-Hans/guide/byoa)                                                        |

## 检查所需条件

| 产品           | Delino 账户 | 结算账户          | 其他要求                                                                            |
| -------------- | ----------- | ----------------- | ----------------------------------------------------------------------------------- |
| Delino Gateway | 不需要      | 不需要            | 一台 Linux 主机和一个 PostgreSQL 数据库                                             |
| OwnSand        | 需要        | 需要              | 一台支持硬件虚拟化的 Linux、macOS 或 Windows 计算机                                 |
| SandRun        | 需要        | 通过 OwnSand 使用 | 一个至少有一台设备的 OwnSand 组织。运行 GitHub Actions 作业还需要一个 GitHub 组织。 |
| BYOA           | 不需要      | 不需要            | 已安装的编程智能体。开发应用还需要 Rust、Node.js 和 Tauri 3                         |

结算账户需要订阅，费用为每月 10 美元。[账户与计费](/zh-Hans/guide/accounts-billing)介绍了结算账户，[价格与用量](/zh-Hans/guide/accounts-billing/prices)列出了各项价格。

如果您选择了 Delino Gateway 或 BYOA，请直接前往 [Delino Gateway 指南](/zh-Hans/guide/gateway)或 [BYOA 指南](/zh-Hans/guide/byoa)。以下各节适用于 OwnSand 和 SandRun。

## 登录 {#sign-in}

请登录 [Delino Console](https://console.delino.io)。系统会自动创建您的个人组织。

登录后，控制台会显示您所属的组织。登录方式请参阅 [Delino 账户](/zh-Hans/guide/accounts-billing/account)。

## 创建或加入组织 {#organization}

组织中的所有产品共用一份成员列表。OwnSand 管理设备和沙箱，SandRun 管理运行器配置文件和集成。 产品链接会打开您的个人组织。如需团队协作，请先在 Delino Console 中选择团队组织，再从该组织打开产品。

- 如需团队组织，请选择**创建组织**，输入名称和网址。您将成为所有者。
- 团队所有者或管理员在**设置** → **成员**中输入成员的电子邮件地址并分享邀请链接。收件人须使用该地址作为已验证的主邮箱登录，并在 7 天内接受邀请。
- 所有者拥有所有产品的管理权限。对于包括组织管理员在内的其他成员，所有者需在**设置** → **权限**中逐个授予产品访问权限。

OwnSand 组织从一开始就需要结算账户。如果没有结算账户，OwnSand 会拒绝新设备、新沙箱和新快照。请按以下步骤准备结算账户：

1. 在 [Delino Accounts](https://accounts.delino.io) 中创建结算账户并开始订阅。
2. 在 OwnSand 控制台中，依次打开**设置**和**计费与用量**，然后选择**关联结算账户**。

完整步骤请参阅[账户与计费](/zh-Hans/guide/accounts-billing#set-up-billing)。

## 安装命令行工具

您可以在 Delino Console 中完成大部分任务。请根据需要下载以下工具。

- **OwnSand 设备代理程序：** 每台运行沙箱的计算机都需要安装。
- **Delino CLI：** 用于运行脚本、传输文件、使用开发会话和 SandRun 的 MCP 服务器。
- **Delino Gateway：** 需要安装在运行网关的服务器上。

[下载](/zh-Hans/guide/getting-started/downloads)页面列出了可下载的文件，并提供了验证、安装、更新和卸载步骤。

## 继续阅读产品指南

1. **OwnSand：** [添加设备并创建沙箱](/zh-Hans/guide/ownsand)。
2. **SandRun:** [创建运行器配置文件](/zh-Hans/guide/sandrun).
3. **Delino Gateway：** [启动网关并发送测试请求](/zh-Hans/guide/gateway)。
4. **BYOA：** [构建一个运行智能体的小型应用](/zh-Hans/guide/byoa/quickstart)。

## 获取帮助 {#get-help}

如需报告问题，请[在 GitHub 上提交 Issue](https://github.com/delinoio/mono/issues/new)。GitHub Issue 是公开的。请提供以下信息：

- 产品名称和版本，或控制台名称。
- 如果使用命令行工具或代理程序，请提供操作系统和处理器架构。
- 操作步骤、预期结果和实际结果。
- 完整的错误消息。

请勿提供 API 密钥、令牌、邀请链接、发票或其他私密数据。

请勿提交公开的 Issue 来报告安全问题。请改为[在 GitHub 上提交私密报告](https://github.com/delinoio/mono/security/advisories/new)。
