# Linux 设备

Linux 设备通过 KVM 将每个沙箱作为 Firecracker 微虚拟机运行。本页介绍设备要求，并说明代理程序会对设备做哪些更改。安装步骤请参阅[快速入门](/zh-Hans/guide/ownsand/quickstart#install-the-agent)。

## 设备要求

| 项目        | 要求                                                                                     |
| ----------- | ---------------------------------------------------------------------------------------- |
| 处理器      | 支持硬件虚拟化的 `amd64` 或 `arm64`                                                      |
| KVM         | 对 `/dev/kvm` 具有读写权限                                                               |
| Firecracker | 版本为 `v1.17.0`，位于服务的 `PATH` 中。须为静态链接的可执行文件，发布包中的文件即是如此 |
| 网络工具    | 允许出站网络访问的沙箱需要 `ip` 和 `nft`                                                 |
| 权限        | 服务以 root 身份运行。仅拥有 Linux capability 的用户无法满足要求                         |
| 用户 ID     | 用户 ID 和组 ID `2000000000` 至 `2000016383` 未被占用，仅供沙箱使用                      |
| 状态目录    | 位于允许运行程序、创建硬链接和设备文件的文件系统上                                       |
| 服务管理器  | 使用随附的服务定义需要 `systemd`                                                         |
| 磁盘        | 有足够的空间同时容纳基础镜像和所有沙箱的完整磁盘                                         |

使用其他版本的 Firecracker 时，代理程序也能启动，但状态信息会提示代理程序是使用 `v1.17.0` 测试的。

每个沙箱的磁盘都是基础镜像的副本。支持文件写时复制的文件系统（例如支持 reflink 的 XFS 或 Btrfs）可以快速创建副本。在其他文件系统上，代理程序会复制实际数据。在这类文件系统上，恢复包含[内存状态](/zh-Hans/guide/ownsand/snapshots-and-templates#contents)的快照时，还需要可用空间来存放内存副本。

## 安装准备

按照快速入门中的步骤操作之前，请确保：

1. 设备可以向[防火墙表格](/zh-Hans/guide/ownsand/networking#firewall)中列出的主机发起连接。无需开放任何入站端口。
2. 设备上的所有网络接口都未使用 `172.30.0.0/16` 范围内的地址。代理程序会保留此地址范围，用于连接设备与沙箱。如果其中有地址已被占用，允许出站访问的沙箱将无法启动。未启用网络的沙箱不受影响。
3. 设备时钟准确。如果设备与调用方的时钟相差几分钟，OwnSand 会拒绝执行命令。

## Firecracker jail {#jail}

代理程序让每个沙箱的 Firecracker 进程在独立的 jail 中运行：

- 该进程使用保留 ID 范围内的单独用户和组运行，而不是 root。
- `chroot` 将该进程限制在一个私有目录中，其中只有该沙箱的文件。
- 对于网络模式为 `none` 的沙箱，该进程同样没有网络。

jail 由代理程序自行设置，因此您不需要 Firecracker 的 `jailer` 程序。如果代理程序无法设置 jail，沙箱不会启动。

代理程序 0.4.0 或更高版本使用 jail。如果您曾将服务改为以拥有 Linux capability 的其他用户身份运行，请在更新前改回 root。

## 服务 {#service}

`sudo ownsand-agent service install` 会写入 `/etc/systemd/system/ownsand-agent.service`。服务定义使用您启动的可执行文件的路径，因此请先将代理程序安装到最终位置。如需查看服务定义而不做任何更改，请运行 `ownsand-agent service print`。

| 任务               | 命令                                        |
| ------------------ | ------------------------------------------- |
| 启动并设置开机自启 | `sudo systemctl enable --now ownsand-agent` |
| 停止               | `sudo systemctl stop ownsand-agent`         |
| 重启               | `sudo systemctl restart ownsand-agent`      |
| 查看日志           | `sudo journalctl -u ownsand-agent`          |
| 查看代理程序状态   | `sudo ownsand-agent status`                 |

代理程序停止运行 5 秒后，`systemd` 会重新启动代理程序。如果设备尚未注册，则不会重新启动代理程序。

**警告：** 停止或重启服务会终止设备上的所有沙箱。在进行计划内维护之前，请先[排空设备](/zh-Hans/guide/ownsand/manage-devices#drain)。

## 使用其他路径

代理程序从环境变量中读取设置。请在运行 `service install` 命令时设置这些变量，该命令会将它们复制到服务定义中。以下示例将代理程序的所有数据存储在另一块磁盘上：挂载该磁盘时请不要使用 `noexec` 或 `nodev`。

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

之后每次运行代理程序命令（例如 `status`）时，请使用相同的值。[代理程序参考](/zh-Hans/guide/ownsand/agent#environment-variables)列出了所有环境变量。例如，如果 Firecracker 可执行文件不在 `PATH` 中，可以使用 `OWNSAND_AGENT_FIRECRACKER_BINARY` 指定其路径。

## 对设备网络的更改

对于允许出站访问的沙箱，代理程序会：

- 为每个沙箱创建一个网络设备，设备名称以 `osb-` 开头。
- 启用 IPv4 转发。
- 管理一个名为 `inet ownsand` 的 `nftables` 表。该表允许沙箱访问互联网，但禁止沙箱访问该设备和专用网络。代理程序不会更改其他表。
- 将沙箱的 DNS 查询转发至设备的 `/etc/resolv.conf` 中列出的第一个名称服务器。

代理程序每隔 30 秒检查一次其管理的表是否存在。如果其他程序删除了该表，代理程序会重新创建它。如果您自己的防火墙规则会丢弃转发流量，请允许来自 `osb-*` 设备的流量通过。

## 后续步骤

- [基础镜像](/zh-Hans/guide/ownsand/base-images)：Linux 沙箱启动所用的文件。
- [管理设备](/zh-Hans/guide/ownsand/manage-devices)：限额、更新和移除。
