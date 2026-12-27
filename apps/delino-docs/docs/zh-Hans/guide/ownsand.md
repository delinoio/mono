# OwnSand

OwnSand 将团队自有的设备组成一个私有沙箱云。用户和程序可以在这些设备上创建、使用和删除相互隔离的沙箱。

## 适用对象

如果您需要在自有硬件上使用短期、隔离的机器，可以使用 OwnSand，例如用于测试环境、编程智能体，或运行不受信任代码的任务。[SandRun](/zh-Hans/guide/sandrun) 使用 OwnSand 运行 GitHub Actions 任务和开发会话。

OwnSand 不提供计算机。您必须先添加至少一台 Linux、macOS 或 Windows 设备，才能创建沙箱。

## OwnSand 的工作原理

- **组织**包含设备、沙箱、成员和 API 密钥。不同组织之间不共享任何内容。
- **设备**是运行 OwnSand 设备代理程序的计算机。每台设备仅属于一个组织。
- **控制平面**是由 Delino 托管的服务。它为每个沙箱选择设备并检查访问权限，但不运行沙箱。
- **基础镜像**是新沙箱启动时使用的磁盘镜像。它由您安装或构建，并保存在设备上。
- **沙箱**是在一台设备上运行的虚拟机。在沙箱结束之前，它始终位于该设备上。
- **快照**保存沙箱的磁盘内容。**模板**为快照命名，方便您基于该快照创建沙箱。

您可以通过[控制台](https://console.delino.io/products/ownsand)、`delino` 命令行工具或 Go SDK 使用 OwnSand。控制台不支持在沙箱中运行命令或查看文件。请使用命令行工具或 SDK 执行这些操作。

## 沙箱的生命周期

创建沙箱时，您可以设置其时间限制。**空闲 TTL** 会结束无人使用的沙箱。**最大 TTL** 会在固定时间结束沙箱，最晚为创建后 7 天。达到任一时间限制时，OwnSand 会删除沙箱及其磁盘。最大 TTL 是可选的。如果不设置，沙箱可以一直运行，直到您删除它或空闲 TTL 到期。

## 支持的设备

| 设备    | 沙箱           | 要求                                                                  |
| ------- | -------------- | --------------------------------------------------------------------- |
| Linux   | Linux          | `amd64` 或 `arm64` 架构，且可访问 `/dev/kvm`                          |
| macOS   | Linux、macOS   | 搭载 Apple 芯片，运行 macOS 15 或更高版本                             |
| Windows | Linux、Windows | Windows Server 或 Windows 11 专业版、企业版或教育版，且已启用 Hyper-V |

- 沙箱的处理器架构与其所在设备相同。OwnSand 不模拟其他架构。
- 每台 Mac 最多可同时运行两个 macOS 沙箱。
- Windows 沙箱需要 x64 设备。当前版本的 Windows 沙箱无法访问网络。

## 当前版本的限制

- Delino 只提供 Linux 基础镜像。macOS 和 Windows 基础镜像需要您自行构建。
- 沙箱不接受任何来自网络的连接。您只能通过命令和文件使用沙箱。
- 命令不接收标准输入，因此无法运行交互式程序。
- 停止或重启设备代理程序会导致设备上的所有沙箱结束，包括已暂停的沙箱。
- 沙箱不会迁移到其他设备。
- TypeScript SDK 尚未发布。

## 设置 OwnSand

- [快速入门](/zh-Hans/guide/ownsand/quickstart)：从空白账号开始，到在 Linux 设备上的沙箱中运行命令。
- [Linux 设备](/zh-Hans/guide/ownsand/linux-devices)、[macOS 设备](/zh-Hans/guide/ownsand/macos-devices)和 [Windows 设备](/zh-Hans/guide/ownsand/windows-devices)：系统要求和安装方法。
- [基础镜像](/zh-Hans/guide/ownsand/base-images)：各类镜像包含的内容，以及如何构建或替换镜像。
- [更大的 Linux 镜像](/zh-Hans/guide/ownsand/larger-linux-image)：使用带有软件包管理器的 Linux 发行版。
- [管理设备](/zh-Hans/guide/ownsand/manage-devices)：设置限额、排空设备、更新和移除设备。

## 使用沙箱

- [沙箱](/zh-Hans/guide/ownsand/sandboxes)：创建选项、状态、时间限制、暂停和恢复。
- [命令和文件](/zh-Hans/guide/ownsand/commands-and-files)：运行命令和复制文件。
- [快照和模板](/zh-Hans/guide/ownsand/snapshots-and-templates)：保存已配置好的沙箱，并基于它启动新沙箱。
- [网络](/zh-Hans/guide/ownsand/networking)：网络模式、连接和防火墙规则。

## 管理和参考

- [组织与访问权限](/zh-Hans/guide/ownsand/organizations)：成员、角色和 API 密钥。
- [命令行工具](/zh-Hans/guide/ownsand/cli)、[设备代理程序](/zh-Hans/guide/ownsand/agent)和 [Go SDK](/zh-Hans/guide/ownsand/go-sdk)。
- [安全与数据](/zh-Hans/guide/ownsand/security)：各类数据的存储位置，以及如何替换凭据。
- [故障排除](/zh-Hans/guide/ownsand/troubleshooting)：提示信息、原因和解决方法。

[账号与计费](/zh-Hans/guide/accounts-billing)列出了 OwnSand 的价格。
