# OwnSand

OwnSand 将您团队拥有的设备变成私有沙箱云。人员和程序可以在这些设备上创建、使用和删除隔离的沙箱。

## OwnSand 的工作原理

- **设备**是运行 OwnSand 设备代理的计算机。它属于一个组织。
- **沙箱**是一台设备上的虚拟机。在结束之前，它始终留在该设备上。
- 每个沙箱都有空闲时间限制和最长 7 天的最大生存时间。达到其中任何一个限制时，OwnSand 会删除该沙箱。
- **快照**保存沙箱的状态。**模板**为快照命名，以便您从中创建沙箱。

## 支持的设备

| 设备    | 沙箱           | 要求                                                                   |
| ------- | -------------- | ---------------------------------------------------------------------- |
| Linux   | Linux          | `amd64` 或 `arm64`，并可访问 `/dev/kvm`                                |
| macOS   | Linux、macOS   | Apple 芯片                                                             |
| Windows | Linux、Windows | 已启用 Hyper-V 的 Windows Server，或 Windows 11 专业版、企业版或教育版 |

- 沙箱的处理器架构与其设备相同。
- 一台 Mac 最多同时运行两个 macOS 沙箱。
- 在此版本中，Windows 沙箱无法访问网络。

## 设置组织

1. 登录 [OwnSand 控制台](https://ownsand.delino.io)并创建组织。
2. 准备一个具有有效订阅和额度的[账单账户](/zh-Hans/guide/accounts-billing)。
3. 在控制台中，打开**设置**，然后打开**计费与用量**。关联账单账户。只有组织所有者可以关联。

## 添加 Linux 设备

1. 安装 [Firecracker](https://github.com/firecracker-microvm/firecracker/releases) `v1.17.0`，并确保 `firecracker`、`ip` 和 `nft` 位于系统 `PATH` 中。
2. 下载适用于您的架构的[设备代理](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)并安装：

   ```sh
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

3. 构建 Linux 基础镜像。构建需要 Git、Go 和 Docker。对于 `arm64` 设备，请在构建命令中使用 `arm64`。

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
   ```

4. 在控制台中，打开**注册令牌**并选择**创建令牌**。一个令牌可添加一台设备，并在 24 小时内过期。
5. 注册设备。当命令等待输入时，粘贴令牌，然后按 Enter 键。

   ```sh
   sudo ownsand-agent enroll
   ```

6. 安装基础镜像并启动服务：

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

7. 在控制台中，打开**设备**，选择该设备并设置其限额。在管理员设置限额之前，新设备不会运行任何沙箱。

要检查设备，请运行 `sudo ownsand-agent status`。

第 3 步构建的 Linux 基础镜像仅包含一个 shell 和 BusyBox 的基本命令。它没有 Bash、软件包管理器或共享库。要运行其他软件，请将 `rootfs.ext4` 替换为某个 Linux 发行版的 ext4 镜像，并在其中将 `ownsand-guest` 辅助程序作为 `/sbin/init`。Delino 不提供此类镜像。

在 macOS 和 Windows 上，您还需要在设备上使用 `ownsand-agent image build` 构建 macOS 或 Windows 基础镜像。您的组织负责遵守这些操作系统的许可条款。

## 创建沙箱

您可以在控制台中创建沙箱。要使用 [OwnSand CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)，请先在控制台的 **API 密钥**中创建密钥。然后将密钥提供给 CLI：

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
```

创建沙箱。内存单位为 MiB，磁盘单位为 GiB。

```sh
ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 8h
```

使用输出中的沙箱 ID 复制文件、运行命令并删除沙箱：

```sh
ownsand file write <sandbox-id> /tmp/notes.txt --from notes.txt
ownsand sandbox exec <sandbox-id> -- cat /tmp/notes.txt
ownsand sandbox delete <sandbox-id>
```

默认情况下，沙箱可以连接互联网，但不能连接设备本身或其本地网络。要禁止所有网络访问，请添加 `--network none`。

## 后续步骤

- [账户与计费](/zh-Hans/guide/accounts-billing)列出了 OwnSand 的价格。
- [SandRun](/zh-Hans/guide/sandrun) 可在相同的设备上运行 CI 作业和编码智能体。
