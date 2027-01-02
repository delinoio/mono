# 沙箱

沙箱是在您的一台设备上运行的虚拟机。所有[有权访问 OwnSand 的用户](/zh-Hans/guide/ownsand/organizations#roles)和组织的所有 API 密钥都可以创建沙箱，也可以使用和删除组织的沙箱。他们看不到 [SandRun](/zh-Hans/guide/sandrun) 创建的沙箱，但这些沙箱会占用同一批设备的容量。

## 创建沙箱 {#create}

您需要一台在线且已设置资源限额的设备，设备上还必须有所需的基础镜像、快照或模板。

### 在控制台中创建

1. 打开**沙箱**，选择**创建沙箱**。
2. 选择**来源**：基础镜像、模板或快照。
3. 根据需要更改资源、时间限制、网络和设备。表单的默认设置为 2 个 vCPU、4096 MiB 内存、20 GiB 磁盘空间、60 分钟的空闲 TTL、24 小时的最大 TTL，并允许出站网络访问。
4. 选择**创建**。新沙箱的状态先显示为**创建中**，随后变为**运行中**。

### 使用 CLI 创建

```sh
delino ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

该命令会等待沙箱进入运行状态。如果沙箱创建失败，命令将以状态码 1 退出。要直接返回而不等待，请使用 `--wait=false`。

在脚本中，请使用 JSON 输出：

```bash
sandbox_id="$(delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --output json | jq -r .sandbox_id)"
```

## 创建选项 {#options}

| 选项         | CLI 标志                                | 必填 | 规则                                                                                       |
| ------------ | --------------------------------------- | ---- | ------------------------------------------------------------------------------------------ |
| 来源         | `--image`、`--template` 或 `--snapshot` | 是   | 必须且只能指定一个。`--image` 的值为 `linux`、`macos` 或 `windows`                         |
| vCPU 数量    | `--vcpu`                                | 是   | 至少为 1，且不超过设备的 vCPU 限额                                                         |
| 内存         | `--memory`                              | 是   | 单位为 MiB                                                                                 |
| 磁盘         | `--disk`                                | 是   | 单位为 GiB。不得小于基础镜像或快照磁盘的大小                                               |
| 空闲 TTL     | `--idle-ttl`                            | 是   | 不得超过最大 TTL。未设置最大 TTL 时，最长为 7 天                                           |
| 最大 TTL     | `--max-ttl`                             | 否   | 最长为 7 天（`7d` 或 `168h`）。不指定此选项时，沙箱[没有最长生存时间限制](#no-maximum-ttl) |
| 优先级       | `--priority`                            | 否   | `high`、`normal`（默认）或 `low`。优先级更高的排队请求先启动。仅限 CLI 和 SDK              |
| 排队等待     | `--max-queue-wait`                      | 否   | 等待容量的时长，最长为 `24h`。不指定时只尝试立即放置。仅限 CLI 和 SDK                      |
| 网络         | `--network`                             | 否   | `outbound`（默认）或 `none`。Windows 沙箱必须使用 `none`                                   |
| 设备         | `--device`                              | 否   | 要使用的设备的 ID                                                                          |
| 设备筛选条件 | `--os`、`--arch`                        | 否   | 操作系统为 `linux`、`macos` 或 `windows`，架构为 `amd64` 或 `arm64`                        |
| 标签         | `--label <key>=<value>`                 | 否   | 最多 32 个。键的长度为 1 至 63 字节，值的长度最多为 255 字节                               |

CLI 接受 `90s`、`30m`、`8h` 和 `7d` 等时长格式。优先级（`--priority`）和排队等待（`--max-queue-wait`）为 CLI 和 SDK 专用选项，不会出现在控制台的**创建沙箱**对话框中。

**警告：**请勿在标签中放入机密。所有成员和 API 密钥都可以读取标签。

创建沙箱后，您无法更改其资源、时间限制、网络或标签。CLI 不支持按标签筛选。在控制台中，**沙箱**页面的搜索范围也包括标签。

## OwnSand 如何选择设备 {#placement}

在冷放置之前，`CreateSandbox` 会先检查组织预热池中是否有匹配的正在运行的虚拟机。如果没有匹配项，OwnSand 会为冷放置选择一台设备。

如果未指定 `--device`，OwnSand 会考虑所有满足以下条件的设备：

- 在线且符合筛选条件，
- 能够运行沙箱的操作系统，且有所需的来源，
- 如果沙箱需要出站访问，则支持出站访问，
- 在资源限额内有足够的空闲 vCPU、内存和磁盘空间，且计算机有足够的可用磁盘空间和可用内存。

OwnSand 从这些设备中选择负载最低的一台。对于每台设备，OwnSand 会取以下各项中的最高值：各项资源限额的已用比例，以及计算机的 CPU 和内存使用率。然后，OwnSand 会选择该值最低的设备。对于包含内存状态的快照，能够恢复内存状态的设备优先。如果指定了 `--device`，OwnSand 仅对指定设备应用相同的规则。

如果当前没有符合条件的设备，但之后可能会有，立即放置会返回错误代码 `unavailable`。如果没有任何设备可能符合条件，错误代码为 `failed_precondition`。错误消息会说明原因，[故障排除](/zh-Hans/guide/ownsand/troubleshooting#placement-errors)列出了所有可能的原因。

设置最长排队等待时间后，遇到暂时容量不足时，沙箱不会返回 `unavailable`，而是进入**排队中**状态。排队中的沙箱不占用设备容量。OwnSand 按优先级（`high`、`normal` 或 `low`，默认为 `normal`）启动排队中的沙箱，同一优先级内先创建的先启动。最长排队等待时间到期时，沙箱以**排队等待超时**（`queue-expired`）结束。最长 TTL 先到期时，沙箱以**最大 TTL 已到期**（`max-ttl-expired`）结束。删除排队中的沙箱会使其以**已取消**（`canceled`）结束。

## 状态 {#states}

| 控制台       | CLI                         | 含义                                                         |
| ------------ | --------------------------- | ------------------------------------------------------------ |
| **排队中**   | `SANDBOX_STATE_QUEUED`      | 沙箱正在等待设备。它不占用设备容量。                         |
| **创建中**   | `SANDBOX_STATE_CREATING`    | 设备正在准备磁盘并启动虚拟机                                 |
| **运行中**   | `SANDBOX_STATE_RUNNING`     | 沙箱可以接受命令和文件操作                                   |
| **已暂停**   | `SANDBOX_STATE_PAUSED`      | 虚拟机已停止，内存状态已保留                                 |
| **删除中**   | `SANDBOX_STATE_DELETING`    | 设备正在删除沙箱                                             |
| **已删除**   | `SANDBOX_STATE_DELETED`     | 沙箱已结束，磁盘已不存在                                     |
| **失败**     | `SANDBOX_STATE_FAILED`      | 沙箱未能启动，或设备丢失了该沙箱。磁盘已不存在               |
| **无法访问** | `SANDBOX_STATE_UNREACHABLE` | 设备已离线。OwnSand 还会显示最后已知的状态。沙箱可能仍在运行 |

控制台和 `delino ownsand sandbox list` 默认隐藏已删除和失败的沙箱。要查看这些沙箱，请选择**显示已结束的沙箱**或使用 `--include-ended`。OwnSand 会将已结束的沙箱的记录保留 30 天。

沙箱被删除或失败的原因有以下几种：

| 控制台              | CLI                    | 原因                                   |
| ------------------- | ---------------------- | -------------------------------------- |
| **由调用方删除**    | `deleted-by-caller`    | 用户或程序删除了沙箱                   |
| **空闲 TTL 已到期** | `idle-ttl-expired`     | 无活动的时长达到了空闲 TTL             |
| **最大 TTL 已到期** | `max-ttl-expired`      | 沙箱已达到最长生存时间                 |
| **设备已移除**      | `device-removed`       | 设备已从组织中移除                     |
| **组织已删除**      | `organization-deleted` | 组织已被删除                           |
| **创建失败**        | `create-failed`        | 设备无法启动沙箱                       |
| **在设备上丢失**    | `lost-on-device`       | 代理程序或计算机已重启，或虚拟机已停止 |
| **恢复失败**        | `restore-failed`       | 恢复沙箱时无法还原已保存的内存状态     |
| **排队等待超时**    | `queue-expired`        | 请求等待时间超过了最长排队等待时间。   |
| **已取消**          | `canceled`             | 用户或程序在沙箱启动前将其删除。       |

`sandbox list` 显示表中的简称。`sandbox get` 和 JSON 输出显示完整名称，例如 `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`。

## 时间限制 {#time-limits}

**最大 TTL** 从沙箱创建时开始计时，沙箱暂停期间仍会继续计时。

每当发生以下任一情况时，**空闲 TTL** 都会重新开始计时：

- 命令开始或结束，
- 读取或写入文件，
- 沙箱恢复运行。

命令运行期间，即使命令没有任何输出，沙箱也不算空闲。命令结束后，留在后台运行的进程不再计为活动。沙箱暂停期间，空闲 TTL 停止计时。

### 未设置最大 TTL 的沙箱 {#no-maximum-ttl}

要创建没有最长生存时间限制的沙箱，请在 CLI 中省略 `--max-ttl`，或在控制台中选择**不设最大 TTL**。当您删除沙箱、空闲 TTL 到期、沙箱所在的设备或组织被移除，或沙箱发生故障时，沙箱就会结束。控制台会将其最大 TTL 显示为**无限制**。

- 必须设置空闲 TTL，最长为 7 天。
- CLI 不接受空值或值为零的 `--max-ttl`，因此不会因缺少 Shell 变量而取消限制。
- 此类沙箱可能会延迟[代理程序更新](/zh-Hans/guide/ownsand/manage-devices#updates)，因为代理程序仅在没有任何沙箱时才会安装更新。

即使设备未连接到 OwnSand，也会执行所有时间限制。您无法延长这些时限。要更长时间地保留工作成果，请在沙箱结束前将文件复制到沙箱外，或创建[快照](/zh-Hans/guide/ownsand/snapshots-and-templates)。

## 暂停和恢复 {#pause}

暂停会使虚拟机的处理器停止运行。内存和所有进程都会保留，恢复沙箱后，进程会继续运行。

```sh
delino ownsand sandbox pause <sandbox-id>
delino ownsand sandbox resume <sandbox-id>
```

在控制台中，打开沙箱并选择**暂停**或**恢复**。

- 默认情况下，已暂停的沙箱仍会占用其 vCPU、内存和磁盘。代理程序或设备重启后，沙箱将不复存在。
- 沙箱暂停期间，文件操作会失败。使用 [`sandbox exec`](/zh-Hans/guide/ownsand/commands-and-files#run-a-command) 启动的命令会一直等待，直到沙箱恢复。
- 暂停或恢复时，最多会等待设备响应 60 秒。如果出现 `unavailable` 错误，请在重试前检查沙箱状态，因为设备仍可能完成该操作。

### 将内存保存到磁盘（实验性功能）

此选项尚未在任何原生运行时上通过完整验证。要试用此选项，请设置 [`OWNSAND_AGENT_MEMORY_STATE_PAUSE=true`](/zh-Hans/guide/ownsand/agent#environment-variables)，并确认设备在对应的运行时上通过了 `memory-state-pause` 检查。仅启用此设置并不能保证状态会保存成功。

代理程序保存状态并停止虚拟机后，沙箱会释放其 vCPU 和内存。沙箱会额外预留磁盘空间，大小等于其内存容量向上取整到整数 GiB 后的值。如果磁盘空间不足，暂停操作将失败并返回 `resource_exhausted`，沙箱会继续运行。

完整保存的状态在代理程序重启、代理程序更新或设备重启后仍会保留。这并非备份。最大 TTL 仍然有效。重启后，恢复沙箱时进程可以继续运行，但您无法重新连接到原来的命令，这些命令也不再阻止空闲 TTL 到期。

恢复沙箱需要使用原来的设备，且设备必须有足够的空闲 vCPU 和内存。如果设备离线、繁忙或正在安装更新，请稍后重试。如果虚拟机无法恢复已保存的状态，沙箱将以 `RESTORE_FAILED` 为原因结束，而不会以内存状态为空的方式启动。

## 删除沙箱 {#delete}

```sh
delino ownsand sandbox delete <sandbox-id>
```

在控制台中，打开沙箱，选择**删除**，然后选择**删除沙箱**。设备会删除磁盘。沙箱的快照会保留。

如果设备离线，OwnSand 会保留请求，并在设备重新连接时删除沙箱。请删除不再需要的沙箱，因为空闲的沙箱在空闲 TTL 到期前仍会占用设备容量。

## 后续步骤

- [命令和文件](/zh-Hans/guide/ownsand/commands-and-files)：在沙箱中开展工作。
- [快照和模板](/zh-Hans/guide/ownsand/snapshots-and-templates)：使用准备好的磁盘启动沙箱。
