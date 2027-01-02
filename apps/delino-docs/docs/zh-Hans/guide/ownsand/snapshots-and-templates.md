# 快照和模板

快照保存沙箱的磁盘内容。模板为快照指定一个名称。您可以从同一个快照或模板创建多个沙箱，每个沙箱都有独立的磁盘副本。

借助快照和模板，您只需安装一次工具，以后启动的每个沙箱都会预装这些工具。

## 准备模板 {#prepare}

此示例需要一个[带有包管理器的 Linux 镜像](/zh-Hans/guide/ownsand/larger-linux-image)。

1. 创建沙箱并安装工具：

   ```sh
   delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 4h
   delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y nodejs npm'
   ```

2. 删除后续用户不得获取的凭据和数据。快照包含磁盘上的所有文件。
3. 创建快照：

   ```sh
   delino ownsand snapshot create <sandbox-id>
   ```

   输出中包含 `snapshot_id`，状态为 `SNAPSHOT_STATE_CREATING`。

4. 等待快照就绪。重复运行以下命令，直到状态变为 `SNAPSHOT_STATE_READY`：

   ```sh
   delino ownsand snapshot get <snapshot-id>
   ```

5. 创建模板：

   ```sh
   delino ownsand template create --snapshot <snapshot-id> --name node-tools
   ```

6. 从模板创建沙箱。沙箱的磁盘容量不得小于快照的磁盘容量。

   ```sh
   delino ownsand sandbox create --template <template-id> --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 8h
   ```

之后，您可以删除最初的沙箱。快照会保留。

在控制台中，打开沙箱，选择**创建快照**。然后打开**快照**。每个已就绪的快照都有**导出**、**创建模板**和**删除**操作。模板会显示在**模板**列表中，也可在**创建沙箱**表单中选择作为来源。

## 快照包含的内容 {#contents}

- 快照包含整个磁盘的内容。从快照创建的新沙箱会从磁盘启动，就像给计算机开机一样，因此启动时没有任何正在运行的程序。
- Linux 沙箱的 `/tmp`、`/run` 和 `/dev/shm` 位于内存中，因此重新启动后，这些目录中的文件不会保留。
- 设备复制磁盘时，正在运行的沙箱会短暂暂停，随后继续运行。在 `OUTBOUND` 模式的 Linux 设备上，仅包含磁盘的快照会通过 `ownsand-guest` 执行尽力同步并冻结客户机根文件系统；这需要带有兼容客户机辅助程序的 Linux 镜像，否则捕获会以 `FAILED_PRECONDITION` 失败。程序尚未写入磁盘的文件仍可能不会包含在快照中。对于数据库，为了保证应用级一致性，请先停止数据库程序。
- 您可以为正在运行或已暂停的沙箱创建快照。

### 内存状态

对于在 Linux 设备或 Mac 上运行且网络模式为 `none` 的沙箱，快照还可以包含内存内容。这样，新沙箱就能继续运行原来的程序。必须满足以下所有条件：

- 新沙箱在创建快照的设备上运行。
- 新沙箱的 vCPU 数量、内存和磁盘容量与快照相同，且网络模式为 `none`。
- 设备的虚拟机监控程序能够读取保存的内存内容。

如果有任何一项条件不满足，OwnSand 就会以正常方式从磁盘启动沙箱。沙箱的 `restore_path` 字段会显示实际采用的恢复方式：`SANDBOX_RESTORE_PATH_MEMORY_STATE` 或 `SANDBOX_RESTORE_PATH_DISK_COLD_BOOT`。

**警告：** 内存中可能包含运行过的程序所使用的密码和密钥。请将此类快照视为机密信息。

## 本地快照和已导出的快照 {#export}

新快照保存在创建它的设备上。只有该设备可以从此快照创建沙箱。如果需要在其他设备上使用快照，请将其导出。OwnSand 随后会在 Delino 的云存储中保存一份副本。

1. 在控制台中，打开**快照**，选择**导出**。如果使用 CLI，请运行：

   ```sh
   delino ownsand snapshot export <snapshot-id>
   ```

2. 等待控制台显示**已导出**。在 CLI 中，`export_state` 的值为 `SNAPSHOT_EXPORT_STATE_EXPORTED`。
3. 从快照或其模板创建沙箱。如果所选设备上没有副本，设备会先下载快照。下载期间，沙箱保持正在创建状态。下载必须在 2 小时内完成；如果沙箱设有最大 TTL，还必须在最大 TTL 到期前完成。

| 导出状态               | 含义                                                              |
| ---------------------- | ----------------------------------------------------------------- |
| **仅保存在所在设备上** | 快照仅保存在本地                                                  |
| **正在导出**           | 设备正在上传快照                                                  |
| **已导出**             | 副本已完整保存                                                    |
| **导出失败**           | 上传已中断，例如因设备离线或导出在 7 天内未完成而中断。请重新导出 |

导出前，请注意以下几点：

- 已导出的快照只能在操作系统和架构均与原设备相同的设备上运行。macOS 快照还需要一台支持其硬件型号的 Mac。
- 导出大小等于磁盘的全部容量，而不仅是已用空间。磁盘容量为 20 GiB 的沙箱，其快照至少占用 20 GiB 的存储空间。在删除快照之前，您需要支付[存储费用](/zh-Hans/guide/accounts-billing/prices)，且每次导出至少按 24 小时计费。对于要导出的模板，请使用容量较小的磁盘。
- 导出或下载期间，设备需要有足够的可用磁盘空间来存放临时副本。
- 未完成的快照导出会在 7 天后自动失败，OwnSand 会清理已上传的分片。
- 移除设备后，已导出的快照仍会保留。本地快照则会随设备一同丢失。

您无法只删除已导出的副本，请删除整个快照。

## 删除快照和模板 {#delete}

```sh
delino ownsand template delete <template-id>
delino ownsand snapshot delete <snapshot-id>
```

- 如果有模板正在使用某个快照，则无法删除该快照。请先删除模板。
- 如果有活动预热池正在使用某个快照或模板，则无法删除它（`an active warm pool references this source`）。请先删除预热池。
- 删除模板会保留其快照。
- 从该快照创建的沙箱会继续运行。
- 如果存有副本的设备处于离线状态，设备会在重新连接后删除该副本。

OwnSand 不会自动删除旧快照。快照会占用设备的磁盘空间，但不计入设备的磁盘限额。

## 更新模板

您无法修改模板或其名称。请改为从模板创建沙箱，修改沙箱，然后创建新的快照和模板。模板名称在组织内必须唯一，长度不得超过 100 字节，因此请使用新名称，例如 `node-tools-2`。请将新的 ID 提供给使用该模板 ID 的程序。

## 后续步骤

- [沙箱](/zh-Hans/guide/ownsand/sandboxes)：所有创建选项。
- [SandRun](/zh-Hans/guide/sandrun)：为运行器使用模板。
