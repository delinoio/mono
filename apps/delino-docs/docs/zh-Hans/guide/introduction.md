# 简介

Delino 为在自有硬件上运行 AI 工作负载、沙箱和 CI 作业的团队打造开发者工具。

## 产品

| 产品                                     | 用途                                                                            |
| ---------------------------------------- | ------------------------------------------------------------------------------- |
| [Delino Gateway](/zh-Hans/guide/gateway) | 让应用通过一个端点使用多家模型提供商。路由、密钥和预算由您管理。                |
| [OwnSand](/zh-Hans/guide/ownsand)        | 将您的 Linux、macOS 和 Windows 设备变成私有沙箱云。                             |
| [SandRun](/zh-Hans/guide/sandrun)        | 在您的 OwnSand 组织的设备上运行 GitHub Actions 作业、编码智能体会话和开发会话。 |

## 产品如何协同工作

- Delino Gateway 可独立运行。它由您自行托管，不需要 Delino 账户。
- OwnSand 将每个沙箱作为虚拟机运行在您的某台设备上。选择设备和管理访问权限的控制平面由 Delino 托管。
- SandRun 使用 OwnSand。它用一个队列管理所有工作，因此 CI 作业和智能体会话可以使用相同的设备。

## 数据的存放位置

- 自托管的 Delino Gateway 将数据库、身份和提供商凭据保存在您的安装环境中。
- 沙箱磁盘和本地快照保留在您的设备上。只有在您导出快照时，快照才会离开设备。
- 在网络允许的情况下，OwnSand 会在您的计算机与设备之间直接传输命令输出和文件内容。否则，数据由 Delino 中继转发，中继不会存储这些数据。

## 源代码和许可证

源代码位于 [delinoio/mono](https://github.com/delinoio/mono) 仓库。Delino Gateway、命令行工具和 SDK 使用 Apache License 2.0。托管服务器、OwnSand 设备代理及其客户机辅助程序使用 Functional Source License（`FSL-1.1-ALv2`）。

## 下一步

前往[快速入门](/zh-Hans/guide/getting-started)选择产品。
