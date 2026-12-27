# 快速入门

本指南将介绍如何设置 SandRun 并在开发会话中运行命令。

## 开始之前

您需要：

- 一个拥有在线 Linux 设备的 OwnSand 组织。设备必须具有 Linux 基础镜像，且其资源限制必须允许使用 2 个 vCPU、2048 MiB 内存和 10 GiB 磁盘空间。[OwnSand 快速入门](/zh-Hans/guide/ownsand/quickstart)介绍了如何添加设备和关联结算账户。
- 您需要该组织的 SandRun 管理员权限。
- 计算机上已安装 `git`。

## 1. 选择组织

请登录 [Delino Console](https://console.delino.io)。系统会自动创建您的个人组织。 请选择拥有设备的组织。

所有者拥有所有产品的管理权限。对于包括组织管理员在内的其他成员，所有者需在**设置** → **权限**中逐个授予产品访问权限。

## 2. 检查设备池

SandRun 使用同一组织中的 OwnSand 设备。您无需向 SandRun 提供 OwnSand API 密钥。

打开 **SandRun** → **概览**，在**设备池**中确认 Linux 设备在线。

## 3. 创建运行器配置

1. 打开**运行器配置**，选择**创建运行器配置**。
2. 输入以下值，其他设置保留默认值：

   | 字段               | 值                                    |
   | ------------------ | ------------------------------------- |
   | **名称**           | `linux-dev`                           |
   | **工作负载类型**   | **开发会话**                          |
   | **客户机操作系统** | **Linux**                             |
   | **工作区路径**     | `/root/work`                          |
   | **来源**           | **客户机操作系统的 OwnSand 基础镜像** |
   | **vCPU 数量**      | `2`                                   |
   | **内存（MiB）**    | `2048`                                |
   | **磁盘（GiB）**    | `10`                                  |

3. 选择**创建配置**。

OwnSand 的 Linux 基础镜像仅包含 BusyBox 的基本命令。这足以完成本指南中的操作。用于实际工作时，请[构建更大的镜像](/zh-Hans/guide/sandrun/images)。

## 4. 创建个人 API 密钥

1. 打开 **API 密钥**，选择**创建 API 密钥**。
2. 输入名称，在**有效期**中选择时长，然后选择**创建密钥**。
3. 复制密钥。控制台仅显示一次密钥。密钥以 `sandrun_` 开头。

## 5. 安装 CLI

从 [Delino CLI 发布页面](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)下载适用于您计算机的文件。文件名格式为 `delino-<system>-<architecture>`。发布包还包含 `SHA256SUMS`，可用于校验下载的文件。

在 Linux 和 macOS 上，运行以下命令安装文件：

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
delino version
```

在 Windows 上，将 `delino-windows-<architecture>.exe` 重命名为 `delino.exe`，然后将其移至 `PATH` 中的某个目录。

`delino version` 会输出版本号。

## 6. 将密钥提供给 CLI

请在 **OwnSand** → **设置**中复制组织 ID。SandRun 使用同一个 ID。网址中的组织名称是短名称，并非 ID。

在 Bash 中：

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

在 macOS 的默认 Shell zsh 中，只有第一行不同：

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

在 PowerShell 7.1 或更高版本中：

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
delino sandrun org use <organization-id>
```

`delino sandrun org use` 会将该组织 ID 保存为默认值。保存密钥的变量仅在当前终端中可用。

## 7. 运行命令

1. 列出可用于开发会话的配置。输出中包含 `linux-dev`。

   ```sh
   delino sandrun session profiles
   ```

2. 创建开发会话，并等待其开始运行：

   ```sh
   delino sandrun session create --wait 10m linux-dev
   ```

   该命令会输出会话信息。状态为 `REQUEST_STATE_RUNNING`。复制 `dev_session_id` 的值。

3. 打开 Git 仓库中的一个目录，将其中的文件复制到会话中：

   ```sh
   delino sandrun session sync <session-id>
   ```

   输出的最后一行会显示文件数量，例如 `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. 运行命令。该命令从工作区启动，因此会列出您的文件。

   ```sh
   delino sandrun session exec <session-id> -- ls -l
   ```

5. 删除会话：

   ```sh
   delino sandrun session delete <session-id>
   ```

如果某个步骤未得到预期结果，请参阅[故障排查](/zh-Hans/guide/sandrun/troubleshooting)。

## 后续步骤

- [运行器镜像](/zh-Hans/guide/sandrun/images)介绍了如何将您的工具添加到镜像中。
- [GitHub Actions](/zh-Hans/guide/sandrun/github-actions)介绍了如何连接 GitHub 组织。
- [MCP 服务器](/zh-Hans/guide/sandrun/mcp)让编程智能体能够使用开发会话。
