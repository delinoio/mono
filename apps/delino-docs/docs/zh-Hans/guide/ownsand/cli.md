# 命令行工具

使用 `delino ownsand` 命令可以在终端、脚本或 CI 作业中创建和使用沙箱。

## 安装 {#install}

1. 从最新的 [Delino CLI 发行版](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)下载适用于您所用系统的文件以及 `SHA256SUMS`。

   | 系统    | 文件                                                   |
   | ------- | ------------------------------------------------------ |
   | Linux   | `delino-linux-amd64`、`delino-linux-arm64`             |
   | macOS   | `delino-darwin-arm64`、`delino-darwin-amd64`           |
   | Windows | `delino-windows-amd64.exe`、`delino-windows-arm64.exe` |

2. 将文件的哈希值与 `SHA256SUMS` 中的对应条目进行比较。在 Linux 上，运行 `sha256sum --check --ignore-missing SHA256SUMS`。在 macOS 上，运行 `shasum -a 256 <file>`。
3. 将文件命名为 `delino` 并放到 `PATH` 中的某个目录下。在 Linux 和 macOS 上：

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
   ```

4. 运行 `delino ownsand help`。该命令会打印命令列表。

同一个文件还包含 [SandRun](/zh-Hans/guide/sandrun/cli)、[SandCrew](/zh-Hans/guide/sandcrew) 和 [SandFlow](/zh-Hans/guide/sandflow) 命令，以及 `delino mcp`、`delino whoami` 和 `delino version` 等共享命令。CLI 不会自动更新。如需更新，请安装较新版本的文件。

## 登录 {#sign-in}

CLI 使用组织或个人的 [API 密钥](/zh-Hans/guide/ownsand/organizations#api-keys)：

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
delino ownsand device list
```

最后一条命令会显示组织的设备。在 PowerShell 7 中：

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
delino ownsand device list
```

部分命令需要已登录的用户，会以 `permission_denied` 拒绝 API 密钥。下表将这些命令标记为**用户**。CLI 提供了 `delino login` 命令用于登录，但需要设置 `DELINO_LOGTO_ENDPOINT` 和 `DELINO_LOGTO_APP_ID`，而 Delino 在此版本中未公布这两项设置的值。请使用控制台执行这些任务。

## 命令 {#commands}

每条命令都支持 `--help`。请使用 CLI 和控制台显示的完整 ID。

### 沙箱和文件

| 命令                                                    | 选项                                                                                |
| ------------------------------------------------------- | ----------------------------------------------------------------------------------- |
| `delino ownsand sandbox create`                         | 参见[创建选项](/zh-Hans/guide/ownsand/sandboxes#options)。`--wait`（默认为 `true`） |
| `delino ownsand sandbox list`                           | `--device`、`--state`、`--include-ended`、`--page-size`、`--page-token`             |
| `delino ownsand sandbox get <sandbox-id>`               |                                                                                     |
| `delino ownsand sandbox pause <sandbox-id>`             |                                                                                     |
| `delino ownsand sandbox resume <sandbox-id>`            |                                                                                     |
| `delino ownsand sandbox delete <sandbox-id>`            |                                                                                     |
| `delino ownsand sandbox exec <sandbox-id> -- <command>` | `--env`、`--cwd`、`--timeout`、`--binary`                                           |
| `delino ownsand file read <sandbox-id> <path>`          | `--to`（默认为标准输出）                                                            |
| `delino ownsand file write <sandbox-id> <path>`         | `--from`（默认为标准输入）、`--mode`（默认为 `0644`）                               |

`sandbox list` 的 `--state` 可取值为 `queued`、`creating`、`running`、`paused`、`deleting`、`deleted`、`failed` 或 `unreachable`。[命令和文件](/zh-Hans/guide/ownsand/commands-and-files)介绍了 `exec` 和 `file` 的用法。

### 预热池

| 命令                                        | 选项                                                                                                                                                    |
| ------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand pool create`                | `--name`（必填）、`--target-count`（`0` 至 `50`，必填）及除 `--priority` 和 `--max-queue-wait` 外的[创建选项](/zh-Hans/guide/ownsand/sandboxes#options) |
| `delino ownsand pool list`                  | `--page-size`、`--page-token`                                                                                                                           |
| `delino ownsand pool get <warm-pool-id>`    |                                                                                                                                                         |
| `delino ownsand pool update <warm-pool-id>` | `--target-count`、`--idle-ttl`、`--max-ttl`、`--clear-max-ttl`、`--label`、`--clear-labels`                                                             |
| `delino ownsand pool delete <warm-pool-id>` |                                                                                                                                                         |

### 快照和模板

| 命令                                           | 选项                                                   |
| ---------------------------------------------- | ------------------------------------------------------ |
| `delino ownsand snapshot create <sandbox-id>`  |                                                        |
| `delino ownsand snapshot list`                 | `--sandbox`、`--device`、`--page-size`、`--page-token` |
| `delino ownsand snapshot get <snapshot-id>`    |                                                        |
| `delino ownsand snapshot export <snapshot-id>` |                                                        |
| `delino ownsand snapshot delete <snapshot-id>` |                                                        |
| `delino ownsand template create`               | `--snapshot`（必填）、`--name`（必填）                 |
| `delino ownsand template list`                 | `--page-size`、`--page-token`                          |
| `delino ownsand template delete <template-id>` |                                                        |

### 设备

| 命令                                                | 访问方式 | 选项                                                                                                                       |
| --------------------------------------------------- | -------- | -------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand device list`                        | API 密钥 | `--state`（`online`、`offline` 或 `removed`）、`--page-size`、`--page-token`                                               |
| `delino ownsand device get <device-id>`             | API 密钥 |                                                                                                                            |
| `delino ownsand device set-limits <device-id>`      | 用户     | `--vcpu`、`--memory`（MiB）和 `--disk`（GiB）为必填项。省略 `--vcpu-overcommit`（100 至 400，步长为 25）时，将保留其当前值 |
| `delino ownsand device remove <device-id>`          | 用户     |                                                                                                                            |
| `delino ownsand enrollment-token create`            | 用户     | `--ttl`（默认为 `1h`，最长为 `24h`）                                                                                       |
| `delino ownsand enrollment-token list`              | 用户     | `--page-size`、`--page-token`                                                                                              |
| `delino ownsand enrollment-token revoke <token-id>` | 用户     |                                                                                                                            |
| `delino ownsand agent-version get`                  | API 密钥 |                                                                                                                            |
| `delino ownsand agent-version set`                  | 用户     | `--mode`（`follow-default`、`pin` 或 `hold`）、`--version`（仅与 `pin` 配合使用）                                          |

`device get --output json` 会显示设备的虚拟机监控程序检查结果及其详细信息。

### 组织

请在 [Delino Console](https://console.delino.io) 的**设置** → **成员**中管理团队成员。只有所有者可以指定管理员或转让所有权。管理员可以移除普通成员。 所有者拥有所有产品的管理权限。对于包括组织管理员在内的其他成员，所有者需在**设置** → **权限**中逐个授予产品访问权限。

| 命令                                                           | 访问方式 | 选项                                                               |
| -------------------------------------------------------------- | -------- | ------------------------------------------------------------------ |
| `delino ownsand billing status`                                | API 密钥 | 使用 API 密钥时，不显示余额和用量                                  |
| `delino ownsand org list`                                      | 用户     | `--page-size`、`--page-token`                                      |
| `delino ownsand org get`                                       | 用户     |                                                                    |
| `delino ownsand api-key create`                                | 用户     | `--name`（必填）。仅限组织 API 密钥（所有者或管理员）              |
| `delino ownsand api-key list`                                  | 用户     | `--page-size`、`--page-token`。仅限组织 API 密钥（所有者或管理员） |
| `delino ownsand api-key revoke <api-key-id>`                   | 用户     | 仅限组织 API 密钥（所有者或管理员）                                |
| `delino login`、`delino logout`、`delino whoami`、`delino mcp` |          | 共享 CLI 命令；参见[登录](#sign-in)                                |

`api-key` 子命令仅管理组织 API 密钥。如需管理个人 API 密钥，请使用控制台。

**警告：** `delete`、`remove` 和 `revoke` 命令不会要求确认。

## 全局选项和变量 {#global-flags}

| 选项                  | 变量                | 默认值                          | 含义                                                                                                     |
| --------------------- | ------------------- | ------------------------------- | -------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | 无                              | API 密钥。没有对应的命令行选项                                                                           |
| `--org <id>`          | `OWNSAND_ORG`       | 无                              | 组织 ID                                                                                                  |
| `--output text\|json` |                     | `text`                          | 输出格式                                                                                                 |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`、`peer-to-peer` 或 `relay`。参见[直连和中继](/zh-Hans/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | 关闭                            | 将诊断信息写入标准错误                                                                                   |
| `--no-color`          | `NO_COLOR`          | 开启彩色输出                    | 关闭彩色输出                                                                                             |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | OwnSand API 的地址                                                                                       |

命令行选项的优先级高于对应的变量。`--verbose` 输出的诊断信息不包含凭据、命令、输出或文件内容。

## 脚本中的输出 {#scripts}

- 使用 `--output json` 时，CLI 会输出一个 JSON 对象。`sandbox exec` 例外：它为每个事件[按行输出 JSON 对象](/zh-Hans/guide/ownsand/commands-and-files#run-a-command)，每行一个，最后一行是结果（`exited`、`failed`、`sandbox_ended` 或 `data_path_error`）。字段名采用 `sandbox_id` 这样的形式，状态采用 `SANDBOX_STATE_RUNNING` 这样的形式，`memory_mib` 等大整数以字符串形式表示。
- 列表默认最多包含 50 个条目，使用 `--page-size` 可将上限提高到 200 个。如果还有更多条目，JSON 中会包含 `next_page_token` 字段。在文本格式下，CLI 会打印 `More results: pass --page-token <token>`。将此值传给 `--page-token` 即可。
- 结果写入标准输出。消息和错误写入标准错误。

以下示例会删除列表第一页中所有带有 `owner=ci` 标签且正在运行的沙箱：

```bash
delino ownsand sandbox list --state running --page-size 200 --output json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do delino ownsand sandbox delete "$id" </dev/null; done
```

### 退出状态码

| 状态码 | 含义                                 |
| ------ | ------------------------------------ |
| `0`    | 成功                                 |
| `1`    | 操作失败。标准错误中的消息会说明原因 |
| `2`    | 命令或选项不正确。CLI 未发送任何请求 |
| `130`  | 您按下了 Ctrl+C                      |

`sandbox exec` 有[自己的退出状态码](/zh-Hans/guide/ownsand/commands-and-files#exit-status)。

## 后续步骤

- [沙箱](/zh-Hans/guide/ownsand/sandboxes)：创建选项和状态。
- [故障排除](/zh-Hans/guide/ownsand/troubleshooting)：错误消息。
