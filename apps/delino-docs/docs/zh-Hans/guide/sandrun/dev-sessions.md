# 开发会话

开发会话是供单个用户使用的沙箱。您把工作文件复制进去，在另一个系统上运行构建和测试，然后下载结果。例如，您可以在 Linux 计算机上测试 macOS 构建。

您可以通过 [CLI](/zh-Hans/guide/sandrun/cli)、供编程智能体使用的 [MCP 服务器](/zh-Hans/guide/sandrun/mcp) 或 [Go SDK](/zh-Hans/guide/sandrun/go-sdk) 使用开发会话。在控制台中，您可以查看会话列表，以及暂停、恢复和删除会话，但无法查看命令、输出或文件。

SandRun 开发会话将继续提供兼容性支持。对于新的开发工作流，请直接使用 [OwnSand 沙箱](/zh-Hans/guide/ownsand/sandboxes)、[SandCrew 会话](/zh-Hans/guide/sandcrew)或 [SandFlow 工作流](/zh-Hans/guide/sandflow)。

## 开始之前

- 管理员必须创建一个工作负载类型为**开发会话**的运行器配置。其镜像必须包含项目所需的工具。请参阅[运行器配置](/zh-Hans/guide/sandrun/profiles)和[运行器镜像](/zh-Hans/guide/sandrun/images)。
- 您需要 Delino CLI 和个人 API 密钥。[快速入门](/zh-Hans/guide/sandrun/quickstart)介绍了如何获取这两者。
- 使用 `sync` 需要在计算机上安装 `git`，并且要有一个位于 Git 仓库中的目录。

以下示例使用 `macos-dev` 配置，工作区路径为 `/Users/Shared/work`。

## 创建会话

```sh
delino sandrun session profiles
delino sandrun session create --label "fix login" --wait 10m macos-dev
```

`session profiles` 列出各个配置及其系统、资源、工作区路径和时间限制。`session create` 输出会话信息，包括 `dev_session_id` 和会话状态。

- 不使用 `--wait` 时，命令会立即返回，此时会话通常仍在排队。
- 使用 `--wait` 时，命令会在会话开始运行、结束或达到指定等待时间时返回。如果此时会话未运行，命令会以退出码 `1` 退出。仍在等待的会话会保留在队列中。要再次等待，请运行 `delino sandrun session wait --timeout 10m <session-id>`。
- 标签仅用于显示，最多可包含 100 个字符。
- 如果要在连接中断等情况下重试而不重复创建会话，请在首次尝试和每次重试时通过 `--client-request-id` 传入同一个 UUID v7。ID、配置和标签均相同的重试会返回最初创建的会话。如果将该 ID 用于不同的配置或标签，SandRun 会拒绝请求。

会话有以下几种状态：

| 状态            | 含义                                                                       |
| --------------- | -------------------------------------------------------------------------- |
| `queued`        | 会话正在等待设备有可用容量。                                               |
| `starting`      | SandRun 正在准备沙箱。                                                     |
| `running`       | 您可以运行命令和复制文件。                                                 |
| `pausing`       | SandRun 正在暂停会话。                                                     |
| `paused`        | 会话已暂停。文件和进程会保留，但您无法运行命令或复制文件。                 |
| `resume-queued` | 您已恢复会话，会话正在等待其设备能够继续运行它。                           |
| `resuming`      | 会话正在恢复运行。                                                         |
| `ended`         | 您删除了会话，或会话已达到时间限制。                                       |
| `canceled`      | 会话在启动前被删除，或其配置文件已被移除。                                 |
| `expired`       | 会话的等待时间已超过最长排队等待时间。                                     |
| `failed`        | 沙箱无法启动、没有设备能够运行该配置、已暂停的会话无法还原，或沙箱已丢失。 |

`delino sandrun session get <session-id>` 以 `REQUEST_STATE_RUNNING` 这样的格式显示状态。对于已结束的会话，`end_reason` 会给出结束原因。[队列与运行器](/zh-Hans/guide/sandrun/queue)介绍了所有可能的原因。

## 将文件复制到会话中

打开仓库并运行：

```sh
delino sandrun session sync <session-id>
```

要复制其他目录，请在会话 ID 后添加该目录的路径。目录内容会复制到配置指定的工作区路径。每个会话只使用一个本地目录：如果您复制第二个目录，`sync` 会删除第一个目录中的文件。

SandRun 会复制 Git 跟踪的文件，以及 Git 未忽略的未跟踪文件。下一次运行 `sync` 时，只会发送更改。

| 项目                                        | sync 的处理方式                                 |
| ------------------------------------------- | ----------------------------------------------- |
| 已更改和新增的文件                          | 复制这些文件，无需先提交。                      |
| 您在本地删除的文件                          | 从工作区中删除这些文件。                        |
| 被忽略的文件，例如 `.env` 或 `node_modules` | 不复制。                                        |
| `.git` 目录                                 | 不复制，因此工作区中的 Git 命令找不到您的仓库。 |
| 子模块和嵌套仓库                            | 跳过并发出警告。必须通过会话中的脚本下载它们。  |
| 命令在工作区中创建的文件                    | 保留这些文件，例如构建输出。                    |
| 复制后被命令更改的文件                      | 在您更改本地文件之前，不会恢复这些文件。        |
| 符号链接                                    | 创建链接。                                      |
| 可执行权限                                  | 保留该权限。                                    |

单次 `sync` 的限制：每个有更改的文件最大为 100 MiB，所有有更改的文件合计最大为 2 GiB。如果文件过大，`sync` 不会复制任何内容，并会列出该文件。

macOS 客户机不区分仅大小写不同的名称。如果两个路径在客户机上会重名，`sync` 会在开始复制前停止。

一个会话中一次只能运行一个 `sync`。如果您中断了 `sync`，而下一次同步时提示存在锁，请运行 `delino sandrun session sync --force <session-id>`。仅在没有其他 `sync` 正在运行时执行此操作。

## 运行命令

将命令写在 `--` 之后：

```sh
delino sandrun session exec <session-id> -- make test
```

命令在工作区中启动。输出会发送到您的终端，CLI 会以该命令的退出码退出。

| 选项                | 作用                                                                    |
| ------------------- | ----------------------------------------------------------------------- |
| `--cwd <directory>` | 在其他目录中启动命令：可使用绝对路径或工作区内的路径。                  |
| `--env KEY=VALUE`   | 设置环境变量。此选项可多次使用。                                        |
| `--timeout 10m`     | 在指定时间后停止命令。CLI 随后以退出码 `124` 退出。默认不限制运行时间。 |

SandRun 直接启动程序，不使用 shell。要使用管道、变量或运行多条命令，请启动 shell：

```sh
delino sandrun session exec <session-id> -- sh -c 'cd web && npm ci && npm test 2>&1 | tail -n 50'
```

注意事项：

- 在 Linux 和 macOS 客户机中，命令以 `root` 身份运行。
- 命令不接收标准输入。要求输入的程序无法工作，因此请使用它们的非交互选项，例如 `--yes`。
- **警告：** 计算机上的其他用户可以在进程列表中看到 `--env` 的值。[MCP 服务器](/zh-Hans/guide/sandrun/mcp)可以传递变量而没有此风险。
- 命令、变量和目录的大小合计不得超过 256 KiB。

### 长时间运行的命令

命令不依赖于您的终端。当您按下 Ctrl-C 或连接中断时，命令会继续在沙箱中运行。按下 Ctrl-C 后，CLI 会输出用于重新连接到输出的命令：

```text
error: interrupted. Detached from the output stream after the command started. Continue with: delino sandrun session attach <session-id> <exec-id> --stdout-offset 5120 --stderr-offset 0
```

`attach` 从指定位置开始显示输出，并以该命令的退出码退出。沙箱分别保留标准输出和标准错误的最后 8 MiB 内容，直到命令结束 10 分钟后。如果部分内容已不可用，CLI 会输出警告并以退出码 `255` 退出。

要停止命令，请使用 `--timeout`，通过另一个 `exec` 停止进程，或删除会话。

## 下载结果

```sh
delino sandrun session download <session-id> dist ./dist-macos
```

第一个路径位于客户机上，可以是绝对路径或工作区内的路径。第二个路径位于您的计算机上。您可以下载文件或目录。客户机目录中的内容会成为本地目录的内容。

**警告：** 如果本地路径已存在，下载操作会替换它。本地目录会被完全替换，而不是合并。

下载目录时，SandRun 会保留工作文件和 Git 历史记录，并移除客户机上的 Git 设置和钩子。命令在更改 Git 目录时会发出警告。客户机上的远程仓库 URL 和分支跟踪设置会被移除。您无法直接下载 Git 配置文件或钩子所在的路径。

每个文件最大为 500 MiB，总大小不得超过 2 GiB。要下载更多内容，请在会话中压缩或拆分文件。

## 暂停和恢复会话

```sh
delino sandrun session pause <session-id>
```

暂停会保留会话中的文件和正在运行的命令。恢复会话后，命令会继续运行：

```sh
delino sandrun session resume <session-id>
delino sandrun session wait --timeout 10m <session-id>
```

在控制台中，请在**开发会话**页面上选择**暂停**或**恢复**。只有会话所有者可以暂停和恢复会话。

- 这两个命令都会立即返回。会话状态为 `paused` 时，您才能恢复会话。
- 恢复的会话会按照其配置的优先级和最长排队时间排队等待，并且只能在保存其沙箱的设备上继续运行。
- 如果在此之前达到最长排队时间，会话会重新变为 `paused`，您可以再次运行 `resume`。会话处于 `paused` 状态时，`wait` 不会结束，因此请设置 `--timeout`。
- 会话暂停期间，**空闲 TTL**停止计时，但**最大 TTL**会继续计时。
- 已暂停的会话仍计入每位用户的会话上限。在设备代理程序的默认设置下，它还会继续占用设备的 vCPU 和内存，并且在设备或代理程序重启后会丢失。请参阅 [OwnSand 中的暂停和恢复](/zh-Hans/guide/ownsand/sandboxes#pause)。

## 删除会话

```sh
delino sandrun session delete <session-id>
```

这会删除会话中的所有文件，并停止所有正在运行的命令。您也可以在控制台的**开发会话**页面上选择**删除**。

如果您不删除会话，OwnSand 会在达到配置中的以下任一限制时删除会话：

- **空闲 TTL**：在此期间没有命令运行，也没有人复制文件
- **最大 TTL**：从沙箱创建时开始计算，即使有命令正在运行或会话已暂停也会生效。配置也可以不设最大 TTL

关闭终端不会结束会话。要查看您的会话，请运行 `delino sandrun session list`。您无法延长会话的时间限制。

## 谁可以使用会话

| 操作                           | 会话所有者 | 组织所有者和管理员 | 其他成员 |
| ------------------------------ | ---------- | ------------------ | -------- |
| 运行命令、复制和下载文件       | 是         | 否                 | 否       |
| 暂停和恢复会话                 | 是         | 否                 | 否       |
| 查看会话及其标签、状态和所有者 | 是         | 是                 | 是       |
| 删除会话                       | 是         | 是                 | 否       |

`delino sandrun session list --all` 显示所有成员的会话。管理员可以在**设置**中限制每个用户的会话数量。达到上限后，`session create` 会失败，并显示 `the per-user dev session limit of the organization is reached`。

## 示例：在 Mac 上测试 Linux 构建

此 Bash 脚本会创建会话、运行测试、下载报告，并且无论执行结果如何，最后都会删除会话。它需要 `jq`。

```bash
#!/usr/bin/env bash
set -euo pipefail

session=$(delino sandrun session create --output json --label "$(whoami) tests" linux-dev | jq -r .dev_session_id)
trap 'delino sandrun session delete "$session" >/dev/null' EXIT

delino sandrun session wait --timeout 15m "$session" >/dev/null
delino sandrun session sync "$session"

status=0
delino sandrun session exec --timeout 30m "$session" -- make test || status=$?
delino sandrun session download "$session" reports ./reports-linux
exit "$status"
```

## 后续步骤

- [MCP 服务器](/zh-Hans/guide/sandrun/mcp)为编程智能体提供相同的功能。
- [CLI 参考](/zh-Hans/guide/sandrun/cli)列出了所有退出码和 JSON 输出。
