# 入门指南

根据任务选择产品，准备好账号和硬件，然后继续阅读相应产品的指南。

## 选择产品

| 任务                                       | 产品                                                                               |
| ------------------------------------------ | ---------------------------------------------------------------------------------- |
| 通过统一端点发送模型请求                   | [Delino Gateway](/zh-Hans/guide/gateway)                                           |
| 在自己的设备上创建隔离沙箱                 | [OwnSand](/zh-Hans/guide/ownsand)                                                  |
| 在设备上运行 CI 作业、编程智能体或开发会话 | 先使用 [OwnSand](/zh-Hans/guide/ownsand)，再使用 [SandRun](/zh-Hans/guide/sandrun) |
| 为桌面应用添加编程智能体                   | [BYOA](/zh-Hans/guide/byoa)                                                        |

## 检查所需条件

| 产品           | Delino 账号 | 结算账号          | 其他要求                                                                            |
| -------------- | ----------- | ----------------- | ----------------------------------------------------------------------------------- |
| Delino Gateway | 不需要      | 不需要            | 一台 Linux 主机和一个 PostgreSQL 数据库                                             |
| OwnSand        | 需要        | 需要              | 一台支持硬件虚拟化的 Linux、macOS 或 Windows 计算机                                 |
| SandRun        | 需要        | 通过 OwnSand 使用 | 一个至少有一台设备的 OwnSand 组织。运行 GitHub Actions 作业还需要一个 GitHub 组织。 |
| BYOA           | 不需要      | 不需要            | 已安装的编程智能体。开发应用还需要 Rust、Node.js 和 Tauri 3                         |

结算账号需要订阅，费用为每月 10 美元。[账号与结算](/zh-Hans/guide/accounts-billing)介绍了结算账号，[价格与用量](/zh-Hans/guide/accounts-billing/prices)列出了各项价格。

如果你选择了 Delino Gateway 或 BYOA，请直接前往 [Delino Gateway 指南](/zh-Hans/guide/gateway)或 [BYOA 指南](/zh-Hans/guide/byoa)。以下各节适用于 OwnSand 和 SandRun。

## 登录 {#sign-in}

1. 打开 [OwnSand 控制台](https://ownsand.delino.io)或 [SandRun 控制台](https://sandrun.delino.io)。
2. 如果未打开登录页面，请选择**使用 Delino 登录**。
3. 登录或创建账号。同一个账号可用于这两个控制台和 [Delino Accounts](https://accounts.delino.io)。

登录后，控制台会显示你所属的组织。有关登录方式，请参阅 [Delino 账号](/zh-Hans/guide/accounts-billing/account)。

## 创建或加入组织 {#organization}

组织用于管理设备或运行器以及组织成员。OwnSand 和 SandRun 各自拥有独立的组织和成员列表。

- **创建组织：** 选择**创建组织**并输入名称。你将成为该组织的所有者。
- **加入组织：** 打开管理员发来的邀请链接，接受邀请。你也可以将链接粘贴到控制台的组织列表中。

OwnSand 组织创建后就需要关联结算账号。如果没有结算账号，OwnSand 将拒绝添加新设备、创建新沙箱和新快照。请按以下步骤设置结算账号：

1. 在 [Delino Accounts](https://accounts.delino.io) 中创建结算账号并开始订阅。
2. 在 OwnSand 控制台中，打开**设置**，然后打开**结算与用量**。选择**关联结算账号**。

完整步骤请参阅[账号与结算](/zh-Hans/guide/accounts-billing#set-up-billing)。

## 安装命令行工具

大多数任务都可以在控制台中完成，无需使用命令行工具。以下情况需要下载相应工具：

- **OwnSand 设备代理：** 每台运行沙箱的计算机都需要安装。
- **OwnSand CLI 和 SandRun CLI：** 用于运行脚本、传输文件、使用开发会话和 SandRun 的 MCP 服务器。
- **Delino Gateway：** 需要安装在运行网关的服务器上。

[下载](/zh-Hans/guide/getting-started/downloads)页面列出了可下载的文件，并提供了验证、安装、更新和卸载步骤。

## 继续阅读产品指南

1. **OwnSand：** [添加设备并创建沙箱](/zh-Hans/guide/ownsand)。
2. **SandRun：** [关联 OwnSand 并创建运行器配置文件](/zh-Hans/guide/sandrun)。
3. **Delino Gateway：** [启动网关并发送测试请求](/zh-Hans/guide/gateway)。
4. **BYOA：** [构建一个运行智能体的小型应用](/zh-Hans/guide/byoa/quickstart)。

## 获取帮助 {#get-help}

如需报告问题，请[在 GitHub 上提交 Issue](https://github.com/delinoio/mono/issues/new)。GitHub Issue 是公开的。请提供以下信息：

- 产品名称和版本，或控制台名称。
- 如果使用命令行工具或代理，请提供操作系统和处理器架构。
- 操作步骤、预期结果和实际结果。
- 完整的错误消息。

请勿提供 API 密钥、令牌、邀请链接、发票或其他私密数据。

请勿提交公开的 Issue 来报告安全问题。请改为[在 GitHub 上提交私密报告](https://github.com/delinoio/mono/security/advisories/new)。
