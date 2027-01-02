# macOS 设备

Mac 使用 Apple 的 Virtualization 框架运行 Linux 沙箱和 macOS 沙箱。

## 要求

| 项目     | 要求                                                                                 |
| -------- | ------------------------------------------------------------------------------------ |
| Mac      | 搭载 Apple 芯片。不提供适用于 Intel Mac 的代理程序                                   |
| 主机系统 | macOS 15 或更高版本                                                                  |
| 权限     | 管理员账户。服务以 root 身份运行                                                     |
| 磁盘     | 有足够的空间存放基础镜像和所有沙箱的磁盘                                             |
| 网络     | 允许向[防火墙表](/zh-Hans/guide/ownsand/networking#firewall)中列出的主机发起出站连接 |

您不需要 Firecracker 或其他虚拟机监控程序。

## 安装代理程序

您可以从最新的[设备代理程序发行版](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)安装已签名的 macOS 安装包（`ownsand-agent-darwin-arm64.pkg`）或独立可执行文件（`ownsand-agent-darwin-arm64`）。

### 使用 macOS 安装包安装

1. 按照快速入门指南的[第 1 步](/zh-Hans/guide/ownsand/quickstart#create-an-organization)和[第 2 步](/zh-Hans/guide/ownsand/quickstart#link-billing)选择您的组织并关联结算账户。
2. 下载 `ownsand-agent-darwin-arm64.pkg`，并在登录管理员账户的情况下于启动卷上打开该安装包。安装程序会将代理程序安装到 `/Library/PrivilegedHelperTools/io.delino.ownsand-agent`，并配置 `launchd` 服务（`/Library/LaunchDaemons/io.delino.ownsand-agent.plist`）。安装包不会将 `ownsand-agent` 添加到 `PATH`，也不会注册 Mac；使用相同或更新版本重新安装或修复时，现有的注册信息、沙箱、镜像和快照均会保留。
3. 运行 `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent enroll` 注册 Mac。
4. 按照下文步骤安装至少一个基础镜像。由于安装包不会将 `ownsand-agent` 添加到 `PATH`，运行下文中的 `image install`、`version`、`image build` 和 `status` 命令时，请使用 `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` 代替 `ownsand-agent`。
5. 使用 `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status` 检查设备状态，然后在控制台中打开**设备**，选择这台 Mac 并设置其资源限制。

如需稍后卸载安装包方式安装的代理程序，请以管理员身份运行 `/Library/PrivilegedHelperTools/io.delino.ownsand-uninstall`（`sudo /Library/PrivilegedHelperTools/io.delino.ownsand-uninstall`）。

### 安装独立可执行文件

1. 按照快速入门指南的[第 1 步](/zh-Hans/guide/ownsand/quickstart#create-an-organization)和[第 2 步](/zh-Hans/guide/ownsand/quickstart#link-billing)选择您的组织并关联结算账户。
2. 从最新的[设备代理程序发行版](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)下载 `ownsand-agent-darwin-arm64` 和 `SHA256SUMS`。
3. 校验文件并安装：

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   第一条命令会输出 `ownsand-agent-darwin-arm64: OK`。该文件带有 Developer ID 签名，且已通过公证。请勿重新签名，因为该签名包含启动虚拟机所需的权限。

4. 运行以下命令并保持终端打开。在 10 分钟内用手机或计算机打开链接。登录后，选择组织，核对 Mac 名称，然后输入终端中显示的代码以批准注册：

   ```sh
   sudo ownsand-agent enroll
   ```

5. 按照后续章节的说明安装至少一个基础镜像。
6. 安装并启动服务：

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. 使用 `sudo ownsand-agent status` 检查设备状态。连接状态应为 `connected`。
8. 在控制台中打开**设备**，选择这台 Mac 并设置其资源限制。

## 添加 Linux 基础镜像

如需使用 [Delino 提供的镜像](/zh-Hans/guide/ownsand/base-images#download-the-linux-image)，请运行 `sudo ownsand-agent image install`（使用 macOS 安装包安装时，请运行 `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent image install`），然后跳过以下两个步骤。如果您想自行构建小型镜像，请按以下步骤操作：

1. 在这台 Mac 或另一台计算机上构建 `arm64` 镜像。构建需要 Git、Go 1.26.1 或更高版本以及 Docker。

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. 将镜像复制到状态目录中：

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

如需使用完整的 Linux 发行版，请制作[更大的 Linux 镜像](/zh-Hans/guide/ownsand/larger-linux-image)。

## 添加 macOS 基础镜像 {#macos-base-image}

代理程序会将 macOS 安装到新的磁盘镜像中。除非您提供恢复镜像，否则代理程序会从 Apple 下载这台 Mac 支持的最新 macOS 版本。您的组织有责任遵守 macOS 的许可条款。

如果您是通过 macOS 安装包安装的，请在以下 `version` 和 `image build` 命令中使用 `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` 代替 `ownsand-agent`。

1. 使用与您的代理程序版本对应的源代码构建客户机辅助程序。代理程序会将其安装到镜像中。此步骤需要 Git 和 Go 1.26.1 或更高版本。

   ```sh
   git clone --depth 1 --branch "ownsand-agent@$(ownsand-agent version)" https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   go build -o ../ownsand-guest ./cmds/ownsand-guest
   cd ..
   ```

2. 构建镜像：

   ```sh
   sudo ownsand-agent image build --guest-binary ./ownsand-guest
   ```

构建过程中会逐行以 JSON 格式输出进度。构建完成后，会输出 `Built the macOS base image`。正在运行的代理程序会向 OwnSand 报告新镜像。您无需重启代理程序。

| 选项             | 默认值                                                         | 含义                                  |
| ---------------- | -------------------------------------------------------------- | ------------------------------------- |
| `--os`           | 在 Mac 上为 `macos`                                            | 客户机操作系统                        |
| `--ipsw`         | 从 Apple 下载最新的受支持版本                                  | 恢复镜像文件                          |
| `--guest-binary` | 先在代理程序所在目录中查找 `ownsand-guest`，再在 `PATH` 中查找 | 适用于 `arm64` macOS 的客户机辅助程序 |
| `--disk-gib`     | `64`                                                           | 镜像的磁盘大小                        |
| `--cpus`         | `4`                                                            | 用于构建镜像的虚拟机的 vCPU 数量      |
| `--memory-mib`   | `8192`，但不超过主机内存的一半                                 | 用于构建镜像的虚拟机的内存大小        |

macOS 沙箱的磁盘大小不得小于镜像的磁盘大小。使用默认值时，请在创建 macOS 沙箱时分配至少 64 GiB 的磁盘空间。恢复镜像也可能对 vCPU 数量和内存大小有最低要求。

macOS 沙箱以 root 身份运行命令，没有可供登录的用户账户。构建过程中会关闭睡眠、Spotlight 索引和 macOS 更新自动检查功能。您无法在客户机中更新 macOS。如需使用新版本，请重新构建镜像。

## 服务 {#service}

| 任务             | 命令                                                                                                                          |
| ---------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| 启动             | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist`                                        |
| 停止             | `sudo launchctl bootout system/io.delino.ownsand-agent`                                                                       |
| 重启             | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                                                                  |
| 查看日志         | `sudo tail -f /Library/Logs/ownsand-agent.log`                                                                                |
| 查看代理程序状态 | `sudo ownsand-agent status`（使用 macOS 安装包安装时为 `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status`） |

服务会在 Mac 启动时、用户登录前启动。请将 Mac 设置为不进入睡眠状态。处于睡眠状态的 Mac 会离线。

**警告：** 默认情况下，停止或重启服务会终止这台 Mac 上的所有沙箱，包括[已暂停的沙箱](/zh-Hans/guide/ownsand/sandboxes#pause)。在进行计划内维护之前，请先[排空设备](/zh-Hans/guide/ownsand/manage-devices#drain)。

## 限制

- 一台 Mac 上同时最多可以有两个 macOS 沙箱。已暂停的沙箱计入此限制，Linux 沙箱不计入。
- 代理程序使用自带的网络程序将沙箱连接到网络，不会在 Mac 上创建网络接口或防火墙规则。
- macOS 快照只能在支持该快照硬件型号的 Mac 上运行。

## 后续步骤

- [管理设备](/zh-Hans/guide/ownsand/manage-devices)：设置资源限制、更新和移除设备。
- [快照和模板](/zh-Hans/guide/ownsand/snapshots-and-templates)：保留已准备好的 macOS 磁盘。
