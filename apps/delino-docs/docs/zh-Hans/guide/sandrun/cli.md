# CLI 参考

通过 `delino sandrun` 命令，您可以在终端或脚本中使用开发会话。Delino CLI 还包含供编程智能体使用的 [MCP 服务器](/zh-Hans/guide/sandrun/mcp)。

## 安装和更新

从 [Delino CLI 发布页面](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)下载适用于您所用系统的文件。该文件还包含 [OwnSand](/zh-Hans/guide/ownsand/cli)、[SandCrew](/zh-Hans/guide/sandcrew) 和 [SandFlow](/zh-Hans/guide/sandflow) 命令。

| 系统    | 文件                                                   |
| ------- | ------------------------------------------------------ |
| Linux   | `delino-linux-amd64`、`delino-linux-arm64`             |
| macOS   | `delino-darwin-amd64`、`delino-darwin-arm64`           |
| Windows | `delino-windows-amd64.exe`、`delino-windows-arm64.exe` |

每个发行版还包含 `SHA256SUMS`。在 Linux 上，在下载文件所在的目录中校验文件：

```sh
sha256sum --ignore-missing -c SHA256SUMS
```

在 macOS 上，使用 `shasum -a 256 --ignore-missing -c SHA256SUMS`。

然后安装文件。在 Linux 和 macOS 上，执行以下命令：

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
```

CLI 不会自动更新。要更新 CLI，请安装较新版本的文件。要卸载 CLI，请删除该文件和配置目录。

## 身份验证

CLI 需要在环境变量 `SANDRUN_API_KEY` 中设置[个人 API 密钥](/zh-Hans/guide/sandrun/organization)。由于计算机上的其他用户可以查看命令行，因此 CLI 不提供用于指定密钥的标志。

个人 API 密钥仅适用于 `delino sandrun session` 和 `delino mcp`。所有其他读取或更改数据的命令都需要通过 `delino login` 登录。登录需要应用程序 ID，而 Delino 在此版本中未公开该 ID，因此 `delino login` 会停止运行并显示以下错误：

```text
error: logto: the tenant endpoint and the application ID are required (DELINO_LOGTO_ENDPOINT and DELINO_LOGTO_APP_ID)
```

请使用[控制台](https://console.delino.io/products/sandrun)执行以下任务：

| 命令                          | 控制台页面                        |
| ----------------------------- | --------------------------------- |
| `org list`                    | 组织切换菜单和**设置** → **成员** |
| `org-settings`                | **SandRun** → **设置**            |
| `github`                      | **集成**                          |
| `profile`                     | **运行器配置**                    |
| `request`、`runner`、`status` | **请求**、**运行器**、**概览**    |
| `api-key`                     | **API 密钥**                      |

## 选择组织

请在 **OwnSand** → **设置**中复制组织 ID。SandRun 使用同一个 ID。网址中的组织名称是短名称，并非 ID。

CLI 按以下顺序使用第一个可用的值：

1. 标志 `--org <organization-id>`
2. 环境变量 `SANDRUN_ORG`
3. `delino sandrun org use <organization-id>` 保存的 ID

使用 API 密钥时，请选择创建该密钥的组织。如果选择其他组织，CLI 会显示 `not_found: organization not found`。

## 全局标志

| 标志                  | 作用                                                          |
| --------------------- | ------------------------------------------------------------- |
| `--org <id>`          | 选择组织。                                                    |
| `--output text\|json` | 选择输出格式。默认值为 `text`。                               |
| `--no-color`          | 关闭彩色输出。                                                |
| `--verbose`           | 将调试日志写入标准错误。                                      |
| `--api-url <url>`     | 使用其他 API 地址。默认值为 `https://sandrun.api.delino.io`。 |

全局标志可以写在命令之前或之后。如果命令包含 `--` 分隔符，请将全局标志写在分隔符之前。

## 会话命令

| 命令                                                                        | 功能                                          |
| --------------------------------------------------------------------------- | --------------------------------------------- |
| `delino sandrun session profiles`                                           | 列出可用于开发会话的运行器配置。              |
| `delino sandrun session create [flags] <profile-name>`                      | 创建会话并输出会话信息。                      |
| `delino sandrun session wait [flags] <session-id>`                          | 等待会话开始运行或结束。                      |
| `delino sandrun session list [flags]`                                       | 列出您尚未结束的会话。                        |
| `delino sandrun session get <session-id>`                                   | 输出单个会话的信息。                          |
| `delino sandrun session sync [flags] <session-id> [<local-dir>]`            | 将 Git 工作树复制到工作区。默认使用当前目录。 |
| `delino sandrun session exec [flags] <session-id> -- <command> [arguments]` | 运行命令。                                    |
| `delino sandrun session attach [flags] <session-id> <exec-id>`              | 显示由 `exec` 启动的命令的输出和执行结果。    |
| `delino sandrun session download <session-id> <guest-path> <local-path>`    | 将文件或目录复制到您的计算机。                |
| `delino sandrun session pause <session-id>`                                 | 暂停会话。                                    |
| `delino sandrun session resume <session-id>`                                | 将已暂停的会话加入队列以继续运行。            |
| `delino sandrun session delete <session-id>`                                | 删除会话，如果会话仍在等待，则将其取消。      |

| 命令     | 标志                         | 默认值 | 作用                           |
| -------- | ---------------------------- | ------ | ------------------------------ |
| `create` | `--label <text>`             | —      | 显示名称，最多 100 个字符      |
| `create` | `--client-request-id <uuid>` | —      | 使重试返回同一会话的 UUID v7   |
| `create` | `--wait <duration>`          | 不等待 | 等待会话开始运行或结束         |
| `wait`   | `--timeout <duration>`       | 不限   | 在指定时间后停止等待           |
| `list`   | `--all`                      | 关闭   | 包含其他成员的会话             |
| `list`   | `--include-ended`            | 关闭   | 包含已结束的会话               |
| `sync`   | `--force`                    | 关闭   | 移除已停止的 `sync` 留下的锁   |
| `exec`   | `--cwd <directory>`          | 工作区 | 命令的工作目录                 |
| `exec`   | `--env KEY=VALUE`            | —      | 环境变量。可以多次使用此标志。 |
| `exec`   | `--timeout <duration>`       | 不限   | 在指定时间后停止命令           |
| `attach` | `--stdout-offset <bytes>`    | `0`    | 要显示的标准输出的起始字节     |
| `attach` | `--stderr-offset <bytes>`    | `0`    | 要显示的标准错误的起始字节     |

时长由数字和单位组成，例如 `30s`、`10m`、`2h` 或 `1h30m`。以天为单位时，请使用整数，例如 `2d`。

[开发会话](/zh-Hans/guide/sandrun/dev-sessions)介绍了如何使用这些命令。

## 其他命令

| 命令                                                | 功能                                                                                             |
| --------------------------------------------------- | ------------------------------------------------------------------------------------------------ |
| `delino mcp [--service <name>] [--pass-env <name>]` | 启动 [MCP 服务器](/zh-Hans/guide/sandrun/mcp)。                                                  |
| `delino mcp install claude-code\|codex\|opencode`   | 在所选客户端中注册 Delino MCP 服务器。                                                           |
| `delino sandrun org use <organization-id>`          | 保存默认组织。使用 API 密钥时，CLI 会直接保存 ID，不进行验证。                                   |
| `delino sandrun version`                            | 输出版本号。                                                                                     |
| `delino sandrun help`                               | 列出所有命令。要查看某个命令的标志，请使用 `--help`，例如 `delino sandrun session exec --help`。 |

## 环境变量

| 变量                | 用途                          |
| ------------------- | ----------------------------- |
| `SANDRUN_API_KEY`   | 个人 API 密钥                 |
| `SANDRUN_ORG`       | 组织 ID                       |
| `SANDRUN_API_URL`   | API 地址，与 `--api-url` 相同 |
| `DELINO_CONFIG_DIR` | 覆盖 Delino 共用的配置目录    |
| `NO_COLOR`          | 关闭彩色输出                  |

默认情况下，CLI 在 Linux 上将所选组织保存到 `~/.config/delino/sandrun/config.json`，在 macOS 上保存到 `~/Library/Application Support/delino/sandrun/config.json`，在 Windows 上保存到 `%AppData%\delino\sandrun\config.json`。如果设置了 `DELINO_CONFIG_DIR`，CLI 会将所选组织保存到 `$DELINO_CONFIG_DIR/sandrun/config.json`。CLI 不会保存 API 密钥。

## 退出码

| 退出码 | 含义                                     |
| ------ | ---------------------------------------- |
| `0`    | 成功                                     |
| `1`    | 操作失败，或等待结束时会话未处于运行状态 |
| `2`    | 命令行不正确                             |
| `130`  | 您中断了 `exec` 或 `attach`              |

在文本格式下，`session exec` 和 `session attach` 使用所执行命令的退出码或以下退出码之一退出：

| 退出码    | 含义                            |
| --------- | ------------------------------- |
| `124`     | 命令因 `--timeout` 超时而停止。 |
| `125`     | 会话在命令结束之前结束。        |
| `127`     | 命令无法启动，例如程序不存在。  |
| `128` + n | 信号 n 终止了命令。             |
| `255`     | 连接失败，或部分输出丢失。      |

命令本身也可能返回这些退出码。要在脚本中获取确切的执行结果，请使用 JSON 格式。

## JSON 输出

使用 `--output json` 时，每个命令都会将 JSON 输出到标准输出。错误以文本形式写入标准错误。

列表包含一个字段，其值为数组：

```sh
delino sandrun session list --output json | jq -r '.dev_sessions[] | "\(.dev_session_id) \(.state)"'
```

`session exec` 和 `session attach` 每行输出一个对象。在此格式下，出现 `stream_error` 或部分输出丢失时，CLI 以 `255` 退出；否则，在收到最终结果后以 `0` 退出。请读取 `exit_code` 以了解命令的执行结果。

```text
{"event":"started","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6"}
{"data":"ok\n","event":"stdout","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","offset":0}
{"event":"exited","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","exit_code":0,"incomplete":false,"stderr_offset":0,"stdout_offset":3,"timed_out":false}
```

| 事件               | 含义                                                             |
| ------------------ | ---------------------------------------------------------------- |
| `started`          | 命令已启动。                                                     |
| `stdout`、`stderr` | `data` 包含部分输出，`offset` 表示这部分输出的位置。             |
| `output_truncated` | 部分输出已不可用。                                               |
| `exited`           | 命令已结束，事件包含 `exit_code` 或 `signal`，以及 `timed_out`。 |
| `failed`           | 命令无法启动。`reason` 和 `message` 说明了原因。                 |
| `sandbox_ended`    | 会话在命令结束之前结束。                                         |
| `stream_error`     | 连接失败，但命令可能仍在运行。请使用 `attach` 并指定偏移量。     |
