# 智能体会话

SandRun 在你的设备上运行编程智能体的云端会话。会话仍由供应商的智能体服务控制，模型也由该服务调用。命令执行、文件更改和代码仓库都在你设备上的沙箱中。

SandRun 支持在 Linux 和 macOS 客户机上运行 Claude Code、Cursor 和 Devin。OpenAI Codex 尚不可用：虽然控制台中列出了它，但你无法为其保存运行器配置文件。

如果你想让自己计算机上的智能体使用另一个系统，则无需阅读本页。请使用 [MCP 服务器](/zh-Hans/guide/sandrun/mcp)。

## 各供应商的要求

| 项目               | Claude Code                                                                              | Cursor                                                           | Devin                                                     |
| ------------------ | ---------------------------------------------------------------------------------------- | ---------------------------------------------------------------- | --------------------------------------------------------- |
| 供应商功能         | [自托管环境](https://code.claude.com/docs/en/self-hosted-environments)，处于公开测试阶段 | [自托管池](https://cursor.com/docs/cloud-agent/self-hosted/pool) | [Outposts](https://docs.devin.ai/cloud/outposts/overview) |
| 供应商套餐         | Team 或 Enterprise                                                                       | Enterprise                                                       | Pro、Max 或 Teams                                         |
| 供应商角色         | 所有者                                                                                   | 团队管理员                                                       | 账户管理员或具有 Outposts 写入权限的角色                  |
| SandRun 所需的凭据 | 环境密钥                                                                                 | 服务账户 API 密钥                                                | API 令牌和 Outpost 令牌                                   |
| SandRun 中的设置   | —                                                                                        | 池名称                                                           | Outpost 名称                                              |
| 运行器中的程序     | `claude`                                                                                 | `agent`                                                          | `devin`                                                   |

供应商的套餐和价格可能会变动。请查阅供应商的文档。

## 会话的运行方式

1. 用户在供应商平台上启动会话，并选择你的环境、池或 Outpost。
2. 供应商通知 SandRun 有会话正在等待。SandRun 为该集成的运行器配置文件创建请求。
3. SandRun 创建沙箱，安装智能体程序（如果尚未安装），然后启动该程序，仅用于本次会话。
4. 智能体持续工作，直到会话结束或持续处于空闲状态。随后程序退出，请求状态变为**已结束**，结果为**已完成**，SandRun 删除沙箱。

**警告：** 会话结束时，沙箱中的所有内容都会丢失。请让智能体在会话结束前推送工作成果。如果用户继续之前的会话，该会话将获得一个新沙箱。

## 设置集成

各供应商的设置步骤相同。请先按照下文相应章节的说明，在供应商平台上完成准备工作。

1. 在 [SandRun 控制台](https://sandrun.delino.io)中，打开**集成**，然后选择**创建智能体集成**。
2. 选择**供应商**，输入**名称**，并填写凭据和设置。选择**创建集成**。
3. 打开**运行器配置文件**，然后选择**创建运行器配置文件**。将**工作负载类型**设为**智能体会话**，然后在**智能体集成**中选择该集成。使用包含[该供应商所需工具](/zh-Hans/guide/sandrun/images)的镜像。
4. 在供应商平台上启动会话。**请求**页面会显示一条类型为**智能体会话**的请求。

仅当集成有关联的运行器配置文件且 OwnSand 连接处于**活跃**状态时，SandRun 才会接受会话。如果一个集成有多个配置文件，所有会话都会使用最早创建的配置文件。要使用不同的资源规格或系统，请为每种规格或系统分别创建一个环境、池或 Outpost，并为每个环境、池或 Outpost 单独创建一个集成。

## Claude Code

准备 Claude Code：

1. 由 Claude 组织的所有者打开[云环境页面](https://claude.ai/admin-settings/cloud-environments)，并开启**允许自托管环境**。
2. 在**自托管环境**下，选择**新建**并输入名称。
3. 选择**复制环境密钥**。Claude 仅显示一次该密钥。密钥自创建之日起 365 天后过期。

在 SandRun 中创建集成，选择 Claude Code 作为供应商，并填写**环境密钥**。

要启动会话，请打开 [claude.ai/code](https://claude.ai/code) 并选择你的环境。也可以通过移动应用、桌面应用、定时任务和 `claude --cloud` 启动会话。

**代码仓库。** 运行器通过 HTTPS 克隆代码仓库。SandRun 不会向运行器提供 Git 凭据。公共代码仓库无需额外设置即可使用。要访问私有代码仓库或推送更改，镜像必须提供无需交互式提示即可使用的凭据，例如通过凭据助手提供。镜像中还必须配置 Git 身份：

```sh
git config --system user.name "Claude"
git config --system user.email "noreply@anthropic.com"
```

**限制。**

- Claude Code 不支持 Windows 客户机。
- 会话请求的有效期为 15 分钟。如果在此期间没有运行器就绪，请求将以**已过期**的结果结束，Claude Code 会发送新请求。如果这种情况经常发生，请设置**预热数量**或较高的优先级。
- 连续 30 分钟无活动后，运行器会停止。用户发送下一条消息时会启动新的运行器。
- 运行器会在达到配置文件的**最大 TTL** 前 5 分钟停止，以便会话可以在新的运行器中继续。

## Cursor

Cursor 的文档也使用 Grok Build 这一名称指代该产品。

准备 Cursor：

1. 由团队管理员在 Cloud Agents 控制面板中打开自托管机器设置，并开启**启用自托管机器**。
2. 创建一个[服务账户](https://cursor.com/docs/account/enterprise/service-accounts)，并为其创建 API 密钥。该密钥需要具备运行云端智能体的权限。用户密钥和个人密钥均不可用。
3. 为池选择一个名称，例如 `sandrun-linux`。使用未关联代码仓库的池，Cursor 将其称为任意仓库池（any-repo pool）。如果池尚不存在，第一个工作节点会创建它。如需提前注册池，请使用 Cloud Agents API。

在 SandRun 中创建集成，选择 Cursor 作为供应商，并填写**服务账户 API 密钥**和 **Cursor 自托管池名称**。

API 密钥保留在 SandRun 中。SandRun 为每个工作节点提供一个会话令牌，该令牌仅适用于该工作节点的会话。如果你自行在镜像中安装 Cursor CLI，请使用支持 `--auth-token-file` 选项的版本。

要启动会话，请在 Cloud Agents 网页应用中选择该池。在 Slack 中，请在发给智能体的消息中添加 `pool=<pool-name>`。如果管理员限制了该池的可用用户列表，请将 SandRun 的服务账户添加到该列表中。

**代码仓库。** 智能体在主目录中启动，此时没有代码仓库。SandRun 不会开启 Cursor 的自动克隆功能。智能体必须自行克隆代码仓库，因此镜像必须为私有代码仓库提供 Git 凭据。你可以在镜像的 `~/.cursor/rules` 中放置一条包含克隆说明的 Cursor 规则。

**限制。**

- 会话结束后，工作节点会等待下一条消息，等待 10 分钟后停止。
- 一个 Cursor 服务账户最多可以监控 4 个池。如需更多集成，请使用另一个服务账户。
- 当 SandRun 结束正在等待的请求时（例如达到最长排队等待时间时），用户会在 Cursor 会话中看到错误消息。

## Devin

准备 Devin：

1. 在 [Devin 应用](https://app.devin.ai)中，依次打开**设置**、**环境**和 **Outposts**，然后选择**创建 Outpost**。输入名称，并选择运行器配置文件所用的平台：Linux 或 macOS。
2. 复制 Outpost 令牌。Devin 仅显示一次该令牌。
3. 创建一个具有 **Outposts 写入**权限的服务用户，并为其创建 API 令牌。SandRun 使用此令牌接收会话。

在 SandRun 中创建集成，选择 Devin 作为供应商，并填写 **API 令牌**、**Outpost 令牌**和 **Devin Outpost 名称**。

要启动会话，请在新会话中依次打开**配置**和**虚拟环境**，然后选择该 Outpost。在 Slack 中，使用 `!outpost <name>`。该 Outpost 必须是共享 Outpost。

**代码仓库。** Devin 使用主目录下的 `repos` 目录，并克隆缺失的代码仓库。要加快启动速度，请将大型代码仓库预先克隆到 Linux 镜像中的 `/root/repos` 或 macOS 镜像中的 `/var/root/repos`。对于私有代码仓库，镜像必须提供 Git 凭据。

**限制。**

- Outpost 的平台必须与配置文件的客户机系统一致。
- SandRun 连接到 `api.devin.ai`，不支持使用其他地址的 Devin 专用部署。
- 浏览器功能要求镜像中安装 Chrome 或 Chromium，屏幕录制则需要 `ffmpeg`。

## 更改或删除集成

要替换凭据，请打开**集成**并选择**编辑**。将字段留空即可保留已保存的值。替换后，SandRun 会使用新值重新连接供应商。已启动的运行器会继续使用旧凭据，直到运行结束。

只有在没有运行器配置文件使用某个集成时，才能删除该集成。请先删除配置文件。如果 SandRun 仍持有该供应商的会话，删除操作将失败。请在会话结束后重试。删除集成后，请在供应商平台上撤销凭据。

## 安全性

智能体及其运行的所有代码都位于沙箱中。它们可以读取 SandRun 提供给运行器的凭据：

| 供应商      | 沙箱中的凭据         | 保留在 SandRun 中的凭据 |
| ----------- | -------------------- | ----------------------- |
| Claude Code | 仅用于本次会话的凭据 | 环境密钥                |
| Cursor      | 仅用于本次会话的凭据 | 服务账户 API 密钥       |
| Devin       | Outpost 令牌         | API 令牌                |

**警告：** 对于 Devin，会话中的代码可以读取用于将工作节点连接到你的 Outpost 的凭据。请为 SandRun 使用单独的 Outpost，并仅授予必要的最小权限。

会话还可以访问互联网和镜像中的所有内容。

## 后续步骤

- [运行器镜像](/zh-Hans/guide/sandrun/images)
- [运行器配置文件](/zh-Hans/guide/sandrun/profiles)
- [安全与数据](/zh-Hans/guide/sandrun/security)
