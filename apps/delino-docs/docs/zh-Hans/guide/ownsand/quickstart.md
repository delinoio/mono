# 快速入门

本指南介绍如何添加一台 Linux 设备、在上面创建沙箱并运行命令。如果使用其他操作系统，请先完成本指南中的第 1 步和第 2 步，然后参阅 [macOS 设备](/zh-Hans/guide/ownsand/macos-devices)或 [Windows 设备](/zh-Hans/guide/ownsand/windows-devices)页面。

## 准备工作

您需要：

- 一台配备 `amd64` 或 `arm64` 处理器、安装了 `systemd`、拥有 root 访问权限且支持硬件虚拟化的 Linux 机器。云虚拟机只有在支持嵌套虚拟化时才能使用。
- Git、Docker 和 Go 1.26.1 或更高版本，用于构建基础镜像。您可以在另一台计算机上构建镜像，然后将其复制过来。如果您[下载 Delino 提供的镜像](/zh-Hans/guide/ownsand/base-images#download-the-linux-image)，则不需要这些工具。
- 一个 Delino 账号。首次登录时即可创建。

确认机器可以访问 KVM：

```sh
test -r /dev/kvm && test -w /dev/kvm && echo "KVM is available"
```

以 root 身份运行此检查。如果没有任何输出，请在机器的固件或虚拟机监控程序的设置中启用虚拟化。

## 1. 选择组织 {#create-an-organization}

1. 请登录 [Delino Console](https://console.delino.io)。系统会自动创建您的个人组织。
2. 如需团队组织，请选择**创建组织**，输入名称和网址。您将成为所有者。
3. 在您的组织中打开 **OwnSand**。
4. 打开**设置**，复制**组织 ID**。稍后会用到它。

## 2. 关联结算账户 {#link-billing}

新组织在关联结算账户之前处于受限状态。在受限状态下，您无法添加设备或创建沙箱。

1. 准备一个订阅有效且有可用额度的[结算账户](/zh-Hans/guide/accounts-billing)。
2. 在 Delino Accounts 的结算账户中打开**组织**，输入组织短标识符（slug），然后选择**关联服务**。

控制台顶部的受限提示将消失。

## 3. 安装设备代理程序 {#install-the-agent}

在 Linux 机器上执行以下步骤。您也可以在控制台的**设备**页面选择**添加设备**，查看下载链接以及安装和注册代理程序的命令。

1. 安装 `ip` 和 `nft`。大多数发行版分别通过 `iproute2`（或 `iproute`）和 `nftables` 软件包提供这两个工具。
2. 安装 [Firecracker](https://github.com/firecracker-microvm/firecracker/releases/tag/v1.17.0) `v1.17.0`。如果使用 `arm64` 机器，请将 `x86_64` 替换为 `aarch64`。

   ```sh
   curl -fLO https://github.com/firecracker-microvm/firecracker/releases/download/v1.17.0/firecracker-v1.17.0-x86_64.tgz
   tar -xzf firecracker-v1.17.0-x86_64.tgz
   sudo install -m 0755 release-v1.17.0-x86_64/firecracker-v1.17.0-x86_64 /usr/local/bin/firecracker
   ```

3. 从最新的[设备代理程序发布版本](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)下载 `ownsand-agent-linux-amd64` 或 `ownsand-agent-linux-arm64`，以及 `SHA256SUMS`。
4. 校验文件并安装：

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

   第一条命令会输出 `ownsand-agent-linux-amd64: OK`。

## 4. 构建基础镜像 {#build-the-base-image}

Delino 还提供经过签名的 Linux 镜像，其中包含 Debian、`apt-get`、Git 和 `curl`。如果使用该镜像，请跳过本步骤。在第 5 步中，运行 `sudo ownsand-agent image install`，代替创建镜像目录和复制文件的两条命令。

构建时会下载并编译 Linux 内核，因此在配置较低的机器上可能需要很长时间。

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

如果使用 `arm64` 设备，请将第一个参数设为 `arm64`。输出的最后一行以 `wrote` 开头，并列出 `vmlinux`、`vmlinux.config` 和 `rootfs.ext4`。

此镜像体积较小，包含一个 shell 和 BusyBox 的基本命令，但没有软件包管理器。对本指南来说已经够用。实际工作时，请制作[更大的 Linux 镜像](/zh-Hans/guide/ownsand/larger-linux-image)。

## 5. 注册设备 {#enroll-the-device}

1. 在设备上打开终端。您也可以使用 SSH。
2. 开始注册，并保持终端打开：

   ```sh
   sudo ownsand-agent enroll
   ```

3. 在 10 分钟内用手机或计算机打开链接。登录后，选择组织并核对设备名称。输入终端中显示的代码，批准设备注册。请仅批准您自己发起的请求。命令会输出 `Enrolled device <device-id> in organization <organization-id>`。
4. 安装基础镜像和服务：

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

5. 检查设备：

   ```sh
   sudo ownsand-agent status
   ```

   连接状态为 `connected`，`base images` 列出 `linux`，每项检查的结果均为 `passed`。如果有检查未通过，请参阅[故障排除](/zh-Hans/guide/ownsand/troubleshooting#device-checks)。

## 6. 设置设备限额 {#set-the-limits}

设备列表中，新设备的状态显示为**需要设置限额**。此时设备还不能运行沙箱。

1. 在控制台中，打开**设备**，选择该设备。
2. 在**限额**中，输入所有沙箱合计可使用的 vCPU 数量、内存容量（以 MiB 为单位）和磁盘容量（以 GiB 为单位）。请为设备的操作系统预留一些资源。
3. 选择**保存限额**。

## 7. 在沙箱中运行命令 {#run-a-command}

在您自己的计算机上执行以下步骤。这些命令使用 `bash`。

1. 下载适用于您的系统的 [Delino CLI](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)，将其命名为 `delino` 并放入 `PATH` 中的目录。具体步骤请参阅[命令行工具](/zh-Hans/guide/ownsand/cli#install)页面。
2. 在控制台中，打开 **API 密钥**，选择**创建 API 密钥**，输入名称，然后选择**创建密钥**。复制密钥。控制台只会显示一次密钥。
3. 为 CLI 设置密钥和组织 ID：

   ```bash
   read -rs -p 'API key: ' OWNSAND_API_KEY
   export OWNSAND_API_KEY
   export OWNSAND_ORG=<organization-id>
   ```

4. 创建沙箱。内存以 MiB 为单位，磁盘容量以 GiB 为单位。

   ```sh
   delino ownsand sandbox create --image linux --vcpu 1 --memory 512 --disk 2 --idle-ttl 30m --max-ttl 2h
   ```

   命令会等待沙箱就绪。输出中有一行包含 `sandbox_id`，还有一行是 `state: SANDBOX_STATE_RUNNING`。

5. 运行命令：

   ```sh
   delino ownsand sandbox exec <sandbox-id> -- uname -a
   ```

6. 将文件复制到沙箱中，然后读回文件内容：

   ```sh
   echo 'hello from my computer' | delino ownsand file write <sandbox-id> /root/hello.txt
   delino ownsand file read <sandbox-id> /root/hello.txt
   ```

7. 删除沙箱：

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

   此时状态为 `SANDBOX_STATE_DELETED`。

## 后续步骤

- [更大的 Linux 镜像](/zh-Hans/guide/ownsand/larger-linux-image)：创建包含软件包管理器和您所需工具的沙箱。
- [沙箱](/zh-Hans/guide/ownsand/sandboxes)：了解所有创建选项和时间限制。
- [组织与访问权限](/zh-Hans/guide/ownsand/organizations)：邀请团队成员。
