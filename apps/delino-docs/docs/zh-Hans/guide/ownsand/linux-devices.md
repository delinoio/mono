# Linux 设备

Linux 设备通过 KVM 将每个沙箱作为 Firecracker 微型虚拟机运行。本页列出了设备要求，并说明代理程序会对设备做出哪些更改。安装步骤请参阅[快速入门](/zh-Hans/guide/ownsand/quickstart#install-the-agent)。

## 要求

| 项目        | 要求                                                                            |
| ----------- | ------------------------------------------------------------------------------- |
| 处理器      | 支持硬件虚拟化的 `amd64` 或 `arm64` 处理器                                      |
| KVM         | 对 `/dev/kvm` 具有读写权限                                                      |
| Firecracker | `v1.17.0`，位于服务的 `PATH` 中。必须是静态链接的可执行文件，例如官方发布的文件 |
| 网络工具    | 对于允许出站网络访问的沙箱，需要 `ip` 和 `nft`                                  |
| 权限        | 服务以 root 身份运行。仅授予用户 Linux 权能是不够的                             |
| 用户 ID     | `2000000000` 至 `2000016383` 范围内的用户 ID 和组 ID 均未被占用，且仅供沙箱使用 |
| 状态目录    | 文件系统允许执行程序、创建硬链接和设备文件                                      |
| 服务管理器  | 使用随附的服务定义需要 `systemd`                                                |
| 磁盘        | 有足够的空间同时存放基础镜像和所有沙箱的完整磁盘                                |

使用其他版本的 Firecracker 时，代理程序也能启动，但其状态信息会提示您，代理程序使用 `v1.17.0` 进行过测试。

每个沙箱的磁盘都是基础镜像的副本。支持文件写时复制的文件系统（例如启用了 reflink 的 XFS 或 Btrfs）可以快速创建副本。在其他文件系统上，代理程序会复制数据。在这些文件系统上，恢复包含[内存状态](/zh-Hans/guide/ownsand/snapshots-and-templates#contents)的快照还需要足够的可用空间来存放内存副本。

## 安装前的准备工作

在按照快速入门操作之前，请确保：

1. 设备可以连接到[防火墙表](/zh-Hans/guide/ownsand/networking#firewall)中列出的主机。无需开放任何入站端口。
2. 设备上的所有网络接口均未使用 `172.30.0.0/16` 范围内的地址。代理程序为连接沙箱的链路预留了此地址范围。如果其中有地址已被占用，允许出站访问的沙箱将无法启动。无网络连接的沙箱不受影响。
3. 设备的时钟准确无误。如果设备与调用方的时钟相差数分钟，OwnSand 会拒绝执行命令。

## Firecracker 隔离环境 {#jail}

代理程序在各自独立的隔离环境中运行每个沙箱的 Firecracker 进程：

- 每个进程使用从预留 ID 中分配的独立用户和组运行，而不是以 root 身份运行。
- `chroot` 将进程限制在仅包含其所属沙箱文件的专用目录中。
- 如果沙箱的网络模式为 `none`，该进程也没有网络连接。

代理程序会自行设置隔离环境，因此您无需使用 Firecracker 的 `jailer` 程序。如果代理程序无法设置隔离环境，沙箱就不会启动。

代理程序从 0.4.0 版开始使用隔离环境。如果您曾将服务改为以具有 Linux 权能的其他用户身份运行，请在更新前改回以 root 身份运行。

## 服务 {#service}

`sudo ownsand-agent service install` 会写入 `/etc/systemd/system/ownsand-agent.service`。服务定义使用您启动的可执行文件的路径，因此请先将代理程序安装到最终位置。如需查看服务定义而不做任何更改，请运行 `ownsand-agent service print`。

| 任务               | 命令                                        |
| ------------------ | ------------------------------------------- |
| 启动并设置开机自启 | `sudo systemctl enable --now ownsand-agent` |
| 停止               | `sudo systemctl stop ownsand-agent`         |
| 重启               | `sudo systemctl restart ownsand-agent`      |
| 查看日志           | `sudo journalctl -u ownsand-agent`          |
| 查看代理程序状态   | `sudo ownsand-agent status`                 |

除非设备尚未注册，否则 `systemd` 会在代理程序停止 5 秒后将其重启。

**警告：** 默认情况下，停止或重启服务会终止设备上的所有沙箱，包括[已暂停的沙箱](/zh-Hans/guide/ownsand/sandboxes#pause)。在进行计划内维护之前，请先[排空设备](/zh-Hans/guide/ownsand/manage-devices#drain)。

## 使用其他路径

代理程序从环境变量中读取设置。请在运行 `service install` 时设置这些变量，该命令会将它们复制到服务定义中。以下示例将代理程序的所有数据存放在另一块磁盘上。挂载该磁盘时，请勿使用 `noexec` 或 `nodev` 选项。

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

之后每次运行代理程序命令（例如 `status`）时，请使用相同的值。[代理程序参考](/zh-Hans/guide/ownsand/agent#environment-variables)列出了所有变量。例如，如果 Firecracker 可执行文件不在 `PATH` 中，您可以使用 `OWNSAND_AGENT_FIRECRACKER_BINARY` 指定其路径。

## 对设备网络的更改

对于允许出站访问的沙箱，代理程序会执行以下操作：

- 为每个沙箱创建一个网络设备，其名称以 `osb-` 开头。
- 如果 IPv4 转发处于关闭状态，则在允许出站访问的沙箱运行期间启用它，之后恢复原来的设置。在代理启用转发期间，它会阻止在设备的其他网络接口之间进行新的路由。如果设备必须路由流量（例如用于 VPN 或容器运行时），请在创建沙箱之前永久设置 `net.ipv4.ip_forward=1`。
- 管理一个名为 `inet ownsand` 的 `nftables` 表。该表允许沙箱访问互联网，同时阻止沙箱访问设备和专用网络。代理程序不会更改其他表。
- 将沙箱发出的 DNS 查询转发到设备的 `/etc/resolv.conf` 中列出的第一个域名服务器。

代理程序每 30 秒检查一次其管理的表是否存在。如果其他程序删除了该表，代理程序会重新创建它。如果您自己的防火墙规则会丢弃转发的流量，请允许来自 `osb-*` 设备的流量通过。

## 后续步骤

- [基础镜像](/zh-Hans/guide/ownsand/base-images)：Linux 沙箱启动所用的文件。
- [管理设备](/zh-Hans/guide/ownsand/manage-devices)：限制、更新和移除。
