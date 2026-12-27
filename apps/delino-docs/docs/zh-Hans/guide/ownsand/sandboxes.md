# 沙箱

沙箱是在您的一台设备上运行的虚拟机。[有权访问 OwnSand](/zh-Hans/guide/ownsand/organizations#roles) 的人和组织的任何 API 密钥都可以创建沙箱，也可以使用和删除该组织的沙箱。他们看不到 [SandRun](/zh-Hans/guide/sandrun) 创建的沙箱，但这些沙箱会占用同一批设备的容量。

## 创建沙箱 {#create}

您需要一台在线且已设置限额的设备，设备上还必须有所需的基础镜像、快照或模板。

### 在控制台中

1. 打开**沙箱**，选择**创建沙箱**。
2. 选择**来源**：基础镜像、模板或快照。
3. 根据需要调整资源、时间限制、网络和设备。表单的默认设置为 2 个 vCPU、4096 MiB 内存、20 GiB 磁盘空间、60 分钟的空闲 TTL、24 小时的最大 TTL，并允许出站网络访问。
4. 选择**创建**。新沙箱的状态会先显示为**正在创建**，然后变为**运行中**。

### 使用 CLI

```sh
delino ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

该命令会等待沙箱进入运行状态。如果沙箱启动失败，命令将以状态码 1 退出。如果不想等待，请使用 `--wait=false`。

在脚本中，请使用 JSON 输出：

```bash
sandbox_id="$(delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --output json | jq -r .sandbox_id)"
```

## 创建选项 {#options}

| 选项         | CLI 参数                                | 必填 | 规则                                                                             |
| ------------ | --------------------------------------- | ---- | -------------------------------------------------------------------------------- |
| 来源         | `--image`、`--template` 或 `--snapshot` | 是   | 必须且只能选择一个。`--image` 的可选值为 `linux`、`macos` 或 `windows`           |
| vCPU 数量    | `--vcpu`                                | 是   | 至少为 1，且不得超过设备的 vCPU 限额                                             |
| 内存         | `--memory`                              | 是   | 单位为 MiB                                                                       |
| 磁盘         | `--disk`                                | 是   | 单位为 GiB。不得小于基础镜像或快照磁盘的大小                                     |
| 空闲 TTL     | `--idle-ttl`                            | 是   | 不得超过最大 TTL。未设置最大 TTL 时，最长为 7 天                                 |
| 最大 TTL     | `--max-ttl`                             | 否   | 最长为 7 天（`7d` 或 `168h`）。如果省略，沙箱的[生存时间无上限](#no-maximum-ttl) |
| 网络         | `--network`                             | 否   | `outbound`（默认）或 `none`。Windows 沙箱必须使用 `none`                         |
| 设备         | `--device`                              | 否   | 要使用的设备的 ID                                                                |
| 设备筛选条件 | `--os`、`--arch`                        | 否   | 操作系统为 `linux`、`macos` 或 `windows`，架构为 `amd64` 或 `arm64`              |
| 标签         | `--label <key>=<value>`                 | 否   | 最多 32 个。键的长度为 1 至 63 字节，值最长为 255 字节                           |

CLI 接受 `90s`、`30m`、`8h` 和 `7d` 等时长格式。

**警告：** 请勿在标签中存放机密信息。所有成员和 API 密钥都可以读取标签。

创建沙箱后，无法更改其资源、时间限制、网络或标签。CLI 不支持按标签筛选。在控制台的**沙箱**页面上搜索时，搜索范围也包括标签。

## OwnSand 如何选择设备 {#placement}

如果未指定 `--device`，OwnSand 会考虑所有符合以下条件的设备：

- 在线且符合筛选条件；
- 能够运行沙箱的操作系统，且有所需的来源；
- 如果沙箱需要出站访问，则支持出站访问；
- 在限额内有足够的可用 vCPU、内存和磁盘空间，且计算机上有足够的可用磁盘空间和可用内存。

OwnSand 会从中选择最空闲的设备。对每台设备，它取各项限额的使用比例以及计算机的 CPU 和内存使用率中的最高值，然后选择该值最低的设备。对于包含内存状态的快照，能够恢复该内存的设备优先。如果指定了 `--device`，OwnSand 只会按相同的规则检查该设备。

如果当前没有符合条件的设备，但以后可能有，错误码为 `unavailable`。如果没有任何设备可能符合条件，错误码为 `failed_precondition`。错误消息会说明原因，[故障排除](/zh-Hans/guide/ownsand/troubleshooting#placement-errors)列出了所有原因。OwnSand 不会将请求加入队列，请稍后重试。

## 状态 {#states}

| 控制台       | CLI                         | 含义                                                       |
| ------------ | --------------------------- | ---------------------------------------------------------- |
| **正在创建** | `SANDBOX_STATE_CREATING`    | 设备正在准备磁盘并启动虚拟机                               |
| **运行中**   | `SANDBOX_STATE_RUNNING`     | 沙箱可以接受命令和文件操作                                 |
| **已暂停**   | `SANDBOX_STATE_PAUSED`      | 虚拟机已停止运行，但保留了内存内容                         |
| **正在删除** | `SANDBOX_STATE_DELETING`    | 设备正在删除沙箱                                           |
| **已删除**   | `SANDBOX_STATE_DELETED`     | 沙箱已结束，磁盘已删除                                     |
| **失败**     | `SANDBOX_STATE_FAILED`      | 沙箱未能启动，或设备丢失了该沙箱。磁盘已删除               |
| **无法访问** | `SANDBOX_STATE_UNREACHABLE` | 设备已离线。OwnSand 还会显示最后已知状态。沙箱可能仍在运行 |

控制台和 `delino ownsand sandbox list` 会隐藏已删除和失败的沙箱。要查看这些沙箱，请选择**显示已结束的沙箱**，或使用 `--include-ended`。OwnSand 会将已结束的沙箱的记录保留 30 天。

沙箱被删除或失败的原因有以下几种：

| 控制台              | CLI                    | 原因                                       |
| ------------------- | ---------------------- | ------------------------------------------ |
| **由调用方删除**    | `deleted-by-caller`    | 用户或程序删除了沙箱                       |
| **空闲 TTL 已到期** | `idle-ttl-expired`     | 沙箱在整个空闲 TTL 期间都没有活动          |
| **最大 TTL 已到期** | `max-ttl-expired`      | 沙箱已达到最长生存时间                     |
| **设备已移除**      | `device-removed`       | 设备已从组织中移除                         |
| **组织已删除**      | `organization-deleted` | 组织已被删除                               |
| **创建失败**        | `create-failed`        | 设备无法启动沙箱                           |
| **在设备上丢失**    | `lost-on-device`       | 代理程序或计算机已重启，或虚拟机已停止运行 |

`sandbox list` 显示表中的简称。`sandbox get` 和 JSON 输出显示完整名称，例如 `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`。

## 时间限制 {#time-limits}

**最大 TTL** 从创建沙箱时开始计算，包括沙箱暂停的时间。

发生以下任一情况时，**空闲 TTL** 都会重新计时：

- 命令开始或结束；
- 读取或写入文件；
- 沙箱恢复运行。

命令运行期间，即使命令没有任何输出，沙箱也不算空闲。命令结束后，留在后台运行的进程不计为活动。沙箱暂停期间不计算空闲时间。

### 未设置最大 TTL 的沙箱 {#no-maximum-ttl}

要创建生存时间无上限的沙箱，请在 CLI 中省略 `--max-ttl`，或在控制台中选择**不设最大 TTL**。当您删除沙箱、空闲 TTL 到期、沙箱所在的设备被移除或所属组织被删除，或者沙箱发生故障时，沙箱就会结束。控制台会将其最大 TTL 显示为**无限制**。

- 必须设置空闲 TTL，最长为 7 天。
- CLI 会拒绝空的或为零的 `--max-ttl`，因此漏设 shell 变量不会取消限制。
- 设备上的代理程序必须支持此类沙箱。OwnSand 不会选择代理程序版本过旧的设备。如果没有设备支持此类沙箱，命令将失败并显示 `the device agent does not support sandboxes without max_ttl; update the agent`。
- 此类沙箱可能会延迟[代理程序更新](/zh-Hans/guide/ownsand/manage-devices#updates)，因为代理程序只会在设备上没有沙箱时安装更新。

即使未连接到 OwnSand，设备也会执行所有时间限制。您无法延长这些时限。如需更长时间地保留工作成果，请在沙箱结束前将文件复制到沙箱外，或创建[快照](/zh-Hans/guide/ownsand/snapshots-and-templates)。

## 暂停和恢复 {#pause}

暂停会让虚拟机的处理器停止运行。内存内容和所有进程都会保留，恢复后进程会继续运行。

```sh
delino ownsand sandbox pause <sandbox-id>
delino ownsand sandbox resume <sandbox-id>
```

在控制台中，打开沙箱并选择**暂停**或**恢复**。

- 已暂停的沙箱的 vCPU、内存和磁盘仍计入设备限额。暂停不会释放容量。
- 沙箱暂停期间，命令和文件操作都会失败。
- 代理程序或设备重启后，已暂停的沙箱会丢失。
- 暂停或恢复操作最多等待设备响应 60 秒。如果出现 `unavailable` 错误，请先查看沙箱状态再重试，因为设备仍可能完成该操作。

## 删除沙箱 {#delete}

```sh
delino ownsand sandbox delete <sandbox-id>
```

在控制台中，打开沙箱，选择**删除**，然后选择**删除沙箱**。设备上的沙箱磁盘会被删除。沙箱的快照会保留。

如果设备已离线，OwnSand 会保留删除请求，并在设备重新连接时删除沙箱。请删除不再需要的沙箱，因为空闲的沙箱会一直占用资源，直到空闲 TTL 到期。

## 后续步骤

- [命令和文件](/zh-Hans/guide/ownsand/commands-and-files)：在沙箱中工作。
- [快照和模板](/zh-Hans/guide/ownsand/snapshots-and-templates)：从准备好的磁盘启动沙箱。
