# 设备代理程序

本页列出了 `ownsand-agent` 的命令、设置、文件和退出码。在 Linux 和 macOS 上以 root 身份运行命令，在 Windows 上以管理员身份打开命令提示符并运行命令。

## 命令

| 命令                            | 用途                                                       |
| ------------------------------- | ---------------------------------------------------------- |
| `ownsand-agent enroll`          | 使用一次性注册令牌将设备添加到组织中                       |
| `ownsand-agent run`             | 运行代理程序。服务使用此命令                               |
| `ownsand-agent status`          | 显示注册、连接、检查、沙箱、快照和更新状态                 |
| `ownsand-agent impact`          | 以 JSON 格式列出移除操作会影响的沙箱和本地数据             |
| `ownsand-agent image install`   | 下载经过签名的 Linux 镜像；如果已有完整的镜像则保留        |
| `ownsand-agent image build`     | 构建 macOS 或 Windows 基础镜像                             |
| `ownsand-agent reset --yes`     | 删除所有本地数据和设备密钥                                 |
| `ownsand-agent service print`   | 打印服务定义，不做任何更改                                 |
| `ownsand-agent service install` | 安装服务定义                                               |
| `ownsand-agent service migrate` | 仅限 Windows：将旧版代理程序的服务迁移到当前版本所用的形式 |
| `ownsand-agent version`         | 打印版本号                                                 |

所有命令都接受 `--state-dir <directory>` 和 `--no-color`。环境变量 `NO_COLOR` 也可以关闭彩色输出。

### enroll

| 标志           | 默认值                                | 含义                    |
| -------------- | ------------------------------------- | ----------------------- |
| `--token-file` | 从标准输入读取一行                    | 包含令牌的文件          |
| `--name`       | 机器的主机名                          | 设备在 OwnSand 中的名称 |
| `--api-url`    | `https://ownsand-relay.api.delino.io` | 控制平面地址            |

不能将令牌作为参数传入，因为其他本地用户可以读取进程的参数。如果注册过程中发生网络故障，请使用同一令牌重新运行命令。一个令牌只能添加一台设备。

注册后无法更改设备名称。

### image build

有关标志，请参阅 [macOS 设备](/zh-Hans/guide/ownsand/macos-devices#macos-base-image)和 [Windows 设备](/zh-Hans/guide/ownsand/windows-devices#windows-base-image)。

### status

`status` 读取本地文件，因此即使服务未运行也能使用。`Connection` 行显示其数据的记录时间。Linux 设备上的输出如下所示：

```text
Enrollment: enrolled (device <device-id>, organization <organization-id>)
Control plane: https://ownsand-relay.api.delino.io
Connection: connected (as of 2026-01-15 09:30:12)
Agent: 0.4.0, runtime firecracker
Update: up to date
Capabilities: guest OSes linux; base images linux (reported 2026-01-15 09:30:10)
  kvm-access: passed (/dev/kvm is readable and writable)
  firecracker-binary: passed (Firecracker v1.17.0)
  firecracker-jail: passed (Linux capabilities for per-VM chroot, namespaces and identity are present)
  linux-base-image: passed (kernel and root file system are present)
  outbound-network: passed (CAP_NET_ADMIN, ip and nft for tap devices and nftables)
Sandboxes: 2 records
Snapshots: 1
```

[故障排除](/zh-Hans/guide/ownsand/troubleshooting#device-checks)介绍了各项检查。

## 环境变量 {#environment-variables}

运行 `service install` 时设置环境变量。该命令会将已赋值的变量复制到服务定义中。日后更改变量后，请重新运行 `service install` 并重启服务。在 Windows 上，如果服务已安装，则无法再次运行 `service install`，因此请先移除服务。

| 变量                                 | 默认值                                                                       | 含义                               |
| ------------------------------------ | ---------------------------------------------------------------------------- | ---------------------------------- |
| `OWNSAND_AGENT_STATE_DIR`            | 参见[文件](#files)                                                           | 存放所有代理程序数据的目录         |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                       | `debug`、`info`、`warn` 或 `error` |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `PATH` 中的 `firecracker`                                                    | Firecracker 可执行文件（Linux）    |
| `OWNSAND_AGENT_LINUX_KERNEL`         | 状态目录中的 `images/linux/vmlinux`                                          | Linux 镜像的内核                   |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | 状态目录中的 `images/linux/rootfs.ext4`                                      | Linux 镜像的根文件系统             |
| `OWNSAND_AGENT_API_URL`              | 注册时使用的地址                                                             | 控制平面地址                       |
| `OWNSAND_AGENT_RUNTIME`              | Linux 上为 `firecracker`，macOS 上为 `virtualization`，Windows 上为 `hyperv` | 运行虚拟机的程序                   |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`                     | 用于更新的版本列表                 |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | 无                                                                           | 用于更新的额外公钥，以逗号分隔     |

无需更改最后四个变量。`OWNSAND_AGENT_RUNTIME` 的值 `process` 仅用于测试 OwnSand 本身。

**警告：** 切勿在实际设备上使用 `process` 运行时。它会直接在主机上运行命令，不提供隔离。

## 文件 {#files}

| 内容         | Linux                                       | macOS                                                  | Windows                          |
| ------------ | ------------------------------------------- | ------------------------------------------------------ | -------------------------------- |
| 代理程序数据 | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent`   |
| 代理程序日志 | systemd 日志                                | `/Library/Logs/ownsand-agent.log`                      | 代理程序数据目录中的 `agent.log` |
| 服务         | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | 服务 `ownsand-agent`             |

代理程序数据包含设备密钥、沙箱磁盘、快照和基础镜像。只有 root（在 Windows 上为 `SYSTEM` 和管理员）可以读取这些数据。两台机器不能共用一个设备身份，因此请勿备份 `identity.json` 并将其恢复到另一台机器上。

日志采用 JSON 格式，不包含命令、命令输出、文件内容或凭据。

## 退出码

| 代码 | 含义                                       |
| ---- | ------------------------------------------ |
| `0`  | 成功                                       |
| `1`  | 错误                                       |
| `2`  | 命令、标志或设置不正确                     |
| `3`  | 设备未注册。服务以此代码退出后不会再次启动 |
