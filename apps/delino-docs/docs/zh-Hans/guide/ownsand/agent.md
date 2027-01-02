# 设备代理程序

本页列出了 `ownsand-agent` 的命令、设置、文件和退出代码。在 Linux 和 macOS 上，请以 root 身份运行这些命令；在 Windows 上，请在以管理员身份打开的命令提示符中运行。

## 命令

| 命令                            | 用途                                                        |
| ------------------------------- | ----------------------------------------------------------- |
| `ownsand-agent enroll`          | 通过浏览器批准或使用一次性令牌添加设备                      |
| `ownsand-agent run`             | 运行代理程序。服务使用此命令                                |
| `ownsand-agent status`          | 显示注册、连接、检查、沙箱、快照和更新状态                  |
| `ownsand-agent impact`          | 以 JSON 格式列出移除设备会影响的沙箱和本地数据              |
| `ownsand-agent image install`   | 下载已签名的 Linux 镜像，如果本地已有完整镜像，则保留该镜像 |
| `ownsand-agent image build`     | 构建 macOS 或 Windows 基础镜像                              |
| `ownsand-agent reset --yes`     | 删除所有本地数据和设备密钥                                  |
| `ownsand-agent service print`   | 输出服务定义，不做任何更改                                  |
| `ownsand-agent service install` | 安装服务定义                                                |
| `ownsand-agent version`         | 输出版本号                                                  |

所有命令都接受 `--state-dir <directory>` 和 `--no-color` 参数。设置 `NO_COLOR` 变量也可以关闭彩色输出。

### enroll

在终端中运行 `ownsand-agent enroll`。未指定令牌参数时，终端会话会启动浏览器批准，而重定向输入会读取一行作为注册令牌。在受信任的设备上打开链接，登录并选择组织。核对设备名称和平台。输入终端中显示的代码，并在 10 分钟内批准请求。请仅批准您自己发起的请求。只有所有者和 OwnSand [管理员](/zh-Hans/guide/ownsand/organizations#roles)可以批准设备。如果链接过期，请重新运行该命令。

通过 SSH 连接且没有终端时，请使用 `--browser` 输出链接。如需自动执行注册，请在**注册令牌**下创建一次性令牌，并通过管道将其传给命令，或使用 `--token-file`。如需在终端中粘贴令牌，请使用 `--token-stdin`。

| 参数            | 默认值                                | 含义                         |
| --------------- | ------------------------------------- | ---------------------------- |
| `--browser`     | 关闭                                  | 强制使用浏览器批准并输出链接 |
| `--token-stdin` | 关闭                                  | 从标准输入读取注册令牌       |
| `--token-file`  | 无                                    | 包含令牌的文件               |
| `--name`        | 计算机的主机名                        | 设备在 OwnSand 中的名称      |
| `--api-url`     | `https://ownsand-relay.api.delino.io` | 控制平面的地址               |

您不能将令牌作为命令行参数传递，因为其他本地用户可以读取进程的参数。如果注册过程中发生网络故障，请使用同一个令牌重新运行该命令。一个令牌只能添加一台设备。

设备注册后，您无法更改其名称。

### image build

有关参数列表，请参阅 [macOS 设备](/zh-Hans/guide/ownsand/macos-devices#macos-base-image)和 [Windows 设备](/zh-Hans/guide/ownsand/windows-devices#windows-base-image)。

### status

`status` 读取本地文件，因此即使服务未运行，也能正常使用。`Connection` 行显示连接数据的记录时间。Linux 设备上的输出如下所示：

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

请在运行 `service install` 时设置这些变量。该命令会将所有已赋值的变量复制到服务定义中。如果您之后更改了某个变量，请重新运行 `service install` 并重启服务。在 Windows 上，如果服务已安装，则无法再次运行 `service install`，因此请先移除服务。

| 变量                                 | 默认值                                                                       | 含义                                                                                 |
| ------------------------------------ | ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| `OWNSAND_AGENT_STATE_DIR`            | 参见[文件](#files)                                                           | 存放所有代理程序数据的目录                                                           |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                       | `debug`、`info`、`warn` 或 `error`                                                   |
| `OWNSAND_AGENT_MEMORY_STATE_PAUSE`   | `false`                                                                      | 尝试[在暂停时将内存保存到磁盘](/zh-Hans/guide/ownsand/sandboxes#pause)（实验性功能） |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `PATH` 中的 `firecracker`                                                    | Firecracker 可执行文件（Linux）                                                      |
| `OWNSAND_AGENT_LINUX_KERNEL`         | 状态目录中的 `images/linux/vmlinux`                                          | Linux 镜像的内核                                                                     |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | 状态目录中的 `images/linux/rootfs.ext4`                                      | Linux 镜像的根文件系统                                                               |
| `OWNSAND_AGENT_API_URL`              | 注册时使用的地址                                                             | 控制平面的地址                                                                       |
| `OWNSAND_AGENT_RUNTIME`              | Linux 上为 `firecracker`，macOS 上为 `virtualization`，Windows 上为 `hyperv` | 运行虚拟机的程序                                                                     |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`                     | 用于更新的版本列表                                                                   |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | 无                                                                           | 用于更新的附加公钥，以逗号分隔                                                       |

您无需更改最后四个变量。`OWNSAND_AGENT_RUNTIME` 的 `process` 值仅用于测试 OwnSand 本身。由于它会直接在主机上运行命令且不提供任何隔离，只有代理程序的开发版本接受该值。设置该值后，正式发布的代理程序无法启动。

## 文件 {#files}

| 内容         | Linux                                       | macOS                                                  | Windows                          |
| ------------ | ------------------------------------------- | ------------------------------------------------------ | -------------------------------- |
| 代理程序数据 | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent`   |
| 代理程序日志 | systemd 日志                                | `/Library/Logs/ownsand-agent.log`                      | 代理程序数据目录中的 `agent.log` |
| 服务         | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | `ownsand-agent` 服务             |

代理程序数据包含设备密钥、沙箱磁盘、快照和基础镜像。只有 root 用户（在 Windows 上为 `SYSTEM` 和管理员）可以读取这些数据。请勿将 `identity.json` 备份后恢复到另一台计算机上，因为两台计算机不能共用一个设备身份。

日志采用 JSON 格式，不包含命令、命令输出、文件内容或凭据。

## 退出代码

| 代码 | 含义                                     |
| ---- | ---------------------------------------- |
| `0`  | 成功                                     |
| `1`  | 错误                                     |
| `2`  | 命令、参数或设置无效                     |
| `3`  | 设备尚未注册。服务以此代码退出后不会重启 |
