# OwnSand

OwnSand 将您团队拥有的设备变成私有沙箱云。用户和程序可以在这些设备上创建、使用和删除相互隔离的沙箱。

## 适用对象

如果您需要在自己的硬件上运行短期使用且相互隔离的虚拟机，例如用于搭建测试环境、运行编程智能体或执行不受信任的代码的作业，可以使用 OwnSand。[SandRun](/zh-Hans/guide/sandrun) 使用 OwnSand 运行 GitHub Actions 作业和开发会话。

OwnSand 不提供计算机。您需要先添加至少一台 Linux、macOS 或 Windows 设备，才能创建沙箱。

## OwnSand 的工作原理

- **组织**包含设备、沙箱、成员和 API 密钥。不同组织之间不共享任何资源或数据。
- **设备**是运行 OwnSand 设备代理程序的计算机。每台设备归属于一个组织。
- **控制平面**是由 Delino 托管的服务。它为每个沙箱选择设备并检查访问权限，但不运行沙箱。
- **基础镜像**是新沙箱启动时使用的磁盘。您需要自行安装或构建基础镜像，镜像会保留在设备上。
- **沙箱**是在一台设备上运行的虚拟机。从创建到终止，沙箱始终位于同一台设备上。
- **快照**用于保存沙箱的磁盘。**模板**为快照指定名称，方便您基于该快照创建沙箱。

您可以通过[控制台](https://console.delino.io/products/ownsand)、`delino` 命令行工具或 Go SDK 使用 OwnSand。控制台不支持在沙箱中运行命令或查看沙箱中的文件。请使用命令行工具或 SDK 执行这些操作。

## 沙箱的生命周期

您可以在创建沙箱时设置其时限。**空闲 TTL** 规定沙箱连续多长时间无人使用后终止。**最大 TTL** 规定沙箱在某个固定时间终止，最迟为创建后 7 天。达到任一时限时，OwnSand 都会删除沙箱及其磁盘。最大 TTL 为可选项。如果未设置最大 TTL，沙箱可以一直运行，直到您将其删除或空闲 TTL 到期。

## 支持的设备

| 设备    | 沙箱           | 要求                                                                  |
| ------- | -------------- | --------------------------------------------------------------------- |
| Linux   | Linux          | `amd64` 或 `arm64` 架构，可访问 `/dev/kvm`                            |
| macOS   | Linux、macOS   | 搭载 Apple 芯片，运行 macOS 15 或更高版本                             |
| Windows | Linux、Windows | Windows Server 或 Windows 11 专业版、企业版或教育版，且已启用 Hyper-V |

- 沙箱的处理器架构与其所在设备相同。OwnSand 不模拟其他架构。
- 一台 Mac 最多可同时运行两个 macOS 沙箱。
- Windows 沙箱需要 x64 设备。在此版本中，Windows 沙箱无法访问网络。

## 此版本的限制

- Delino 仅提供 Linux 基础镜像。您需要自行构建 macOS 和 Windows 基础镜像。
- 沙箱不接受来自网络的连接。您只能通过命令和文件使用沙箱。
- 命令不会收到标准输入，因此交互式程序无法正常工作。
- 停止或重启设备代理程序会终止运行中的沙箱，默认情况下还会终止[已暂停的沙箱](/zh-Hans/guide/ownsand/sandboxes#pause)。
- 沙箱不会迁移到其他设备。
- TypeScript SDK 尚未发布。

## 设置 OwnSand

- [快速入门](/zh-Hans/guide/ownsand/quickstart)：从空白账户开始，逐步在 Linux 设备上的沙箱中运行命令。
- [Linux 设备](/zh-Hans/guide/ownsand/linux-devices)、[macOS 设备](/zh-Hans/guide/ownsand/macos-devices) 和 [Windows 设备](/zh-Hans/guide/ownsand/windows-devices)：设备要求和安装步骤。
- [基础镜像](/zh-Hans/guide/ownsand/base-images)：各镜像包含的内容，以及如何构建或替换镜像。
- [更大的 Linux 镜像](/zh-Hans/guide/ownsand/larger-linux-image)：使用带有软件包管理器的 Linux 发行版。
- [管理设备](/zh-Hans/guide/ownsand/manage-devices)：限制、排空、更新和移除设备。

## 使用沙箱

- [沙箱](/zh-Hans/guide/ownsand/sandboxes)：创建选项、状态、时限、暂停和恢复。
- [命令和文件](/zh-Hans/guide/ownsand/commands-and-files)：运行命令和复制文件。
- [快照和模板](/zh-Hans/guide/ownsand/snapshots-and-templates)：保存已配置好的沙箱，并以此为基础启动新沙箱。
- [网络](/zh-Hans/guide/ownsand/networking)：网络模式、连接和防火墙规则。

## 管理和参考

- [组织与访问权限](/zh-Hans/guide/ownsand/organizations)：成员、角色和 API 密钥。
- [命令行工具](/zh-Hans/guide/ownsand/cli)、[设备代理程序](/zh-Hans/guide/ownsand/agent) 和 [Go SDK](/zh-Hans/guide/ownsand/go-sdk)。
- [安全与数据](/zh-Hans/guide/ownsand/security)：各类数据的存储位置，以及如何更换凭据。
- [故障排除](/zh-Hans/guide/ownsand/troubleshooting)：提示消息、原因和解决方法。

[账户与结算](/zh-Hans/guide/accounts-billing)列出了 OwnSand 的价格。
