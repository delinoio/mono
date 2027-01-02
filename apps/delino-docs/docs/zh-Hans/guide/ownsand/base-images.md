# 基础镜像

基础镜像是新沙箱启动时使用的磁盘。每台设备最多可拥有 Linux、macOS 和 Windows 基础镜像各一个。Delino 提供经过签名的 Linux 镜像，可通过 `ownsand-agent image install` 下载。macOS 和 Windows 镜像由您构建。镜像保留在设备上，OwnSand 也不会将基础镜像从一台设备复制到另一台设备。

## 可用镜像

| 镜像    | 设备                  | 来源                                                                                     | 沙箱磁盘最小容量 |
| ------- | --------------------- | ---------------------------------------------------------------------------------------- | ---------------- |
| Linux   | Linux、macOS、Windows | 使用 `ownsand-agent image install`、源代码仓库中的构建脚本，或使用自己的磁盘镜像         | 镜像大小         |
| macOS   | macOS                 | [`ownsand-agent image build`](/zh-Hans/guide/ownsand/macos-devices#macos-base-image)     | 默认 64 GiB      |
| Windows | Windows (x64)         | [`ownsand-agent image build`](/zh-Hans/guide/ownsand/windows-devices#windows-base-image) | 默认 32 GiB      |

创建沙箱时，OwnSand 会将镜像复制到一个大小符合您请求的磁盘上，沙箱中的文件系统会扩展到该大小。沙箱磁盘不能小于镜像。

## Linux 镜像 {#linux-image}

Linux 镜像包含两个文件：

- `vmlinux` 是适用于设备处理器的未压缩 Linux 内核。
- `rootfs.ext4` 是一个磁盘镜像，包含一个 ext4 文件系统，没有分区表。其中的 `/sbin/init` 是 OwnSand 客户机辅助程序。

代理程序从以下目录读取这两个文件。如需使用其他路径，请设置变量 `OWNSAND_AGENT_LINUX_KERNEL` 和 `OWNSAND_AGENT_LINUX_ROOTFS`。

| 设备    | 目录                                                       |
| ------- | ---------------------------------------------------------- |
| Linux   | `/var/lib/ownsand-agent/images/linux/`                     |
| macOS   | `/Library/Application Support/ownsand-agent/images/linux/` |
| Windows | `C:\ProgramData\ownsand-agent\images\linux\`               |

### 下载镜像 {#download-the-linux-image}

在设备上运行以下命令。在 Windows 上，请在以管理员身份打开的 PowerShell 中运行 `.\ownsand-agent.exe image install`。

```sh
sudo ownsand-agent image install
```

代理程序会下载适合该设备处理器的镜像并进行验证，然后输出 `Linux base image ready`。如果设备上已有 Linux 镜像，`ownsand-agent image install` 会保留现有镜像，而不会就地升级。要更新旧镜像（例如，为 Firecracker 仅包含磁盘的快照获取客户机文件系统冻结支持），请先替换或删除旧文件。

该镜像是一个 Debian 系统，包含 Bash、`apt-get`、Git、`curl` 和 TLS 证书。使用该镜像创建的沙箱至少需要 1 GiB 磁盘。

### 构建小型镜像

脚本 `build-image.sh` 使用 Docker 构建这两个文件。它可以在 Linux、macOS 和 WSL 中运行。

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh <amd64|arm64> <output-directory> [size-in-MiB]
```

- 根文件系统的默认大小为 256 MiB。可通过第三个参数更改大小。
- 使用设备的处理器架构。也可以为另一种架构构建镜像，但 Docker 需要进行模拟，构建速度会更慢。
- 内核源代码保留在 `~/.cache/ownsand-kernel` 中，后续构建时会重复使用。如需使用其他目录，请设置 `OWNSAND_KERNEL_CACHE`。

小型镜像仅包含 BusyBox，不包含 Bash、包管理器、共享库或 TLS 证书。依赖共享库的程序无法在其中启动。对于大多数任务，请使用[更大的 Linux 镜像](/zh-Hans/guide/ownsand/larger-linux-image)。

### Linux 沙箱的运行环境

以下说明适用于所有 Linux 镜像：

- 命令以 `root` 身份运行。客户机辅助程序充当 init 进程，因此 `systemd` 及其服务不会运行。请自行使用命令启动所需的服务。
- 主机名为 `sandbox`。
- `/tmp`、`/run` 和 `/dev/shm` 位于内存中。其中的文件会占用沙箱内存，磁盘快照不包含这些文件。
- 内核版本为 6.18。镜像不包含可加载的内核模块，因此 Docker 和其他容器引擎无法在沙箱中运行。

## 替换镜像 {#replace-an-image}

新镜像仅用于新建的沙箱。现有沙箱、快照和模板会保留各自的磁盘。

要替换 Linux 设备上的 Linux 镜像，请将新文件复制到旧文件所在的目录，然后重命名新文件。这样，即使有沙箱在同一时刻启动，也不会读取到不完整的文件。

```sh
sudo install -m 0600 "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

要替换 macOS 或 Windows 镜像，请重新运行 `ownsand-agent image build`。代理程序会保留旧镜像，直到新镜像已启动过一次且构建完成。如果构建失败，代理程序会继续使用旧镜像。

首次添加某一类型的镜像后，代理程序会自动向 OwnSand 上报该镜像，无需重启。在 OwnSand 收到上报信息之前，创建沙箱会失败，并提示 `the device has not built the base image`。

## 在多台设备上使用同一镜像

OwnSand 会选择拥有所请求基础镜像的设备，但不会比较镜像的内容。如果各台设备上的 Linux 镜像不同，沙箱可能使用其中任一镜像启动。

- 将相同的 `vmlinux` 和 `rootfs.ext4` 复制到所有架构相同的设备上。
- 或者，使用一个已配置好的沙箱创建[模板](/zh-Hans/guide/ownsand/snapshots-and-templates)，然后导出其快照。操作系统和架构相同的其他设备会在需要时下载该快照。

## 后续步骤

- [更大的 Linux 镜像](/zh-Hans/guide/ownsand/larger-linux-image)：基于 Linux 发行版构建镜像。
- [快照和模板](/zh-Hans/guide/ownsand/snapshots-and-templates)：在沙箱中安装工具并保存安装结果。
