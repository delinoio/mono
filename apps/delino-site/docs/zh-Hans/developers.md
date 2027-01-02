---
title: 开发者
description: 选择模型网关，在私有沙箱中运行 CI 和编程智能体，或使用 SandFlow 实现工作流自动化。
sidebar: false
outline: false
---

# 在自己的硬件上运行 AI 工作负载、沙箱和 CI

从一台由您掌控的机器开始。只需注册一次，即可用它运行 CI 作业、与编程智能体对话或执行定时工作流。您也可以直接使用 Delino Gateway 或 BYOA，无需注册机器。

[打开 Delino Console](https://console.delino.io) · [阅读文档](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## 产品

### Delino Gateway

让您的应用通过统一的端点访问各家模型提供商的服务。无需修改应用代码，即可管理模型别名、虚拟密钥、凭据轮换、预算和请求日志。提供采用 Apache 2.0 许可证的自托管开发预览版，以及托管预览版（Gateway Cloud）。

[阅读 Delino Gateway 指南](https://docs.delino.io/guide/gateway) · [打开 Gateway Cloud](https://console.delino.io/products/gateway)

### OwnSand

将您的 Linux、macOS 和 Windows 机器打造成私有沙箱云。每个沙箱都以独立的虚拟机运行，磁盘保留在您的设备上。您可以在 Web 控制台中管理设备，并通过控制台、Delino CLI 或 Go SDK 操作沙箱。

[阅读 OwnSand 指南](https://docs.delino.io/guide/ownsand) · [打开 OwnSand](https://console.delino.io/products/ownsand)

### SandRun

通过优先级队列在您的 OwnSand 设备上运行 GitHub Actions 作业。每个作业都会获得一个全新的虚拟机沙箱，工作结束后系统会自动删除该沙箱。

[阅读 SandRun 指南](https://docs.delino.io/guide/sandrun) · [打开 SandRun](https://console.delino.io/products/sandrun)

### SandCrew

使用您自己或您所在组织的提供商凭据，启动 Claude Code 或 OpenAI Codex 编程会话。您可以让智能体排查测试失败的原因，查看代码差异，并在聊天中回应权限请求。您还可以暂停会话，稍后再恢复，无需创建拉取请求。

[打开 SandCrew](https://console.delino.io/products/sandcrew)

### SandFlow

用自然语言描述目标和约束条件，或用 TypeScript 编写工作流。您可以手动启动工作流，也可以按计划或由事件触发运行。例如，运行测试命令，让智能体排查失败原因，然后等待批准再继续。运行历史记录会显示每个步骤所用的设备、尝试次数和结果。

[打开 SandFlow](https://console.delino.io/products/sandflow)

### DeliDev

使用同一款原生桌面应用即可继续 SandCrew 对话、回应权限请求、批准 SandFlow 步骤、查看排队中的 SandRun 作业或控制 OwnSand 沙箱。它还可以通过 BYOA 运行您计算机上安装的编程智能体。需要使用 Web 界面时，在 Delino Console 中打开同一组织下的相应产品即可。移动版目前处于内部测试阶段。

[下载适用于 Linux、macOS 或 Windows 的 DeliDev](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)

### Delino CLI

发布的 CLI 二进制文件未内置 Logto 配置，因此使用 `delino login` 需要您自己的 Logto CLI 设置。请为每项服务使用单独的 API 密钥：

- 在 Delino Console 中创建个人或组织级 OwnSand API 密钥（`OWNSAND_API_KEY`），配合 `delino ownsand` 列出设备并管理沙箱（您也可以在控制台中创建用于 SandRun 开发会话的个人 `SANDRUN_API_KEY`）。
- 使用通过已配置的 `delino login` 会话创建的密钥，配合 `delino sandcrew`（`SANDCREW_API_KEY`）管理编程智能体会话，配合 `delino sandflow`（`SANDFLOW_API_KEY`）管理工作流。如果未配置该登录方式，请在 [Delino Console](https://console.delino.io) 中使用 SandCrew 和 SandFlow。
- 使用 `delino mcp` 在已配置的服务间运行共享 MCP 服务器。请在 [Delino Console](https://console.delino.io/products/sandrun) 中查看 SandRun 的 GitHub Actions 作业。

[安装 Delino CLI](https://docs.delino.io/guide/getting-started/downloads) · [设置 API 密钥](https://docs.delino.io/guide/getting-started/downloads#access)

### BYOA by Delino

将 OpenAI Codex、Claude Code、Grok Build、Google Antigravity CLI 和 OpenCode 等编程智能体嵌入 Tauri 桌面应用。通过 `byoa` 命令、Tauri 插件和 React 组件，每位用户都可以使用自己的登录账号和套餐运行智能体。

[阅读 BYOA 指南](https://docs.delino.io/guide/byoa)

## 各产品如何协同工作

在 [Delino Console](https://console.delino.io) 中选择一个组织，即可在该组织内切换产品。本页的产品链接默认打开您的个人组织。如需使用团队组织，请先在控制台中选择相应团队，再打开产品。所有者需分别授予各产品的访问权限。

- **Delino Gateway** 可独立使用。使用自托管网关无需 Delino 账户。
- **OwnSand** 可独立使用，您需要有 Delino 账户、组织、结算账户和至少一台已注册的设备。
- **SandRun** 基于 OwnSand 构建，通过优先级队列在同一批机器上调度 GitHub Actions CI 作业。
- **SandCrew** 直接在 OwnSand 沙箱中运行编程智能体会话，或在已配置的情况下于旧版 SandRun 运行器配置文件中运行。管理员可指定团队能够使用的配置文件。
- **SandFlow** 在 OwnSand 或 SandRun 上运行沙箱命令，并将智能体任务交给 SandCrew。您可以从工作流运行记录中打开关联会话，查看智能体执行了哪些操作。
- **DeliDev** 和 **Delino CLI** 都是客户端。您无需注册用于连接沙箱的计算机。
- **BYOA by Delino** 可独立使用，无需 Delino 账户。

[设置组织和结算信息](https://docs.delino.io/guide/getting-started) · [管理您的账户](https://accounts.delino.io)

## 许可协议

公开的源代码托管在 [delinoio/mono](https://github.com/delinoio/mono)。

| 组件                                                                | 许可证                                      |
| ------------------------------------------------------------------- | ------------------------------------------- |
| 自托管 Delino Gateway、DeliDev、Delino CLI、SDK、BYOA 和 Web 控制台 | Apache License 2.0                          |
| OwnSand 设备代理程序和客户机辅助程序                                | Functional Source License（`FSL-1.1-ALv2`） |

根据 `FSL-1.1-ALv2` 发布的每个版本都会在发布两年后转为采用 Apache License 2.0。

正在寻找一款能帮您管理日常笔记和链接、执行监控任务的个人 AI 助手？[认识 Lino](/zh-Hans/lino)，或查看[隐私与硬件](/zh-Hans/privacy)，了解数据保存在何处。

需要报告问题或寻求帮助吗？请发送电子邮件至 [support@delino.io](mailto:support@delino.io)。
