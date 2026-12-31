# 更大的 Linux 镜像

小型 Linux 基础镜像没有包管理器和共享库。本页介绍如何使用 Linux 发行版构建根文件系统，安装您选择的软件包，然后将其安装到设备上。[SandRun](/zh-Hans/guide/sandrun) 需要这样的镜像。

您只需制作 `rootfs.ext4` 文件。内核仍使用设备上已有的 `vmlinux`。

## 镜像要求

- 在一个文件中包含一个 ext4 文件系统，不使用分区表。
- 使用 OwnSand 客户机辅助程序作为 `/sbin/init`。OwnSand 通过它运行命令和复制文件。它是一个静态链接的 Linux 可执行文件，因此可在各个发行版中运行。
- 架构与设备相同：`amd64` 或 `arm64`。
- `/etc/resolv.conf` 必须是普通文件，而不是符号链接。客户机辅助程序在每次启动时都会将名称服务器地址写入该文件。
- `/etc/hosts` 中包含 `localhost` 条目。

本页的示例满足上述所有要求，并且不需要您计算机的 root 权限。

## 开始之前

您需要 Git、Docker 和 Go 1.26.1 或更高版本。如果设备上还没有 Linux 镜像，请先[下载或构建一个镜像](/zh-Hans/guide/ownsand/base-images#linux-image)。您需要其中的 `vmlinux`。

以下命令使用 `amd64`。如果设备的架构是 `arm64`，请将每条命令中的 `amd64` 替换为 `arm64`。

## 1. 构建客户机辅助程序 {#build-the-guest-helper}

使用与设备上运行的代理程序版本相对应的源代码。运行 `ownsand-agent version` 可查看该版本。

```sh
git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
mkdir ownsand-rootfs
cd ownsand-source
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ../ownsand-rootfs/ownsand-guest ./cmds/ownsand-guest
cp cmds/ownsand-guest/LICENSE ../ownsand-rootfs/LICENSE
cd ../ownsand-rootfs
```

`CGO_ENABLED=0` 使生成的可执行文件采用静态链接。客户机辅助程序采用 Functional Source License，其许可证文件必须保留在镜像中。

## 2. 编写 Dockerfile {#write-the-dockerfile}

将以下内容保存为 `ownsand-rootfs` 目录中的 `Dockerfile` 文件。根据工作需要修改软件包列表。

```dockerfile
FROM debian:trixie AS rootfs
RUN apt-get update \
  && apt-get install -y --no-install-recommends \
    bash build-essential ca-certificates curl git jq openssh-client \
    python3 tar unzip wget xz-utils zstd \
  && rm -rf /var/lib/apt/lists/*
COPY ownsand-guest /usr/sbin/ownsand-guest
COPY LICENSE /usr/share/licenses/ownsand-guest/LICENSE
RUN ln -sf ownsand-guest /usr/sbin/init && mkdir -p /var/lib/ownsand-guest

FROM debian:trixie AS image
ARG IMAGE_SIZE=4G
RUN apt-get update && apt-get install -y --no-install-recommends e2fsprogs
COPY --from=rootfs / /rootfs
RUN printf '127.0.0.1 localhost sandbox\n::1 localhost\n' > /rootfs/etc/hosts \
  && rm -f /rootfs/etc/resolv.conf && : > /rootfs/etc/resolv.conf \
  && truncate -s "$IMAGE_SIZE" /rootfs.ext4 \
  && mkfs.ext4 -q -F -L ownsand-root -d /rootfs /rootfs.ext4

FROM scratch
COPY --from=image /rootfs.ext4 /
```

第一阶段准备镜像的内容。第二阶段将这些内容写入 ext4 文件系统。最后一个阶段仅包含构建结果。

要使用其他发行版，请修改第一阶段。在 Debian、Ubuntu 和 Fedora 中，`/sbin` 是指向 `/usr/sbin` 的链接，因此 `/usr/sbin/init` 也就是 `/sbin/init`。如果所用发行版的 `/sbin` 是独立目录，请改为创建 `/sbin/init` 链接。

## 3. 构建镜像 {#build-the-image}

```sh
docker build --platform linux/amd64 --output type=local,dest=out .
```

构建结果为 `out/rootfs.ext4`。如果 `mkfs.ext4` 报告 `Could not allocate block`，说明空间不足以容纳所有内容。请设置更大的镜像大小：

```sh
docker build --platform linux/amd64 --build-arg IMAGE_SIZE=8G --output type=local,dest=out .
```

`IMAGE_SIZE` 也是使用此镜像的沙箱的最小磁盘容量，因此请设得小一些。每个沙箱中的文件系统都会扩展到您请求的磁盘大小。

## 4. 将镜像安装到设备上 {#install-the-image}

将 `out/rootfs.ext4` 复制到设备上并安装。macOS 和 Windows 的路径见[基础镜像](/zh-Hans/guide/ownsand/base-images#linux-image)。

在 Linux 设备上：

```sh
sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
sudo install -m 0600 rootfs.ext4 /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

无需重启代理程序。新建的沙箱会使用新镜像。

## 5. 测试镜像 {#test-the-image}

创建一个磁盘容量不小于镜像大小的沙箱。`--disk` 的值以 GiB 为单位。

```sh
delino ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 2h
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'head -2 /etc/os-release; df -h /; git --version'
```

输出会显示发行版名称、大小约为 10 GiB 的根文件系统以及 Git 版本。要检查网络和包管理器，请运行：

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y --no-install-recommends file'
```

如果沙箱最终处于 `failed` 状态，请参阅[故障排除](/zh-Hans/guide/ownsand/troubleshooting#create-failed)。

## 与常规安装的系统的区别

- `systemd` 不会运行。`systemctl` 等命令会失败，软件包也不会启动其服务。请使用服务自身的命令启动服务。
- `HOME` 为 `/root`。0.4.3 或更早版本代理的访客辅助程序会将其设为 `/`。使用这类辅助程序时，如果程序需要 root 用户的主目录，请使用 `--env HOME=/root`。
- 命令以 `root` 身份运行。要以其他用户身份运行程序，请在 Dockerfile 中创建该用户，并使用 `runuser` 等命令。
- 内核与之前相同，不包含任何内核模块。Docker、FUSE 文件系统以及需要内核模块的 VPN 程序均无法使用。
- `/tmp` 位于内存中，最多可占用沙箱内存的一半。对于较大的临时文件，请将 `TMPDIR` 设置为磁盘上的目录，例如 `/var/tmp`。

## 后续添加工具

有两种方法可以添加工具：

- **修改 Dockerfile**，然后安装新镜像。对于所有沙箱都需要的工具，请使用此方法。您可以重复执行构建。
- **制作模板。** 创建沙箱，使用 `delino ownsand sandbox exec` 安装工具，创建快照，然后制作[模板](/zh-Hans/guide/ownsand/snapshots-and-templates)。此方法无需访问设备。

## 后续步骤

- [快照和模板](/zh-Hans/guide/ownsand/snapshots-and-templates)：启动已预装所需工具的沙箱。
- [SandRun](/zh-Hans/guide/sandrun)：将镜像或模板用于 GitHub Actions 作业和开发会话。
