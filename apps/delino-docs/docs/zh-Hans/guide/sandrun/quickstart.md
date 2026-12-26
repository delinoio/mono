# 快速入门

本指南介绍如何设置 SandRun 并在开发会话中运行命令。开发会话既不需要 GitHub 组织，也不需要智能体供应商，因此是验证整个流程的最快方式。

## 开始之前

你需要具备以下条件：

- 一个拥有在线 Linux 设备的 OwnSand 组织。设备必须具有 Linux 基础镜像，且其资源限制必须允许使用 2 个 vCPU、2048 MiB 内存和 10 GiB 磁盘空间。[OwnSand 快速入门](/zh-Hans/guide/ownsand/quickstart)介绍了如何添加设备和关联结算账户。
- 在 OwnSand 组织中拥有所有者或管理员角色，以便创建 API 密钥。
- 计算机上已安装 `git`。

## 1. 创建组织

1. 打开 [SandRun 控制台](https://sandrun.delino.io)，选择**使用 Delino 登录**。
2. 选择**创建组织**，输入名称，然后选择**创建**。

你是新组织的所有者。**概览**页面会显示**设置 SandRun** 卡片，其中列出了后续步骤。

## 2. 关联 OwnSand

1. 在 [OwnSand 控制台](https://ownsand.delino.io)中打开 **API 密钥**，选择**创建 API 密钥**，然后复制密钥。密钥以 `osk_` 开头。
2. 在 SandRun 控制台中打开**集成**，选择**关联 OwnSand**。
3. 输入 **OwnSand 组织 ID** 和 **OwnSand API 密钥**，然后选择**关联**。组织 ID 是 OwnSand 控制台地址中 `/orgs/` 后面的 UUID。

关联状态显示为**已激活**，**概览**页面的**设备池**中会列出你的设备。

## 3. 创建运行器配置文件

1. 打开**运行器配置文件**，选择**创建运行器配置文件**。
2. 输入以下值，其他设置保留默认值：

   | 字段               | 值                                    |
   | ------------------ | ------------------------------------- |
   | **名称**           | `linux-dev`                           |
   | **工作负载类型**   | **开发会话**                          |
   | **客户机操作系统** | **Linux**                             |
   | **工作区路径**     | `/root/work`                          |
   | **来源**           | **客户机操作系统的 OwnSand 基础镜像** |
   | **vCPU 数量**      | `2`                                   |
   | **内存 (MiB)**     | `2048`                                |
   | **磁盘 (GiB)**     | `10`                                  |

3. 选择**创建配置文件**。

OwnSand 的 Linux 基础镜像仅包含 BusyBox 的基本命令，足以完成本指南中的操作。对于实际工作，请[构建更大的镜像](/zh-Hans/guide/sandrun/images)。

## 4. 创建个人 API 密钥

1. 打开 **API 密钥**，选择**创建 API 密钥**。
2. 输入名称，在**有效期**中选择时长，然后选择**创建密钥**。
3. 复制密钥。控制台只会显示一次密钥。密钥以 `sandrun_` 开头。

## 5. 安装 CLI

从 [SandRun CLI 发布页面](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)下载适用于你的计算机的文件。文件名的格式为 `sandrun-<system>-<architecture>`。发布包中还包含 `SHA256SUMS`，用于校验下载的文件。

在 Linux 和 macOS 上，使用以下命令安装文件：

```sh
sudo install -m 0755 sandrun-<system>-<architecture> /usr/local/bin/sandrun
sandrun version
```

在 Windows 上，将 `sandrun-windows-<architecture>.exe` 重命名为 `sandrun.exe`，然后将其移动到 `PATH` 中的某个目录。

`sandrun version` 会输出版本号。

## 6. 为 CLI 配置密钥

组织 ID 是 SandRun 控制台地址中 `/orgs/` 后面的 UUID。

在 Bash 中：

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

在 macOS 的默认 Shell zsh 中，只有第一行不同：

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

在 PowerShell 7.1 或更高版本中：

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
sandrun org use <organization-id>
```

`sandrun org use` 会将组织 ID 保存为默认值。存储密钥的变量仅在当前终端中可用。

## 7. 运行命令

1. 列出开发会话的配置文件。输出中会包含 `linux-dev`。

   ```sh
   sandrun session profiles
   ```

2. 创建开发会话，并等待其进入运行状态：

   ```sh
   sandrun session create --wait 10m linux-dev
   ```

   该命令会输出会话信息。会话状态为 `REQUEST_STATE_RUNNING`。复制 `dev_session_id` 的值。

3. 进入某个 Git 仓库的目录，将其中的文件复制到会话中：

   ```sh
   sandrun session sync <session-id>
   ```

   输出的最后一行会显示文件数量，例如 `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. 运行命令。该命令在工作区中启动，因此会列出你的文件。

   ```sh
   sandrun session exec <session-id> -- ls -l
   ```

5. 删除会话：

   ```sh
   sandrun session delete <session-id>
   ```

如果某个步骤未得到预期结果，请参阅[故障排除](/zh-Hans/guide/sandrun/troubleshooting)。

## 后续步骤

- [运行器镜像](/zh-Hans/guide/sandrun/images)介绍如何将你的工具添加到镜像中。
- [GitHub Actions](/zh-Hans/guide/sandrun/github-actions)介绍如何关联 GitHub 组织。
- [智能体会话](/zh-Hans/guide/sandrun/agent-sessions)介绍如何关联 Cursor 或 Devin。
- [MCP 服务器](/zh-Hans/guide/sandrun/mcp)让编程智能体能够使用开发会话。
