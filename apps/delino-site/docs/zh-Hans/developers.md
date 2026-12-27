---
title: 开发者
description: 在您自己的硬件上运行 AI 网关、私有虚拟机沙箱、CI 队列和桌面编程智能体。
sidebar: false
outline: false
---

# 在您自己的硬件上运行 AI 工作负载、沙箱和 CI

您可以单独使用各款 Delino 工具，也可以将它们组合成由您的团队掌控的私有执行栈。

[阅读文档](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## 产品

### Delino Gateway

让您的应用通过统一的端点访问各家模型提供商的服务。无需修改应用，即可管理模型别名、工作区密钥、凭据轮换、预算和请求可见性。提供基于 Apache 2.0 许可证的自托管开发预览版和托管预览版（Gateway Cloud）。

[阅读 Delino Gateway 指南](https://docs.delino.io/guide/gateway)

### OwnSand

将您的 Linux、macOS 和 Windows 设备打造成私有沙箱云。每个沙箱都以独立隔离的虚拟机运行，虚拟磁盘始终保留在您的设备上。您可以通过 Web 控制台、Delino CLI 或 Go SDK 管理设备和沙箱。

[阅读 OwnSand 指南](https://docs.delino.io/guide/ownsand)

### SandRun

通过统一的优先级队列，在您的 OwnSand 设备上运行 GitHub Actions 作业和交互式开发会话。每个作业或会话都会获得一个全新的虚拟机沙箱，工作结束后系统会自动清理该沙箱。

[阅读 SandRun 指南](https://docs.delino.io/guide/sandrun)

### BYOA by Delino

将 OpenAI Codex、Claude Code、Grok Build、Google Antigravity CLI 和 OpenCode 等编程智能体嵌入 Tauri 桌面应用。每位用户都可以通过 `byoa` 命令、Tauri 插件和 React 组件，使用自己的登录账号和订阅套餐运行智能体。

[阅读 BYOA 指南](https://docs.delino.io/guide/byoa)

## 产品如何协同工作

- **Delino Gateway** 可独立使用。自托管网关无需 Delino 账号。
- **OwnSand** 可独立使用，您需要拥有 Delino 账号、组织、结算账户以及至少一台已注册的设备。
- **SandRun** 基于 OwnSand 构建，让 CI 作业和开发会话共用一个队列和同一批设备。
- **BYOA by Delino** 可独立使用，无需 Delino 账号。

## 许可证

所有源代码均托管在 [delinoio/mono](https://github.com/delinoio/mono)。

| 组件                                                 | 许可证                                      |
| ---------------------------------------------------- | ------------------------------------------- |
| Delino Gateway、Delino CLI、SDK、BYOA 和 Web 控制台  | Apache 许可证 2.0                           |
| 托管控制平面和 OwnSand 设备代理程序 / 客户机辅助程序 | Functional Source License（`FSL-1.1-ALv2`） |

根据 `FSL-1.1-ALv2` 发布的每个版本都会在发布两年后转为采用 Apache 许可证 2.0。

您是否正在寻找一款用于日常笔记、链接管理和监控的个人 AI 助理？[认识 Lino](/zh-Hans/lino)，或查看[隐私与硬件](/zh-Hans/privacy)，了解数据存储在哪里。
