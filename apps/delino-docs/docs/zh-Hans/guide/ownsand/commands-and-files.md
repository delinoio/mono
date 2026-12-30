# 命令和文件

您可以通过命令和文件操作来使用运行中的沙箱。本页介绍如何用 CLI 完成这些操作。[Go SDK](/zh-Hans/guide/ownsand/go-sdk) 也能做到同样的事。控制台不显示命令输出或文件。

要运行这些命令，需要在 `OWNSAND_API_KEY` 中设置 [API 密钥](/zh-Hans/guide/ownsand/organizations#api-keys)，并在 `OWNSAND_ORG` 中设置组织 ID。

## 运行命令 {#run-a-command}

```sh
delino ownsand sandbox exec <sandbox-id> -- uname -a
```

`--` 后面是要运行的程序及其参数。CLI 将命令的输出分别写入自身的标准输出和标准错误，并以命令的退出码退出。

即使沙箱已暂停，`sandbox exec` 也不会失败。它会在标准错误中提示沙箱已暂停，并等待您恢复沙箱。要停止等待，请按 Ctrl+C。暂停沙箱时已在运行的命令会在您恢复沙箱后继续运行，暂停期间 CLI 可能不显示任何消息。

OwnSand 不会启动 shell。要使用管道、变量或多条命令，请自行启动 shell：

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'cd /root && ls -l | wc -l'
```

在 Windows 沙箱中：

```sh
delino ownsand sandbox exec <sandbox-id> -- cmd /c "dir C:\ & whoami"
```

### 选项

| 标志                   | 默认值                   | 含义                                              |
| ---------------------- | ------------------------ | ------------------------------------------------- |
| `--env <name>=<value>` | 无                       | 命令的环境变量。可重复使用此标志                  |
| `--cwd <directory>`    | 客户机辅助程序所在的目录 | 工作目录。在 Linux 沙箱中，默认值为 `/`           |
| `--timeout <duration>` | 无限制                   | 在指定时间后停止命令，例如 `10m`                  |
| `--output json`        | `text`                   | 为每个事件输出一个 JSON 对象                      |
| `--binary`             | 关闭                     | 与 `--output json` 一起使用时，以 Base64 编码输出 |

将标志放在沙箱 ID 之前或紧接其后，且必须位于 `--` 之前。

在您的计算机上，其他有权查看进程列表的用户可以看到 `--env` 中的值。如需传递机密信息，请将其写入沙箱中权限模式为 `0600` 的文件，然后在命令中读取该文件。

### 命令的运行条件

- **用户：** Linux 和 macOS 沙箱中为 `root`，Windows 沙箱中为 `LocalSystem`。
- **环境：** 在 Linux 沙箱中，`PATH` 包含常用的系统目录，`HOME` 为 `/root`。如果映像中的访客辅助程序来自 0.4.3 或更早版本的代理，`HOME` 为 `/`。此时，对于在主目录中存放文件的程序，请使用 `--env HOME=/root`。
- **输入：** 命令没有标准输入，也没有终端。会向用户提问的程序无法正常运行。请使用程序提供的自动应答选项，例如 `apt-get install -y`。
- **大小：** 命令、环境变量和工作目录的总大小不能超过 256 KiB。较长的脚本请先写入文件。

### 长时间运行的命令

命令在设备上运行，不依赖于连接。如果连接中断，CLI 会重新连接并继续接收输出。

- Ctrl+C 只会终止 CLI。命令会继续在沙箱中运行。要停止命令，请使用 `--timeout`，或另行执行一条命令来停止其进程。
- CLI 无法重新连接到它之前启动的命令。SDK 支持此操作。
- 达到超时时间后，OwnSand 会请求 Linux 或 macOS 沙箱中的进程停止运行，并在 10 秒后强制终止这些进程。在 Windows 沙箱中，OwnSand 会立即终止这些进程。
- 为应对连接中断，设备会分别保留标准输出和标准错误的最后 8 MiB 数据。如果 CLI 未收到的输出超过此上限，则会显示 `warning: output was lost`。如果输出量较大，请将输出写入沙箱中的文件，然后读取该文件。

要启动一个在命令结束后仍继续运行的进程，请将其放到后台运行，并将输出重定向到文件：

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'nohup my-server > /var/log/my-server.log 2>&1 &'
```

### 退出状态 {#exit-status}

| 状态         | 含义                               |
| ------------ | ---------------------------------- |
| `0` 到 `255` | 命令的退出码                       |
| `124`        | 命令因超时而停止                   |
| `125`        | 沙箱在命令结束前终止               |
| `127`        | 命令无法启动，例如程序不存在       |
| `128` + n    | 信号 n 终止了命令                  |
| `130`        | 您按下了 Ctrl+C                    |
| `255`        | 连接失败或输出丢失。命令可能已运行 |

命令本身也可能使用这些退出码。要在脚本中明确判断结果，请使用 JSON 输出。

### JSON 输出

```sh
delino ownsand sandbox exec --output json <sandbox-id> -- /bin/sh -c 'echo hello; exit 3'
```

```json
{"event":"started","exec_id":"<exec-id>"}
{"event":"stdout","exec_id":"<exec-id>","offset":0,"data":"hello\n"}
{"event":"exited","exec_id":"<exec-id>","exit_code":3,"timed_out":false,"transport":"peer-to-peer"}
```

最后一行是执行结果：`exited`、`failed`、`sandbox_ended` 或 `data_path_error`。使用 `--output json` 时，只要获得完整结果，CLI 的退出状态就是 0，即使命令执行失败也是如此。请从最后一行读取 `exit_code`。如果连接失败或输出丢失，退出状态为 255。

## 复制文件 {#copy-files}

将文件复制到沙箱中：

```sh
delino ownsand file write <sandbox-id> /root/project.tar.gz --from project.tar.gz
```

从沙箱中复制文件：

```sh
delino ownsand file read <sandbox-id> /root/result.json --to result.json
```

如果不指定 `--from` 和 `--to`，CLI 会使用标准输入和标准输出：

```sh
tar -cz src | delino ownsand file write <sandbox-id> /root/src.tar.gz
delino ownsand sandbox exec <sandbox-id> -- tar -xzf /root/src.tar.gz -C /root
```

没有直接复制目录的命令。请像上例一样使用 `tar` 打包目录。

规则：

- 沙箱中的路径必须是绝对路径，例如 `/root/file` 或 `C:\work\file`。
- 父目录必须存在。请先运行命令创建父目录。
- `file write` 会替换现有文件。传输结束时，新内容会一次性生效，因此程序不会读到不完整的文件。如果传输中断，原文件会保留。
- `--mode` 用八进制数设置权限。默认值为 `0644`。对于机密信息，请使用 `--mode 0600`。Windows 沙箱会忽略此权限设置。
- `file read` 只能读取普通文件。沙箱会先创建一份文件的私有副本，因此您每次获取的都是内容一致的版本，但沙箱需要与文件大小相同的可用磁盘空间。
- `file read --to` 只会在传输完成后替换本地文件。

## 直连和中继 {#transport}

CLI 会先尝试与设备建立加密的直接连接。如果因网络限制而无法在约 10 秒内建立直连，CLI 会使用 Delino 的中继服务。中继服务只转发数据，不存储数据，但会[收费](/zh-Hans/guide/accounts-billing/prices)。

可通过 `--transport` 或环境变量 `OWNSAND_TRANSPORT` 更改此行为：

| 值             | 效果                               |
| -------------- | ---------------------------------- |
| `auto`         | 先尝试直连，再使用中继。这是默认值 |
| `peer-to-peer` | 仅使用直连。无法直连时，操作失败   |
| `relay`        | 仅使用中继                         |

要查看命令使用了哪种连接方式，请添加 `--verbose`，或查看 JSON 结果中的 `transport`。[网络](/zh-Hans/guide/ownsand/networking)介绍了直连所需的防火墙规则。

## 后续步骤

- [命令行工具](/zh-Hans/guide/ownsand/cli)：所有命令和变量。
- [Go SDK](/zh-Hans/guide/ownsand/go-sdk)：在程序中执行相同的操作。
