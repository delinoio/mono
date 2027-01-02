# 管理设备

所有者和 OwnSand [管理员](/zh-Hans/guide/ownsand/organizations#roles)可以设置设备的限额、控制设备更新和移除设备。所有有权访问 OwnSand 的用户都可以查看设备。

## 设备状态

控制台中的设备列表和 `delino ownsand device list` 显示以下状态：

| 状态   | 含义                                                               |
| ------ | ------------------------------------------------------------------ |
| 在线   | 代理程序已连接。如果限额允许，设备可以接收沙箱                     |
| 离线   | 代理程序未连接。设备上的沙箱显示为**无法访问**，设备不会接收新沙箱 |
| 已移除 | 设备已从组织中移除                                                 |

连接关闭时，或自收到代理程序的最后一条消息起 45 秒后，OwnSand 会将设备标记为离线。设备页面还会显示主机的资源容量、支持的客户机操作系统和上次联系时间。`delino ownsand device list` 和 `delino ownsand device get` 还会显示实时主机负载（`CPU_BUSY`、`AVAILABLE_MEMORY`）以及本地是否已暂停接收新工作（`NEW_WORK_PAUSED`）。

设备离线时，其沙箱可以继续运行。即使没有连接，代理程序也会执行沙箱的时间限制。设备重新连接后，OwnSand 会显示每个沙箱的实际状态。

## 设置限额 {#limits}

限额是指设备上所有沙箱合计可使用的资源总量。新设备的各项限额均为 0，因此不会运行任何沙箱。

1. 在控制台中，打开**设备**，然后选择设备。
2. 在**限额**中修改各项值。
3. 选择**保存限额**。

| 限额                | 含义                                                                         |
| ------------------- | ---------------------------------------------------------------------------- |
| **vCPU 限额**       | vCPU 总数。单个沙箱的 vCPU 数量不能超过此值                                  |
| **内存限额（MiB）** | 内存总量                                                                     |
| **磁盘限额（GiB）** | 所有沙箱的磁盘总大小                                                         |
| **vCPU 超分配**     | 100% 至 400%，步长为 25%。OwnSand 可分配的 vCPU 数量为 vCPU 上限乘以此百分比 |

- 设置限额时，请为设备的操作系统预留内存和磁盘空间。OwnSand 不会将您设置的限额与主机的资源容量进行比较。
- 快照和基础镜像不计入磁盘上限，但会占用磁盘空间。除了检查磁盘上限，OwnSand 还会检查设备报告的可用磁盘空间。
- 如果沙箱大部分时间处于空闲状态，例如编程智能体在等待模型响应时，您可以使用超分配。内存和磁盘不能超分配。
- 您可以将限额设为低于当前用量的值。现有沙箱会继续运行，在释放出足够的资源之前，设备不会接收新沙箱。
- 沙箱在创建、运行、暂停或删除期间都会占用资源。暂停的沙箱会保留其 vCPU 和内存，除非代理程序[将其内存保存到磁盘](/zh-Hans/guide/ownsand/sandboxes#pause)。尚未被认领的预热池沙箱也会计入设备限额，并在需要时让位于普通工作负载。

## 排空设备 {#drain}

控制台和 CLI 没有用于远程禁用设备的开关（Lino 等本地桌面应用可以在设备本地暂停接收新工作）。要远程停止接收新沙箱，请将限额设为 0：

1. 记下当前的各项限额。
2. 将 vCPU、内存和磁盘上限设为 `0`，然后保存。新沙箱会分配到其他设备。
3. 等待沙箱结束，或将其删除。按设备筛选沙箱列表即可查看这些沙箱。列表中不会显示 SandRun 创建的沙箱。请等待这些沙箱结束，或在 SandRun 中取消其任务。
4. 执行维护工作。
5. 将各项限额恢复为原来的值。

**警告：** 停止或重启代理程序，或重启计算机，都会终止所有沙箱，但已暂停且[保存了完整内存状态](/zh-Hans/guide/ownsand/sandboxes#pause)的沙箱除外。丢失的沙箱会显示为**失败**，原因为**在设备上丢失**。快照会保留。

## 更新代理程序 {#updates}

代理程序可以自行更新。它会下载已签名的发布版本，验证签名和哈希值，并在设备空闲时安装该版本。只要设备上有沙箱，就无法安装更新，除非沙箱已暂停且已保存完整的内存状态。快照传输和恢复也会阻止安装。安装完成后，服务会启动新版本。

组织的策略决定设备获取哪个版本。所有者或管理员可以在**设置** → **常规与策略** → **代理程序版本策略**中更改此策略：

| 更新模式         | 效果                                                                              |
| ---------------- | --------------------------------------------------------------------------------- |
| **跟随默认版本** | 设备安装 OwnSand 选定的默认版本。这是默认模式。此模式不会安装比当前版本更旧的版本 |
| **固定版本**     | 设备安装您输入的版本，即使该版本比当前版本更旧                                    |
| **暂停更新**     | 设备保留当前版本                                                                  |

默认版本可能比 GitHub 上的最新发布版本更旧。如果某个版本因安全原因被撤销，无论处于哪种模式，使用该版本的设备都会获取默认版本。

设备列表在代理程序版本旁显示更新状态：

| 状态                     | 含义                                               |
| ------------------------ | -------------------------------------------------- |
| **已是最新版本**         | 无需更新                                           |
| **正在下载**             | 代理程序正在下载并验证发布版本                     |
| **等待空闲**             | 更新已就绪。代理程序会在设备空闲时安装更新         |
| **正在安装**             | 代理程序正在安装更新。在此期间，设备不会接收沙箱   |
| **更新失败**             | 下载、验证或安装失败。代理程序日志中记录了失败原因 |
| **版本已撤销，等待空闲** | 版本已撤销。在更新安装完成之前，设备不会接收新沙箱 |

如果设备等待空闲的时间超过 24 小时，OwnSand 将不再向其分配新沙箱，直到更新安装完成。设有最大 TTL 的沙箱最迟会在 7 天内结束。[未设最大 TTL](/zh-Hans/guide/ownsand/sandboxes#no-maximum-ttl) 的沙箱可能会使更新延迟更长时间。请删除该沙箱，以便代理程序安装更新。

### 手动安装指定版本

在 Linux 和 macOS 上，您可以替换可执行文件。首先，[排空设备](#drain)。然后下载发布版本，按首次安装时的方法验证其哈希值，再运行：

```sh
sudo install -m 0755 <downloaded-file> /usr/local/bin/ownsand-agent
```

使用适用于 [Linux](/zh-Hans/guide/ownsand/linux-devices#service) 或 [macOS](/zh-Hans/guide/ownsand/macos-devices#service) 的命令重启服务。设备会保持注册状态，并保留其镜像和快照。

在 Windows 上，服务运行的是代理程序的独立副本。请使用新文件重新安装服务。以管理员身份在 PowerShell 中运行：

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
.\ownsand-agent.exe service install
sc.exe start ownsand-agent
```

如果您使用了代理程序的[环境变量](/zh-Hans/guide/ownsand/agent#environment-variables)，请在运行 `service install` 之前重新设置这些变量。

## 移除设备 {#remove}

1. 在控制台中，打开**设备**，然后选择设备。
2. 在**移除设备**中，选择**移除设备**，然后确认。

移除设备会：

- 撤销设备的凭据；
- 终止设备上的沙箱，原因为**设备已移除**；
- 删除设备的快照以及使用这些快照的模板。已导出的快照和其他设备上有副本的快照会保留；
- 通知代理程序删除其所有本地数据，包括基础镜像。如果设备处于离线状态，代理程序会在 1 年内重新连接时删除这些数据。

然后在设备上卸载代理程序。在 Linux 上：

```sh
sudo systemctl disable --now ownsand-agent
sudo rm /etc/systemd/system/ownsand-agent.service /usr/local/bin/ownsand-agent
sudo systemctl daemon-reload
```

在 macOS 上：

```sh
sudo launchctl bootout system/io.delino.ownsand-agent
sudo rm /Library/LaunchDaemons/io.delino.ownsand-agent.plist /usr/local/bin/ownsand-agent
```

在 Windows 上，以管理员身份在 PowerShell 中运行：

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
Remove-Item -Recurse "$env:ProgramFiles\OwnSand Agent"
```

## 重置设备 {#reset}

`ownsand-agent reset --yes` 会删除计算机上的所有沙箱、快照、基础镜像和设备密钥。此命令不会通知 OwnSand。请在以下情况下使用此命令：

- 设备从组织中移除已超过 1 年，或设备已无法连接。
- 您想将计算机注册到另一个组织。请先将其从当前组织中移除。

重置前，请停止服务：

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

要再次使用这台计算机，请[注册设备](/zh-Hans/guide/ownsand/quickstart#enroll-the-device)，安装基础镜像，然后启动服务。OwnSand 会将其视为新设备，因此各项限额均为 0。

## 后续步骤

- [设备代理程序](/zh-Hans/guide/ownsand/agent)：命令、变量和文件。
- [故障排除](/zh-Hans/guide/ownsand/troubleshooting)：设备离线和检查失败。
