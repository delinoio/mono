# 故障排除

找到对应的消息或症状，然后按照说明解决问题。先运行以下命令：

- 在设备上：以 root 或管理员身份运行 `ownsand-agent status`。然后查看[代理程序日志](/zh-Hans/guide/ownsand/agent#files)。
- 在您的计算机上：加上 `--verbose` 选项，重新运行 CLI 命令。

## 注册 {#enrollment}

| 消息                                                                | 原因和解决方法                                                                                                                                             |
| ------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid enrollment token`                                          | 令牌不正确、已过期、已撤销或已使用。请创建新令牌                                                                                                           |
| `the enrollment token is empty`                                     | 您没有输入令牌就按了 Enter 键，或者令牌文件为空                                                                                                            |
| `enrollment link expired or closed. Run ownsand-agent enroll again` | 链接未在 10 分钟内获得批准，或已无法使用。请重新运行该命令，并批准新链接                                                                                   |
| `this device is already enrolled; run ... reset first`              | 这台计算机已属于某个组织。请从该组织中移除它，然后[重置设备](/zh-Hans/guide/ownsand/manage-devices#reset)                                                  |
| `billing account required` 或 `billing blocked`                     | 该组织目前无法添加设备。请参阅[计费](#billing)                                                                                                             |
| `enrollment timed out`、`connection refused` 或 `no such host`      | 设备无法通过 TCP 端口 443 连接到 `ownsand-relay.api.delino.io`。请检查[防火墙](/zh-Hans/guide/ownsand/networking#firewall)，然后使用同一个令牌重新运行命令 |
| 访问状态目录时出现 `permission denied`                              | 以 root 或管理员身份运行命令                                                                                                                               |

## 设备离线 {#offline}

1. 检查服务是否正在运行。请使用适用于 [Linux](/zh-Hans/guide/ownsand/linux-devices#service)、[macOS](/zh-Hans/guide/ownsand/macos-devices#service) 或 [Windows](/zh-Hans/guide/ownsand/windows-devices#service) 的命令。
2. 查看日志末尾的内容。

| 日志消息或症状                         | 原因和解决方法                                                                                                                  |
| -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `the device is not enrolled`           | 设备缺少注册信息，或已被移除。服务会停止，退出码为 3。请注册设备，然后启动服务                                                  |
| `open state directory failed`          | 代理程序无法使用其数据目录。请检查该目录所在的磁盘是否可用，并确保只有 root 或管理员拥有该目录                                  |
| `sandbox runtime unavailable`          | 查看消息中的 `error` 字段。如果设置了 `OWNSAND_AGENT_RUNTIME`，请移除该设置，然后重新安装服务                                   |
| `invalid OWNSAND_AGENT_LOG_LEVEL`      | 使用 `debug`、`info`、`warn` 或 `error`，然后重新安装服务                                                                       |
| 反复出现连接错误                       | 防火墙阻止了 TCP 端口 443，或代理服务器不支持端到端 HTTP/2                                                                      |
| 设备反复连接和断开                     | 两台计算机可能具有相同的身份标识，例如在复制磁盘后。请[重置](/zh-Hans/guide/ownsand/manage-devices#reset)其中一台，然后重新注册 |
| 设备是会进入睡眠状态的笔记本电脑或 Mac | 关闭睡眠功能                                                                                                                    |

## 设备检查 {#device-checks}

`ownsand-agent status` 会列出设备的各项检查。状态为 `failed` 的检查项会限制设备能运行的沙箱类型。

| 检查项                       | 设备     | 解决方法                                                                                                                                         |
| ---------------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| `kvm-access`                 | Linux    | `/dev/kvm` 不存在或无法访问。请在固件中启用虚拟化，或在云环境中启用嵌套虚拟化。确保已加载 KVM 内核模块                                           |
| `firecracker-binary`         | Linux    | 将 Firecracker `v1.17.0` 安装到服务的 `PATH` 中包含的目录，例如 `/usr/local/bin`                                                                 |
| `firecracker-jail`           | Linux    | 代理程序无法隔离 Firecracker。请像[随附的服务定义](/zh-Hans/guide/ownsand/linux-devices#service)那样，以拥有全部 capability 的 root 身份运行服务 |
| `outbound-network`           | Linux    | 安装详细信息中列出的程序（`ip` 或 `nft`），并以 root 身份运行服务。网络模式为 `none` 的沙箱仍可正常运行                                          |
| `linux-base-image`           | 所有设备 | 运行 `ownsand-agent image install`，或将您自己的 `vmlinux` 和 `rootfs.ext4` 复制到[镜像目录](/zh-Hans/guide/ownsand/base-images#linux-image)     |
| `virtualization-framework`   | macOS    | Mac 无法启动虚拟机，例如因为它本身就是虚拟机                                                                                                     |
| `virtualization-entitlement` | macOS    | 代理程序的签名缺失或已更改。请重新安装发布版本中的原始文件                                                                                       |
| `macos-base-image`           | macOS    | 仅 macOS 沙箱需要。[构建镜像](/zh-Hans/guide/ownsand/macos-devices#macos-base-image)                                                             |
| `hyper-v`                    | Windows  | 启用 Hyper-V 并重启计算机。以服务形式运行代理程序，或在具有管理员权限的命令提示符中运行代理程序                                                  |
| `windows-base-image`         | Windows  | 仅 Windows 沙箱需要。[构建镜像](/zh-Hans/guide/ownsand/windows-devices#windows-base-image)                                                       |

如果状态中显示 `Capabilities: unknown`，则正在运行的代理程序尚未建立连接。

## 没有设备可以运行沙箱 {#placement-errors}

消息以 `no device can run the sandbox:` 开头，末尾会给出原因。如果有多台设备，消息只会显示一个原因。

以下原因对应的错误码为 `failed_precondition`。请更改请求或设备：

| 原因                                                                                                                                                                | 解决方法                                                                                             |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------- |
| `no enrolled device`                                                                                                                                                | 添加设备                                                                                             |
| `the request has more vCPUs than the device vCPU limit`、`the request needs more memory than the device limit`、`the request needs more disk than the device limit` | 减少请求的资源量，或提高[限额](/zh-Hans/guide/ownsand/manage-devices#limits)。新设备的各项限额均为 0 |
| `the device has not built the base image`                                                                                                                           | 在设备上安装基础镜像                                                                                 |
| `the device does not support the guest OS`, `the device does not support macOS guests`                                                                              | 使用[支持的设备列表](/zh-Hans/guide/ownsand)中的设备，或解决检查未通过的问题                         |
| `the request needs more disk than a Hyper-V Linux guest supports`, `the request needs more disk than a Hyper-V Windows guest supports`                              | 请申请更小的磁盘。在 Windows 设备上，Linux 沙箱的磁盘最大为 2040 GiB                                 |
| `the device cannot provide outbound networking`                                                                                                                     | 解决 `outbound-network` 检查未通过的问题，或使用 `--network none`                                    |
| `Windows guests require NONE networking`                                                                                                                            | 使用 `--network none`                                                                                |
| `macOS guests need an Apple silicon Mac`                                                                                                                            | 使用 Mac 设备                                                                                        |
| `host OS does not match`、`architecture does not match`                                                                                                             | 更改 `--os` 或 `--arch`                                                                              |
| `the snapshot is not on this device and is not exported`                                                                                                            | 导出快照，或移除 `--device`                                                                          |
| `the snapshot needs a device with the same OS and architecture`                                                                                                     | 使用与原设备操作系统和架构相同的设备                                                                 |
| `the device does not support the snapshot's macOS hardware model`                                                                                                   | 使用原来的 Mac，或在另一台 Mac 上创建快照                                                            |
| `the device lacks the virtualization entitlement`                                                                                                                   | 重新安装原版 macOS 代理程序                                                                          |

以下原因对应的错误码为 `unavailable`。请稍后重试：

| 原因                                                                                                                                 | 解决方法                                                                                                 |
| ------------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------- |
| `the device is offline`                                                                                                              | 请参阅[设备离线](#offline)                                                                               |
| `the device paused new work`                                                                                                         | 该设备已在本地暂停接收新工作（例如通过 Lino 等本地桌面应用暂停）。准备好再次接收沙箱时，请在该设备上恢复 |
| `running sandboxes hold the vCPU capacity`、`running sandboxes hold the memory capacity`、`running sandboxes hold the disk capacity` | 等待或删除沙箱。已暂停的沙箱也会占用资源容量                                                             |
| `the device does not have enough free disk space`                                                                                    | 删除快照，或释放设备上的磁盘空间                                                                         |
| `the host has insufficient available memory`                                                                                         | 计算机的可用内存少于沙箱所需的内存。请关闭设备上的程序，或减少请求的内存                                 |
| `the device already runs two macOS guests`                                                                                           | 等待或删除一个 macOS 沙箱                                                                                |
| `a running sandbox uses the macOS machine identifier of the snapshot`                                                                | 源自同一原始沙箱的 macOS 沙箱一次只能运行一个。请等待或删除另一个沙箱                                    |
| `the device has not reported its capabilities`                                                                                       | 代理程序刚刚建立连接。请在一分钟后重试                                                                   |
| `the device is draining for an agent update`、`the device is installing an agent update`、`the device runs a revoked agent version`  | 等待当前沙箱结束且[更新](/zh-Hans/guide/ownsand/manage-devices#updates)安装完成                          |

错误 `device not found` 表示 `--device` 指定的设备在此组织中不存在。

## 沙箱以“创建失败”结束 {#create-failed}

OwnSand 不会将原因发送到控制台或 CLI。请在代理程序日志中搜索 `sandbox create failed` 和沙箱 ID。在 Linux 设备上运行：

```sh
sudo journalctl -u ownsand-agent | grep 'sandbox create failed' | tail
```

常见原因：

- **磁盘太小。** 日志中包含 `the Linux base image needs at least` 或 `the snapshot disk needs at least`，以及所需的磁盘大小。请使用更大的磁盘。对于 macOS 或 Windows 沙箱，请将磁盘大小与镜像大小进行比较。
- **客户机未响应。** 沙箱会在一段时间内处于正在创建状态，然后失败。如果使用自己的 Linux 镜像，请检查 `/sbin/init` 是否为客户机辅助程序、该辅助程序是否为适用于设备架构的静态链接可执行文件，以及镜像是否不含分区表。
- **无法设置 jail。** 在 Linux 上，状态目录所在的文件系统以 `noexec` 或 `nodev` 挂载，或者 Firecracker 不是静态链接的可执行文件。请参阅 [Firecracker jail](/zh-Hans/guide/ownsand/linux-devices#jail)。
- **网络无法启动。** 在 Linux 上，设备的某个网络接口使用了 `172.30.0.0/16` 范围内的地址，或 `nft` 报告了错误。请使用 `--network none` 进行测试。
- **设备没有可用磁盘空间，或限额发生了变化。** 请检查可用磁盘空间和设备限额。
- **已导出的快照下载失败。** 请检查设备是否可以连接到 `*.r2.cloudflarestorage.com`。

## 沙箱意外结束 {#ended}

| 原因                | 原因和解决方法                                                                         |
| ------------------- | -------------------------------------------------------------------------------------- |
| **空闲 TTL 已到期** | 没有运行命令，也没有复制文件。后台进程不计入活动。请延长空闲 TTL，或让某个命令保持运行 |
| **最大 TTL 已到期** | 沙箱已达到存续时间上限。暂停时间也计算在内                                             |
| **在设备上丢失**    | 代理程序或设备重启、操作系统更新导致计算机重启，或沙箱内的系统崩溃或关机               |
| **设备已移除**      | 管理员移除了设备                                                                       |

## 命令和文件 {#operations}

| 消息                                                                                                          | 原因和解决方法                                                                                    |
| ------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| `the command could not start (program-not-found)`                                                             | 沙箱中不存在该程序，或该程序不在 `PATH` 中。小型 Linux 镜像仅包含 BusyBox                         |
| `program interpreter is not available`                                                                        | 程序需要镜像中没有的共享库或解释器。请使用[更大的镜像](/zh-Hans/guide/ownsand/larger-linux-image) |
| `the command could not start (permission-denied)`                                                             | 文件不可执行。请使用 `file write --mode 0755` 设置文件权限                                        |
| `sandbox is not in a state that allows this request`                                                          | 沙箱已暂停或正在结束。如果已暂停，请恢复沙箱                                                      |
| `Sandbox <id> is paused; waiting until it resumes. ...`                                                       | `sandbox exec` 正在等待已暂停的沙箱。请恢复沙箱，或按 Ctrl+C                                      |
| `operation expired, or the caller's clock may be behind`、`operation ID is more than 5 minutes in the future` | 您的计算机与设备的时钟不同步。您的计算机时钟最多可以慢 15 分钟或快 5 分钟。请校正两者的时间       |
| `write: parent directory does not exist`                                                                      | 先运行命令创建目录                                                                                |
| `write: target is a directory`                                                                                | 提供文件的完整路径，而不是目录的路径                                                              |
| `read: path is not a regular file`                                                                            | 使用 `tar` 打包目录，然后读取归档文件                                                             |
| `no space left on the guest disk`                                                                             | 删除文件，或创建磁盘更大的沙箱。读取操作也需要空间来存放副本                                      |
| `warning: output was lost`                                                                                    | 命令产生的输出量超出了连接的传输能力。请将输出写入文件                                            |
| `data path: ...` 且退出状态为 255                                                                             | 连接失败。重新运行命令之前，请先在沙箱中检查该命令是否已经运行                                    |
| 每条命令都要等大约 10 秒才开始运行                                                                            | 直接连接失败后才会使用中继。请允许 UDP 通信，或设置 `OWNSAND_TRANSPORT=relay`                     |

## 暂停、恢复、快照和模板 {#snapshots}

| 消息                                                                                                     | 原因和解决方法                                 |
| -------------------------------------------------------------------------------------------------------- | ---------------------------------------------- |
| `the agent did not confirm the sandbox command`、`the agent did not confirm the requested sandbox state` | 设备未在 60 秒内响应。请查看沙箱状态，然后重试 |
| `the sandbox's device is offline`、`the sandbox's device has no live agent channel`                      | 请参阅[设备离线](#offline)                     |
| `PauseSandbox is not allowed in state ...` 及类似消息                                                    | 沙箱不处于运行中或已暂停状态                   |
| `only a ready snapshot can be exported`、`only a ready snapshot can back a template`                     | 等待快照就绪。如果创建失败，请重新创建快照     |
| `a template references the snapshot`                                                                     | 先删除模板                                     |
| `a template with this name already exists`                                                               | 使用其他名称                                   |
| `no device that holds the snapshot has a live agent channel`                                             | 存有快照的设备已离线                           |
| `invalid resources.disk_gib: must be at least the snapshot's disk size`                                  | 请求更大的磁盘                                 |

## 访问 {#access}

| 消息                                                       | 原因和解决方法                                                                      |
| ---------------------------------------------------------- | ----------------------------------------------------------------------------------- |
| `not signed in: run 'delino login' or set OWNSAND_API_KEY` | 设置 [`OWNSAND_API_KEY`](/zh-Hans/guide/ownsand/cli#sign-in)                        |
| `this command needs an organization`                       | 设置 `OWNSAND_ORG`，或使用 `--org`                                                  |
| `invalid organization_id: must be a canonical UUID v7`     | 从**设置**中复制组织 ID。不能使用组织名称                                           |
| `unauthenticated: invalid API key`                         | 密钥不正确或已撤销。个人密钥的所有者离开组织时，OwnSand 会撤销该密钥                |
| `not_found: organization not found`                        | 密钥所属的组织与 `OWNSAND_ORG` 指定的组织不同，或个人密钥的所有者已无权访问 OwnSand |
| `permission_denied: API keys cannot perform this action`   | 该命令需要已登录的用户。请使用控制台                                                |
| `rate limit exceeded`                                      | 无效请求过多或请求过于频繁。请稍等片刻，并检查密钥                                  |

## 计费 {#billing}

| 消息                       | 原因                                                                  | 影响                                                                                     |
| -------------------------- | --------------------------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| `billing account required` | 未关联结算账户                                                        | 无法创建或恢复沙箱、创建预热池或增加其目标数量、创建快照、模板或令牌、导出快照或添加设备 |
| `billing blocked`          | 订阅未生效，或余额小于或等于 0                                        | 影响同上                                                                                 |
| `billing suspended`        | 上述任一情况持续了 3 天，或者距上次解除不到 30 天又解除了结算账户关联 | OwnSand 还会暂停正在运行的沙箱，并拒绝命令和文件操作                                     |

请在 [Delino Accounts](https://accounts.delino.io) 中关联组织，或续订并充值。 OwnSand 会在大约一分钟后检测到变更。随后，它会恢复由它暂停且尚未达到最大 TTL 的沙箱。读取和删除操作始终可用。在计费问题解决之前，请勿重试被拒绝的请求。

`delino ownsand billing status` 会显示当前状态。

## 获取帮助

如果无法解决问题，请在 [GitHub 仓库](https://github.com/delinoio/mono/issues)中提交 Issue。请提供代理程序和操作系统的版本、消息以及沙箱或设备的 ID。请勿提供 API 密钥或注册令牌。
