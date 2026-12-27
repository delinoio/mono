# Windows 设备

Windows 设备使用 Hyper-V 运行 Linux 沙箱和 Windows 沙箱。

## 要求

| 项目    | 要求                                                                                  |
| ------- | ------------------------------------------------------------------------------------- |
| Windows | Windows Server，或 Windows 11 专业版、企业版或教育版。Windows 11 家庭版不支持 Hyper-V |
| 处理器  | x64。Windows 沙箱和 Windows 镜像构建均不支持 Arm 版 Windows                           |
| Hyper-V | 已启用                                                                                |
| 权限    | 所有代理程序命令都需要在具有管理员权限的命令提示符下运行。服务以 `SYSTEM` 身份运行    |
| 网络    | 允许出站连接到[防火墙表](/zh-Hans/guide/ownsand/networking#firewall)中列出的主机      |

要启用 Hyper-V，请以管理员身份打开 PowerShell，运行适用于您的 Windows 版本的命令，然后重启计算机。

在 Windows 11 上：

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

在 Windows Server 上：

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## 安装代理程序

请以管理员身份打开 PowerShell，并在其中完成所有步骤。

1. 按照快速入门的[第 1 步](/zh-Hans/guide/ownsand/quickstart#create-an-organization)和[第 2 步](/zh-Hans/guide/ownsand/quickstart#link-billing)选择组织并关联结算账户。
2. 从最新的[设备代理程序发行版](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)下载 `ownsand-agent-windows-amd64.exe` 和 `SHA256SUMS`。
3. 将哈希值与 `SHA256SUMS` 中的对应条目进行比较：

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. 重命名该文件，并将其移至只有管理员才能修改的文件夹。后续步骤使用当前文件夹中的 `ownsand-agent.exe`。

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. 在控制台中打开**注册令牌**，然后选择**创建令牌**。接着运行以下命令注册设备，粘贴令牌并按 Enter 键：

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. 按照后续章节中的说明安装至少一个基础镜像。
7. 安装并启动服务：

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. 使用 `.\ownsand-agent.exe status` 检查设备。连接状态应为 `connected`，`hyper-v` 检查结果应为 `passed`。
9. 在控制台中打开**设备**，选择该设备并设置其限额。

`service install` 会将代理程序复制到 `C:\Program Files\OwnSand Agent`。服务运行此副本，更新时会替换此副本。

## 添加 Linux 基础镜像

如果使用 [Delino 提供的镜像](/zh-Hans/guide/ownsand/base-images#download-the-linux-image)，请运行 `.\ownsand-agent.exe image install`。如果还需要 Windows 基础镜像，请接着阅读[添加 Windows 基础镜像](#windows-base-image)。

您也可以使用 shell 脚本自行构建小型镜像。请在装有 Docker 的 Linux、Mac 或 WSL 环境中运行该脚本，并使用 `amd64` 架构：

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

然后将 `vmlinux` 和 `rootfs.ext4` 复制到设备。以管理员身份打开 PowerShell，进入包含这两个文件的文件夹并运行：

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

请先注册设备，再创建此文件夹，因为注册时会创建具有正确访问权限的状态目录。

要使用完整的 Linux 发行版，请制作[更大的 Linux 镜像](/zh-Hans/guide/ownsand/larger-linux-image)。

## 添加 Windows 基础镜像 {#windows-base-image}

代理程序使用 x64 版 Windows 安装 ISO 构建镜像。您需要自行提供 ISO。您的组织负责遵守 Windows 的许可条款。Delino 不提供 ISO 或产品密钥。

1. 在安装了 Git 和 Go 1.26 或更高版本的计算机上，使用与您的代理程序版本对应的源代码构建客户机辅助程序。在 `bash` shell 中运行：

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. 将 `ownsand-guest.exe` 复制到代理程序所在的文件夹。
3. 构建镜像：

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

构建完成后，命令会输出 `Built the Windows base image`。正在运行的代理程序会向 OwnSand 报告新镜像，无需重启代理程序。

| 参数             | 默认值                                                             | 含义                                   |
| ---------------- | ------------------------------------------------------------------ | -------------------------------------- |
| `--os`           | 在 Windows 设备上为 `windows`                                      | 客户机操作系统                         |
| `--iso`          | 无，必填                                                           | 安装 ISO                               |
| `--edition`      | `1`                                                                | ISO 中 Windows 版本的索引或名称        |
| `--guest-binary` | 先在代理程序所在目录中查找 `ownsand-guest.exe`，再在 `PATH` 中查找 | 适用于 x64 版 Windows 的客户机辅助程序 |
| `--disk-gib`     | `32`，最小为 `16`                                                  | 镜像磁盘大小                           |
| `--cpus`         | `2`                                                                | 用于构建镜像的虚拟机的 vCPU 数量       |
| `--memory-mib`   | `4096`                                                             | 用于构建镜像的虚拟机的内存大小         |

一个 ISO 可以包含多个版本，例如带桌面的版本和不带桌面的版本。要列出各版本的索引，请挂载 ISO，然后使用其盘符运行以下命令：

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Windows 沙箱以 `LocalSystem` 身份运行命令。使用 Windows 客户端版本镜像创建的沙箱至少需要 2 个 vCPU 和 4096 MiB 内存。

**警告：** 在此版本中，Windows 沙箱无法访问网络。请始终在控制台中选择**无网络**，或在 CLI 中使用 `--network none`。OwnSand 会拒绝创建允许出站访问的 Windows 沙箱。

## 服务 {#service}

| 任务             | 命令                                                         |
| ---------------- | ------------------------------------------------------------ |
| 启动             | `sc.exe start ownsand-agent`                                 |
| 停止             | `sc.exe stop ownsand-agent`                                  |
| 查看日志         | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| 查看代理程序状态 | `.\ownsand-agent.exe status`                                 |

服务随 Windows 一同启动，并在发生故障 5 秒后重新启动。如果服务无法打开日志文件，则会在 Windows 应用程序事件日志中写入一条错误记录，事件源为 `ownsand-agent`。

**警告：** 停止或重启服务会终止设备上的所有沙箱。在进行计划内维护之前，请先[排空设备](/zh-Hans/guide/ownsand/manage-devices#drain)。

## 限制

- Linux 沙箱的磁盘大小上限为 2040 GiB。
- Hyper-V 要求以 MiB 为单位的内存大小为偶数。如果请求的内存大小为奇数，OwnSand 会在计算设备限额用量时多计 1 MiB。
- Windows 设备上的沙箱快照仅包含磁盘，不包含内存。

## 后续步骤

- [管理设备](/zh-Hans/guide/ownsand/manage-devices)：设置限额、更新和移除设备。
- [快照和模板](/zh-Hans/guide/ownsand/snapshots-and-templates)：保存已准备好的磁盘。
