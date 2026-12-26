# 故障排查

查找你看到的状态或消息。[SandRun 控制台](https://sandrun.delino.io)的**请求**和**运行器**页面会显示失败任务的**结束原因**。[队列和运行器](/zh-Hans/guide/sandrun/queue)介绍了所有状态和原因。

## 设置

| 消息或问题                                                                                      | 原因和解决方法                                                                       |
| ----------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| `invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)`                    | 你输入了其他类型的密钥。请在 OwnSand 控制台中创建密钥，而不是在 SandRun 中创建。     |
| `invalid ownsand_api_key: OwnSand rejected the key`                                             | 密钥不正确或已被撤销。请创建新密钥。                                                 |
| `invalid ownsand_api_key: the key does not belong to OwnSand organization ...`                  | 组织 ID 和密钥属于不同的组织。                                                       |
| `another SandRun organization links this OwnSand organization`                                  | 一个 OwnSand 组织只能关联一个 SandRun 组织。请先解除另一项关联。                     |
| **调度已停止**                                                                                  | OwnSand 拒绝了已保存的 API 密钥。请[更换密钥](/zh-Hans/guide/sandrun/ownsand-link)。 |
| **设备池**中显示**无设备**                                                                      | OwnSand 组织中没有设备。请[添加设备](/zh-Hans/guide/ownsand/quickstart)。            |
| `invalid state: unknown, expired, already used or created by another user or organization; ...` | GitHub 安装链接已生成超过 10 分钟或已被使用。请再次选择**连接 GitHub**。             |
| `the installation is on a personal account; ...`                                                | 请在 GitHub 组织中安装该应用。                                                       |
| `the installation is linked to another SandRun organization`                                    | 请先在另一个 SandRun 组织中解除关联。                                                |
| `invalid source.ownsand_template_id: the linked OwnSand organization has no such template`      | 模板 ID 不正确，或者模板位于另一个 OwnSand 组织中。请输入模板 ID，而不是快照 ID。    |
| `a runner profile names this agent integration; delete the profile first`                       | 请先删除使用此智能体集成的运行器配置。                                               |

## 请求一直在排队

1. 如果控制台显示**调度已停止**，请更换 OwnSand API 密钥。
2. 在**概览**页面检查**设备池**。设备必须处于**在线**状态，且可用的 vCPU、内存和磁盘空间必须满足配置要求。并非由 SandRun 创建的沙箱也会占用资源。
3. 对于 macOS，请检查 Mac 上的 macOS 沙箱数量。上限为两个。使用 macOS 模板时，同一来源的沙箱只能同时运行一个，用于创建该模板的沙箱也计入其中。请参阅[运行器镜像](/zh-Hans/guide/sandrun/images)。
4. 如果运行器一直处于**创建中**状态，请检查 OwnSand 中的计费状态。如果没有可用余额或有效订阅，OwnSand 会拒绝创建新沙箱。解决[计费](/zh-Hans/guide/accounts-billing/non-payment)问题后，请求会继续执行。
5. 如果其他请求的优先级更高，请等待或更改配置中的优先级。更改仅对新请求生效。

## 没有符合条件的设备

即使设备处于空闲状态，也没有设备能运行此配置。常见原因如下：

- 配置所需的 vCPU、内存或磁盘空间超出了每台设备的资源上限。
- 你尚未在 OwnSand 中为设备设置资源上限。管理员设置资源上限之前，新设备无法运行任何沙箱。
- 客户机操作系统为 macOS，但没有配备 Apple 芯片的 Mac 具有 macOS 基础镜像。
- 模板来自未导出的快照，而存有该快照的设备已不在组织中可用。
- 模板的架构与设备的架构不同。

## 运行器启动失败

SandRun 已尝试三次。控制台不显示具体原因。请在 OwnSand 中使用相同的来源创建沙箱，并检查以下各项：

1. 镜像包含[此类任务所需的所有工具](/zh-Hans/guide/sandrun/images)。仅包含 BusyBox 的 Linux 基础镜像无法运行 GitHub Actions 作业或智能体会话。
2. 沙箱可以连接到互联网，并能从 `github.com`、`claude.ai`、`cursor.com` 或 `cli.devin.ai` 下载内容。
3. 配置中的磁盘容量不小于模板的磁盘容量，且有足够的空间存放运行器程序。
4. 对于开发会话，工作区路径不能指向现有文件。
5. 如果使用 OwnSand 模板，请确认该模板仍然存在。

## GitHub Actions

| 问题                                                                         | 原因和解决方法                                                                                                                                                     |
| ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| 作业在 GitHub 中排队，但 SandRun 中没有显示请求                              | 应用未安装到该仓库、`runs-on` 中包含一个 SandRun 标签和 `self-hosted` 以外的标签、没有使用此名称的配置，或者安装未处于**正常**状态。请修正问题，然后重新运行作业。 |
| 运行器处于**等待任务**状态，但作业仍在排队                                   | 运行器组不允许该仓库使用。请在 GitHub 组织设置中更改运行器组的设置。                                                                                               |
| 请求**已过期**，但作业仍在排队                                               | 请求等待时间过长。请在 GitHub 中取消作业并重新运行，或延长配置中的最长排队等待时间。                                                                               |
| 作业停止，GitHub 报告与运行器失去连接                                        | 请检查运行器的结束原因。如果是 `MAX_TTL_EXPIRED`，请延长最长生存时间。对于其他原因，请检查设备。                                                                   |
| 某个步骤失败并显示 `command not found`                                       | 镜像中没有该工具。请将其添加到[模板](/zh-Hans/guide/sandrun/images)中，或在作业中安装。                                                                            |
| 无法保存配置：`a previous runner profile still holds this GitHub label; ...` | 使用此名称的旧配置仍有运行器在运行。请等待该运行器结束后重试。                                                                                                     |

## 智能体会话

| 问题                                                             | 原因和解决方法                                                                                                         |
| ---------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| 会话没有对应的请求                                               | 集成没有运行器配置、OwnSand 关联无效、凭据无效，或者池或 Outpost 名称不正确。请检查这些设置，然后重新输入凭据。        |
| `invalid guest_os: no guest OS is verified for OPENAI_CODEX yet` | 此版本暂不支持 OpenAI Codex。                                                                                          |
| Claude Code 请求以**已过期**状态结束                             | 15 分钟内没有运行器就绪。请增加可用资源、提高优先级或设置预热沙箱数量。                                                |
| 会话已启动，但无法克隆仓库                                       | 镜像中没有用于访问该私有仓库的 Git 凭据。请参阅[智能体会话](/zh-Hans/guide/sandrun/agent-sessions)中对应供应商的部分。 |
| 会话期间显示**运行器已丢失**                                     | 沙箱达到了时间限制，或智能体程序已停止。请检查运行器的结束原因。                                                       |
| 无法删除集成                                                     | 仍有运行器配置在使用该集成，或仍有活动会话。                                                                           |

## CLI 和开发会话

| 消息                                                                               | 原因和解决方法                                                                                                                                        |
| ---------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'sandrun login' or set SANDRUN_API_KEY`                        | 当前终端中未设置 `SANDRUN_API_KEY` 变量。                                                                                                             |
| `logto: the tenant endpoint and the application ID are required ...`               | 此版本不支持 `sandrun login`。请使用 API 密钥。请参阅 [CLI 参考](/zh-Hans/guide/sandrun/cli)。                                                        |
| `unauthenticated: invalid personal API key`                                        | 密钥不正确、已过期或已被撤销。请创建新密钥。                                                                                                          |
| `permission_denied: a personal API key is accepted only on DevSessionService RPCs` | 该命令需要登录。请使用控制台。                                                                                                                        |
| `not_found: organization not found`                                                | 密钥属于另一个组织，或者你已不再是该组织的成员。请检查 `--org` 和 `SANDRUN_ORG`。                                                                     |
| `this command needs an organization: ...`                                          | 请运行 `sandrun org use <organization-id>`。                                                                                                          |
| `no dev session profile is named "..."`                                            | 请使用 `sandrun session profiles` 列出的名称。该列表不显示其他类型任务的配置。                                                                        |
| `the per-user dev session limit of the organization is reached`                    | 请删除不再需要的会话，或请管理员提高上限。                                                                                                            |
| `the dev session is not RUNNING`                                                   | 会话正在等待、正在启动、已暂停或已结束。请运行 `sandrun session get <session-id>`。要继续已暂停的会话，请运行 `sandrun session resume <session-id>`。 |
| `only the session owner can run commands and transfer files`                       | 你无法使用其他成员的会话。请创建自己的会话。                                                                                                          |
| `the command could not start (program-not-found): ...`                             | 镜像中没有该程序，或该程序不在 `PATH` 中。对于 Shell 命令，请使用 `sh -c`。                                                                           |
| `rate limit exceeded; retry in ... s`                                              | 使用 API 密钥的失败尝试次数过多。请检查密钥，稍等片刻后重试。                                                                                         |

## 同步和下载

| 消息                                                                     | 原因和解决方法                                                                          |
| ------------------------------------------------------------------------ | --------------------------------------------------------------------------------------- |
| `the local directory is not in a Git working tree`                       | `sync` 只能在 Git 仓库中使用。对于新目录，请运行 `git init`。无需提交文件。             |
| `sandrun: sync needs git on the local machine`                           | 请安装 Git，并确保它在 `PATH` 中。                                                      |
| `another sync runs in this dev session (the sync lock exists); ...`      | 请等待另一个 `sync` 完成。如果没有其他同步操作正在运行，请添加 `--force`。              |
| `sync limit exceeded (at most 100 MiB per file and 2 GiB in total): ...` | 请将该文件添加到 `.gitignore`，或在会话中使用命令下载该文件。                           |
| `paths differ only in case, and the guest file system ignores case: ...` | 请重命名其中一个文件。macOS 无法同时保存这两个文件。                                    |
| 工作区中缺少某个文件                                                     | Git 忽略了该文件，或该文件位于子模块中。`git status --ignored` 会显示被忽略的文件。     |
| `the guest path ... does not exist`                                      | 相对路径以工作区路径为起点。请使用 `sandrun session exec <session-id> -- ls` 检查文件。 |

## MCP 服务器

| 问题                                      | 原因和解决方法                                                                                                                                    |
| ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| 智能体找不到 `sandrun`                    | 请在 `command` 中使用程序的完整路径。                                                                                                             |
| 工具返回 `unauthenticated: not signed in` | 智能体未将 `SANDRUN_API_KEY` 传递给服务器。请检查[配置](/zh-Hans/guide/sandrun/mcp)中的 `env` 或 `env_vars`，并在已设置该变量的终端中启动智能体。 |
| `exec` 在 `missing_env` 中返回变量名      | 服务器的环境中未设置通过 `--pass-env` 指定的变量。                                                                                                |
| `transfer_status` 返回 `not_found`        | 服务器已重启，或传输记录已过期。请重新执行 `sync` 或 `download`。                                                                                 |

## 获取帮助

如果问题仍然存在，请在 [GitHub 上的 Delino 仓库](https://github.com/delinoio/mono/issues)中提交议题。请提供 CLI 版本、请求或运行器的 ID 以及问题发生的时间。你可以在**运行器**页面和 `sandrun session get` 的输出中查看这些 ID。请勿包含密钥或含有机密信息的输出。
